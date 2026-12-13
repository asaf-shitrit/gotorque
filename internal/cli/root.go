package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"time"

	"github.com/asaf-shitrit/gotorque/internal/agents"
	"github.com/asaf-shitrit/gotorque/internal/campaign"
	"github.com/asaf-shitrit/gotorque/internal/jev"
	"github.com/asaf-shitrit/gotorque/internal/manifest"
	"github.com/asaf-shitrit/gotorque/internal/orchestrator"
	"github.com/asaf-shitrit/gotorque/internal/version"
	"github.com/spf13/cobra"
)

type Dependencies struct {
	Stdout io.Writer
	Stderr io.Writer
}

func New(deps Dependencies) *cobra.Command {
	root := &cobra.Command{
		Use:           "gotorque",
		Short:         "Find and validate behavior-preserving Go CLI optimizations",
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	root.SetOut(deps.Stdout)
	root.SetErr(deps.Stderr)
	root.AddCommand(newManifestCommand(deps.Stdout))
	root.AddCommand(newOptimizeCommand(deps.Stdout))
	root.AddCommand(newReportCommand(deps.Stdout))
	root.AddCommand(newVerifyCommand(deps.Stdout, deps.Stderr))
	root.AddCommand(newScorecardCommand(deps.Stdout))
	root.AddCommand(newVersionCommand(deps.Stdout))
	return root
}

type optimizeFlags struct {
	repo, manifestPath, campaignDir, resume string
	runADK, runADKStub                      bool
	tradeoffName                            string
	allow                                   []string
	history                                 []string
	jevAnswers                              string
	freeChoice                              bool
	nullCandidates                          int
	tradeoff                                manifest.Tradeoff
}

func newOptimizeCommand(out io.Writer) *cobra.Command {
	var f optimizeFlags
	cmd := &cobra.Command{
		Use:   "optimize",
		Short: "Run or resume an in-process optimization campaign",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runOptimize(cmd.Context(), out, f)
		},
	}
	cmd.Flags().StringVar(&f.repo, "repo", "", "absolute or resolvable local Git repository")
	cmd.Flags().StringVar(&f.manifestPath, "manifest", "", "target manifest path")
	cmd.Flags().StringVar(&f.campaignDir, "campaign-dir", "", "campaign storage directory")
	cmd.Flags().StringVar(&f.resume, "resume", "", "resume an existing campaign directory")
	cmd.Flags().BoolVar(&f.runADK, "adk", false, "run the full ADK graph: the optimizer model through the OpenAI-compatible endpoint, and Jev for the analyst, reviewer and explorer (tev1-16k on local Ollama by default; see docs/adr/0049)")
	cmd.Flags().BoolVar(&f.runADKStub, "adk-stub", false, "run the full ADK graph with a deterministic stub optimizer and stub Jev, without network")
	cmd.Flags().StringVar(&f.tradeoffName, "tradeoff", "", "what the campaign may give up for its improvement: balanced (the manifest as written), speed (improve wall time; memory may regress 10%, CPU 5%) or lean (improve peak memory; wall and CPU time may regress 3%)")
	cmd.Flags().BoolVar(&f.freeChoice, "free-choice", false, "keep going after every target the analysis flagged has been tried and let the optimizer choose its own site, instead of finishing")
	cmd.Flags().IntVar(&f.nullCandidates, "null-candidates", 0, "evaluate this many code-generated candidates that change nothing (a comment line each) instead of running agents, to measure the harness's false-acceptance and false-rejection rates")
	cmd.Flags().StringVar(&f.jevAnswers, "jev-answers", "", "reuse answers an earlier campaign recorded for the same source from this path, so a near-threshold flag cannot flip between campaigns (default: the user cache; \"off\" asks Jev in every campaign)")
	cmd.Flags().StringArrayVar(&f.history, "history", nil, "an earlier campaign directory of the same repository revision; targets its candidates measured count as already tried, so this campaign moves on to new ones (repeatable)")
	cmd.Flags().StringArrayVar(&f.allow, "allow", nil, "largest regression one metric may show, as metric=percent (wall, cpu, memory, size, or a full metric name), e.g. --allow memory=5%; repeatable, and applied over --tradeoff")
	return cmd
}

func runOptimize(ctx context.Context, out io.Writer, f optimizeFlags) error {
	if f.runADK && f.runADKStub {
		return errors.New("--adk and --adk-stub are mutually exclusive")
	}
	if f.nullCandidates > 0 && (f.runADK || f.runADKStub) {
		return errors.New("--null-candidates replaces the agents; it cannot be combined with --adk or --adk-stub")
	}
	if err := resolveTradeoff(&f); err != nil {
		return err
	}
	roleSet, adkConfig, err := configureOptimizeAgents(ctx, out, f)
	if err != nil {
		return err
	}
	if f.resume != "" {
		return resumeOptimize(ctx, out, f, roleSet, adkConfig)
	}
	return createAndRunOptimize(ctx, out, f, roleSet, adkConfig)
}

func configureOptimizeAgents(ctx context.Context, out io.Writer, f optimizeFlags) (*agents.Set, *orchestrator.Config, error) {
	// A resumed campaign takes its manifest from persisted state, and
	// --resume rejects an explicit --manifest, so requiring one here made
	// "optimize --resume <dir> --adk" impossible to satisfy in either
	// direction. attachResumeADK configures the roles from that state.
	if f.resume != "" {
		return nil, nil, nil
	}
	roles, config, err := configureFreshAgents(ctx, out, f)
	if err != nil {
		return nil, nil, err
	}
	return roles, config, attachJev(ctx, out, roles, f)
}

func configureFreshAgents(ctx context.Context, out io.Writer, f optimizeFlags) (*agents.Set, *orchestrator.Config, error) {
	if f.runADK {
		if f.manifestPath == "" {
			return nil, nil, errors.New("--manifest is required with --adk")
		}
		return configureADK(ctx, out, f.manifestPath)
	}
	if !f.runADKStub {
		return nil, nil, nil
	}
	return deterministicAgents() //nolint:contextcheck // builds a static stub set from literals: no I/O, nothing to cancel
}

// deterministicAgents builds the stub role set used by --adk-stub, shared by
// fresh and resumed campaigns.
func deterministicAgents() (*agents.Set, *orchestrator.Config, error) {
	configured, err := agents.NewDeterministicSet()
	if err != nil {
		return nil, nil, err
	}
	return &configured, &orchestrator.Config{MaxCandidates: 1, MaxConsecutiveFailures: 1, DeterministicTimeout: 20 * time.Minute, AgentTimeout: 2 * time.Minute, MaxConcurrency: 1}, nil
}

func resumeOptimize(ctx context.Context, out io.Writer, f optimizeFlags, roleSet *agents.Set, adkConfig *orchestrator.Config) (err error) {
	if f.repo != "" || f.manifestPath != "" || f.campaignDir != "" || len(f.history) > 0 {
		return errors.New("--resume cannot be combined with --repo, --manifest, --campaign-dir, or --history")
	}
	engine, err := campaign.Resume(f.resume, out)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, engine.Close()) }()
	closeAnswers, err := attachAnswerRecord(out, engine, f)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, closeAnswers()) }()
	if err := attachResumeADK(ctx, out, engine, f, roleSet, adkConfig); err != nil {
		return err
	}
	if err := engine.Run(ctx); err != nil {
		return err
	}
	return printCampaignComplete(out, engine)
}

func attachResumeADK(ctx context.Context, out io.Writer, engine *campaign.Engine, f optimizeFlags, roleSet *agents.Set, adkConfig *orchestrator.Config) error {
	if engine.State().ADKMode != "" && !f.runADK && !f.runADKStub {
		return fmt.Errorf("campaign %s was started with model agents; pass --adk or --adk-stub to resume model-driven work", f.resume)
	}
	if err := requireJevCampaign(engine.State(), f); err != nil {
		return err
	}
	roles, config, err := resumeRoles(ctx, out, engine, f, roleSet, adkConfig)
	if err != nil || roles == nil {
		return err
	}
	if err := attachJev(ctx, out, roles, f); err != nil {
		return err
	}
	engine.SetADK(roles, config)
	return nil
}

// resumeRoles rebuilds the role set a resumed campaign runs with, or nil when
// neither --adk nor --adk-stub was given.
func resumeRoles(ctx context.Context, out io.Writer, engine *campaign.Engine, f optimizeFlags, roleSet *agents.Set, adkConfig *orchestrator.Config) (*agents.Set, *orchestrator.Config, error) {
	if f.runADK {
		return configureADK(ctx, out, engine.State().ManifestPath)
	}
	if !f.runADKStub {
		return nil, nil, nil
	}
	if roleSet != nil {
		return roleSet, adkConfig, nil
	}
	return deterministicAgents() //nolint:contextcheck // static stub set: no I/O, nothing to cancel
}

// requireJevCampaign refuses to resume a campaign whose analyst, reviewer and
// explorer were model roles: this build has only Jev for them, and a campaign
// must not quietly change where its hypotheses or reviews come from halfway
// through.
func requireJevCampaign(state campaign.State, f optimizeFlags) error {
	if state.ADKMode != "" && state.Analyst != campaign.AnalystJev {
		return fmt.Errorf("campaign %s ran model roles this build no longer has; start a new campaign", f.resume)
	}
	if state.Analyst == campaign.AnalystJev && f.runADK && !jev.SameBuild(state.JevBuild(), jev.ActiveModel()) {
		// Each build is ranked against its own baselines, so answers from two
		// builds cannot share one campaign's targets and reviews.
		return fmt.Errorf("campaign %s ran Jev build %s, not %s; set %s=%s to resume it", f.resume, state.JevBuild(), jev.ActiveModel(), jev.EnvJevModel, state.JevBuild())
	}
	return nil
}

// attachJev serves the analyst, reviewer and explorer with Jev. Under
// --adk-stub the set already carries the no-network stub; under --adk it
// spends one request proving the key, access, and the pinned build all work,
// because those roles are reached only after the baseline has been built.
func attachJev(ctx context.Context, out io.Writer, roles *agents.Set, f optimizeFlags) error {
	if roles == nil {
		return nil
	}
	if f.runADK {
		evaluator, err := jevPreflight(ctx, out)
		if err != nil {
			return err
		}
		roles.Jev = evaluator
	}
	_, err := fmt.Fprintf(out, "analyst, reviewer and explorer: Jev (%s)%s\n", jev.ActiveModel(), baselineNote())
	return err
}

// baselineNote says when the active Jev build has no measured profile and is
// scored against the pinned build's numbers.
func baselineNote() string {
	if jev.ActiveModel() == jev.Model || jev.HasOwnBaselines() {
		return ""
	}
	return ", scored against " + jev.Model + "'s baselines: rankings are approximate"
}

func jevPreflight(ctx context.Context, out io.Writer) (jev.Evaluator, error) {
	client := jev.NewClientFromEnvironment()
	warnings, err := client.Preflight(ctx)
	if err != nil {
		return nil, err
	}
	for _, warning := range warnings {
		if _, err := fmt.Fprintf(out, "jev preflight warning: %s\n", warning); err != nil {
			return nil, err
		}
	}
	return client, nil
}

// resolveTradeoff checks the trade-off flags before any provider is called.
// A resumed campaign keeps the trade-off it started with.
func resolveTradeoff(f *optimizeFlags) error {
	if f.resume != "" && (f.tradeoffName != "" || len(f.allow) > 0) {
		return manifest.ErrTradeoffOnResume
	}
	tradeoff, err := manifest.ResolveTradeoff(f.tradeoffName, f.allow)
	if err != nil {
		return err
	}
	f.tradeoff = tradeoff
	return nil
}

func createAndRunOptimize(ctx context.Context, out io.Writer, f optimizeFlags, roleSet *agents.Set, adkConfig *orchestrator.Config) (err error) {
	if f.repo == "" || f.manifestPath == "" {
		return errors.New("--repo and --manifest are required unless --resume is used")
	}
	engine, err := campaign.Create(ctx, campaign.Options{Repository: f.repo, ManifestPath: f.manifestPath, CampaignDir: f.campaignDir, Progress: out, ADKAgents: roleSet, ADKConfig: adkConfig, Tradeoff: f.tradeoff, History: f.history, FreeChoice: f.freeChoice, NullCandidates: f.nullCandidates})
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, engine.Close()) }()
	closeAnswers, err := attachAnswerRecord(out, engine, f)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, closeAnswers()) }()
	if err := announceTradeoff(out, f.tradeoff, engine.State().Manifest.Performance); err != nil {
		return err
	}
	if err := engine.Run(ctx); err != nil {
		return err
	}
	return printCampaignComplete(out, engine)
}

// attachAnswerRecord gives a live campaign the cross-campaign record of Jev
// answers (ADR 0042) and returns the function that closes it. Without one a
// campaign only memoizes answers for its own life, so a question Jev answers
// just over a gate in one campaign can be answered just under it in the next.
//
// Only --adk takes a record. Under --adk-stub the "answers" come from
// jev.Stub, and recording them would hand a later live campaign a stub's
// opinion under the pinned build's key. The record is never required: a path
// that cannot be opened warns and leaves the campaign on its own cache, the
// same way a cache write failure does.
func attachAnswerRecord(out io.Writer, engine *campaign.Engine, f optimizeFlags) (func() error, error) {
	none := func() error { return nil }
	if !f.runADK || answersDisabled(f.jevAnswers) {
		engine.UseAnswerRecord(nil)
		return none, nil
	}
	path, err := answerRecordPath(f.jevAnswers)
	if err != nil {
		return nil, err
	}
	record, err := campaign.OpenAnswerRecord(path)
	if err != nil {
		engine.UseAnswerRecord(nil)
		if _, warnErr := fmt.Fprintf(out, "jev answers: recording disabled for this campaign: %v\n", err); warnErr != nil {
			return nil, warnErr
		}
		return none, nil
	}
	engine.UseAnswerRecord(record)
	if _, err := fmt.Fprintf(out, "jev answers: reusing and extending the record at %s\n", record.Path()); err != nil {
		_ = record.Close()
		return nil, err
	}
	return record.Close, nil
}

// answerRecordPath resolves where the record lives: the operator's path when
// one is given, the user cache otherwise.
func answerRecordPath(flag string) (string, error) {
	if flag == "" {
		return campaign.AnswerRecordPath()
	}
	return filepath.Abs(flag)
}

// answersDisabled reports whether --jev-answers turns the record off.
func answersDisabled(flag string) bool {
	return flag == "off"
}

// announceTradeoff states the rules a campaign started with a trade-off is
// judged by, before it spends anything.
func announceTradeoff(out io.Writer, tradeoff manifest.Tradeoff, performance manifest.PerformancePolicy) error {
	if tradeoff.IsZero() {
		return nil
	}
	_, err := fmt.Fprintf(out, "judged under: %s\n", manifest.Describe(performance))
	return err
}

func printCampaignComplete(out io.Writer, engine *campaign.Engine) error {
	_, err := fmt.Fprintf(out, "campaign %s complete: %s\n", engine.State().ID, engine.State().Directory)
	return err
}

// configureADK builds the optimizer. Code chooses each candidate's target and
// remedy, so the optimizer only writes one small diff; its reasoning effort
// defaults to low unless GOTORQUE_REASONING_OPTIMIZER says otherwise. At the provider's default a live gojq campaign ran past the
// 32k completion budget on all four attempts of one cycle and the breaker
// ended it; at low every call answered in two to three minutes and the
// campaign accepted a fix.
func configureADK(ctx context.Context, out io.Writer, manifestPath string) (*agents.Set, *orchestrator.Config, error) {
	if manifestPath == "" {
		return nil, nil, errors.New("--manifest is required with --adk")
	}
	provider := agents.NewOpenAIProviderFromEnvironment()
	if err := defaultOptimizerReasoning(out, &provider); err != nil {
		return nil, nil, err
	}
	// Role calls are the slowest and least observable part of a campaign;
	// without per-attempt lines the run prints nothing between starting the
	// workflow and the first role that completes.
	provider.Observer = agents.LogCalls(out)
	if err := provider.ValidateConnectivity(ctx); err != nil {
		return nil, nil, err
	}
	roles, err := agents.NewSet(ctx, provider)
	if err != nil {
		return nil, nil, err
	}
	m, err := manifest.LoadFile(manifestPath)
	if err != nil {
		return nil, nil, err
	}
	config := orchestratorConfigFromManifest(m)
	return &roles, &config, nil
}

// defaultOptimizerReasoning lowers the optimizer's effort when the
// environment left it unset, and says so.
func defaultOptimizerReasoning(out io.Writer, provider *agents.OpenAIProvider) error {
	if provider.Reasoning != "" {
		return nil
	}
	provider.Reasoning = agents.ReasoningLow
	_, err := fmt.Fprintf(out, "optimizer: reasoning effort %s, because code chooses the target (set %s to change it)\n", agents.ReasoningLow, agents.EnvOptimizerReasoning)
	return err
}

// orchestratorConfigFromManifest maps a loaded target manifest onto the ADK
// graph's node-level config. It is pure (no I/O) so the mapping can be unit
// tested without a manifest file or campaign directory.
//
// DeterministicTimeout deliberately does NOT come from
// minimum_command_timeout: that field is a per-command floor (see
// engine.go's use of it to size individual toolchain invocations), while
// DeterministicTimeout is the deadline the ADK scheduler applies to an
// entire deterministic graph node (evaluate_candidate, run_discovery) via
// context.WithTimeout. evaluate_candidate alone runs a build, `go test`, 25
// A/B pairs per workload, and a PGO lane; every shipped manifest sets
// minimum_command_timeout to 30s, which is nowhere near enough for that
// node and would fail the run with a bare "context deadline exceeded" the
// moment a heavier target or a cold build cache pushed evaluation past it.
// DefaultConfig's 20-minute deadline is kept instead: it already sits inside
// (and is bounded by) the campaign-wide max_duration deadline, so a stuck
// node still cannot run away with the whole campaign.
func orchestratorConfigFromManifest(m manifest.Manifest) orchestrator.Config {
	config := orchestrator.DefaultConfig()
	config.MaxCandidates = m.Campaign.MaxCandidatePatches
	config.MaxConsecutiveFailures = m.Campaign.StopAfterFailures
	// Zero leaves the historical behavior, where an inconclusive verdict
	// counts toward stop_after_failures instead of a bound of its own. A
	// manifest that wants its patch budget spent on unresolved candidates
	// sets stop_after_inconclusive.
	config.MaxConsecutiveInconclusive = m.Campaign.StopAfterInconclusive
	return config
}

func newReportCommand(out io.Writer) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "report CAMPAIGN_DIR",
		Short: "Render a persisted campaign report",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			state, err := campaign.LoadReport(args[0])
			if err != nil {
				return err
			}
			if asJSON {
				return json.NewEncoder(out).Encode(state)
			}
			_, err = io.WriteString(out, campaign.RenderMarkdown(state))
			return err
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "emit machine-readable JSON")
	return cmd
}

func newManifestCommand(out io.Writer) *cobra.Command {
	cmd := &cobra.Command{Use: "manifest", Short: "Inspect target manifests"}
	cmd.AddCommand(&cobra.Command{
		Use:   "validate PATH",
		Short: "Validate and normalize a target manifest",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			loaded, err := manifest.LoadFile(args[0])
			if err != nil {
				return err
			}
			_, err = fmt.Fprintf(out, "valid target manifest %q (%d seed workloads)\n", loaded.Name, len(loaded.Workloads.Seeds))
			return err
		},
	})
	return cmd
}

func newVersionCommand(out io.Writer) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "version",
		Short: "Print build version information",
		Args:  cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			info := version.Current()
			if asJSON {
				return json.NewEncoder(out).Encode(info)
			}
			_, err := fmt.Fprintf(out, "gotorque %s (commit %s, built %s)\n", info.Version, info.Commit, info.Date)
			return err
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "emit machine-readable JSON")
	return cmd
}

func newVerifyCommand(out, errOut io.Writer) *cobra.Command {
	var attempt, pairs int
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "verify CAMPAIGN_DIR",
		Short: "Evaluate a campaign's accepted candidates again from their recorded patches",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runVerify(cmd.Context(), out, verifyProgress(out, errOut, asJSON), args[0], attempt, pairs, asJSON)
		},
	}
	cmd.Flags().IntVar(&attempt, "attempt", 0, "verify only this attempt (default: every accepted attempt)")
	cmd.Flags().IntVar(&pairs, "pairs", campaign.DefaultVerifyPairs, "interleaved A/B pairs per workload")
	cmd.Flags().BoolVar(&asJSON, "json", false, "emit machine-readable JSON")
	return cmd
}

// verifyProgress picks where the resumed engine reports its events: the
// stream the text output uses, or stderr when --json owns stdout.
func verifyProgress(out, errOut io.Writer, asJSON bool) io.Writer {
	if asJSON {
		return errOut
	}
	return out
}

// runVerify prints the verdict line and then what decided it, from the same
// renderer the report uses, so an operator can read why an accept did not hold
// without opening the campaign database. With --json the verifications are the
// only output, as report --json does, so the engine's progress goes to progress
// rather than to out.
func runVerify(ctx context.Context, out, progress io.Writer, dir string, attempt, pairs int, asJSON bool) (err error) {
	engine, err := campaign.Resume(dir, progress)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, engine.Close()) }()
	attempts := engine.AcceptedAttempts()
	if attempt > 0 {
		attempts = []int{attempt}
	}
	if len(attempts) == 0 {
		return campaign.ErrNothingAccepted
	}
	return printVerifications(ctx, out, engine, attempts, pairs, asJSON)
}

func printVerifications(ctx context.Context, out io.Writer, engine verifier, attempts []int, pairs int, asJSON bool) error {
	verified := make([]campaign.Verification, 0, len(attempts))
	for _, a := range attempts {
		v, err := engine.Verify(ctx, a, pairs)
		if err != nil {
			return err
		}
		if asJSON {
			verified = append(verified, v)
			continue
		}
		if err := writeVerification(out, v); err != nil {
			return err
		}
	}
	if !asJSON {
		return nil
	}
	return json.NewEncoder(out).Encode(verified)
}

// verifier is the one engine method verify needs, so the output path can be
// tested without building a campaign that measures anything.
type verifier interface {
	Verify(ctx context.Context, attempt, pairs int) (campaign.Verification, error)
}

// writeVerification prints one verdict line and, under it, the reasons, the
// per-metric deltas with significance and the output mismatches that decided
// it.
func writeVerification(out io.Writer, v campaign.Verification) error {
	if _, err := fmt.Fprintf(out, "attempt %d: %s on verification over %d pairs (originally %s); held: %t\n", v.Attempt, v.Decision, v.Pairs, v.Original, v.Confirmed()); err != nil {
		return err
	}
	_, err := io.WriteString(out, campaign.RenderVerificationEvidence(v))
	return err
}

func newScorecardCommand(out io.Writer) *cobra.Command {
	return &cobra.Command{
		Use:   "scorecard CAMPAIGN_DIR...",
		Short: "Summarise campaigns' verdicts by class for the stability criteria",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			rows, err := campaign.Scorecard(args)
			if err != nil {
				return err
			}
			_, err = io.WriteString(out, campaign.RenderScorecard(rows))
			return err
		},
	}
}
