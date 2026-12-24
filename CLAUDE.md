# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## What this is

gotorque is an optimization harness for Go CLIs. AI agents propose small source
patches; deterministic Go code applies them in isolated Git worktrees, builds,
runs the target's own test suite, measures baseline vs. candidate with
interleaved A/B runs, and accepts only when the improvement is statistically
supported and no guardrail regresses.

The governing invariant: **agents advise, code decides.** No model output may
produce a terminal judgment. Every acceptance, rejection, or inconclusive
verdict comes from `internal/campaign/candidate_eval.go` or `internal/policy`.
When adding an agent-facing feature, keep the decision on the deterministic side
of that line.

## Commands

```sh
make hooks                                       # one-time: install the pre-commit gate
make lint                                        # golangci-lint (gocyclo + gocognit + gofmt)
make crap                                        # CRAP report: complexity × coverage risk
make crap-check                                  # CRAP gate, exits 1 above CRAP_THRESHOLD
GOCACHE=/private/tmp/gotorque-cache go test ./... # full suite
go test ./internal/policy/ -run TestEvaluate -v   # single test
go build -o /tmp/gotorque ./cmd/gotorque
```

Requires Go 1.26+, Git, and GNU patch. `benchstat` and `bubblewrap` (Linux) are
optional; the code degrades rather than failing when they are missing.

CLI surface (`internal/cli/root.go`):

```sh
gotorque manifest validate targets/gojq/manifest.json
gotorque optimize --repo /path/to/repo --manifest targets/gojq/manifest.json --adk-stub
gotorque optimize --repo /path/to/repo --manifest targets/gojq/manifest.json --adk
gotorque optimize --repo /path/to/repo --manifest targets/go-jsonnet/manifest.json --adk --tradeoff speed --allow memory=5%
gotorque optimize --repo /path/to/repo --manifest targets/gojq/manifest.json --adk --history <earlier-campaign-dir>
gotorque optimize --repo /path/to/repo --manifest targets/gojq/manifest.json --adk --jev-answers off
gotorque optimize --resume <campaign-dir> --adk
gotorque report <campaign-dir> [--json]
gotorque verify <campaign-dir> [--attempt N] [--pairs 60] [--json]
gotorque optimize --repo /path/to/repo --manifest targets/gojq/manifest.json --null-candidates 50
gotorque scorecard <campaign-dir>...
```

`--adk-stub` runs the whole pipeline with a stub optimizer and `jev.Stub` and
no network. That is the fast way to exercise engine changes end to end, and it is
what CI runs. `--adk` is the optimizer model via OpenRouter plus Jev; it needs
`OPENROUTER_API_KEY` (see `.env`, gitignored), spends tokens, and by default
expects Ollama serving `tev1-16k` locally for Jev (ADR 0049).

## Verifying a change

Run the `verify` skill (`.claude/skills/verify/SKILL.md`) before opening or
updating a pull request. It picks the checks from the diff, including a campaign
that takes a no-op candidate through build, tests, measurement and policy, which
the `--adk-stub` run in CI never does: its patch does not apply.

## Lint gates

`.golangci.yml` enables a curated best-practice set on top of `standard`
(errcheck, govet, ineffassign, staticcheck, unused): errorlint, nilerr, nilnil,
noctx, contextcheck, exhaustive, gosec, gocritic, revive, perfsprint,
testifylint, inamedparam and more, plus `gocyclo` (max 10) and `gocognit`
(max 15) and the `gofmt` formatter. All are enforced in CI. When a function
trips a complexity gate, split it. Do not raise the thresholds. Recent commits
(`afda33e`) follow that pattern: extract the inner loop body into a named
helper.

Two deliberate narrowings, both commented in the config: `gosec`'s G204/G304/
G703 are off because they fire on the harness's core job (running a target's
manifest-defined commands through the allowlisted `internal/toolchain` wrapper,
and reading repository paths it was pointed at), and `revive`'s `exported` and
`package-comments` rules are off because architecture lives in
`docs/architecture.md` and this file, not in per-symbol doc blocks.

Complexity alone does not see whether a test reaches the function, so `make
crap` adds that axis: CRAP = CC² × (1 − coverage)³ + CC, computed by `go-crap`
(pinned in the Makefile) from the `go test -coverprofile` output. At
`CRAP_THRESHOLD` 30 a CC 9 function with 0% coverage scores 90, while a fully
covered one scores 9. The gate exists to catch the uncovered half. Coverage is
measured cross-package (`-coverpkg=./...` in `COVERPKG`): a function exercised
by another package's tests is tested, and a per-package profile reports it as
0%. CI runs `make crap-check` blocking; the backlog is at zero, so a new
function above the threshold fails the build. Platform-exclusive code is
excluded (`CRAP_EXCLUDE` in the Makefile): the sampler adapters' process
plumbing, `sampleMacOS*` on darwin and `sampleLinuxPerf*` on Linux, cannot be
covered on the other OS, so counting them made the gate pass locally and fail
on the identical commit in Linux CI. The exclusion matches by name, so a helper
only an adapter calls takes that prefix; what the adapters return is judged in
`profile.Classify`, which is covered everywhere.

Raising coverage on a flagged function is the preferred fix; splitting it is
the fallback, and excluding it (`--exclude` in the Makefile target) needs a
comment saying why it cannot be tested.

Both gates run before every commit: `make hooks` (once per clone) sets
`core.hooksPath` to `.githooks/`, whose pre-commit hook runs `make lint`, then
`make cover` (tests + coverage profile), then `make crap-scan`. Commit aborts on
failure; `--no-verify` is the escape hatch. The hook is local config, so CI
stays the enforcement point for anyone who has not run `make hooks`, so do not
treat a green local commit as proof CI will pass.

Inside the hook, git exports `GIT_INDEX_FILE`, and `GIT_DIR` too when the
commit is made in a linked worktree. A test that runs git directly inherits
them and writes into the repository being committed. From a worktree, this
once made the repository bare, set a test identity in its config, and
committed fixtures onto the branch. The hook unsets them, and every test
package that builds fixture repositories clears `toolchain.GitScopingEnv()`
in its `TestMain`. A new package that shells out to git needs the same
`TestMain`.

## Architecture

Domain terms are defined in `GLOSSARY.md`. Read `docs/architecture.md` before non-trivial engine work; it is detailed and
deliberately kept current. Keep it that way: a doc-sync commit (`8e92b07`)
exists because sixteen engine commits landed without touching it.

Flow: CLI -> `internal/campaign` engine -> ADK workflow graph
(`internal/orchestrator`) alternating agent nodes with deterministic nodes. The optimizer is the only
model; the analyst and reviewer are Jev nodes, the explorer's workloads are
chosen by code and Jev before the graph starts, and code picks each cycle's
target after the analysis (`planTarget`):

```
run_discovery (once) -> campaign_cycle -> route_campaign (loop to campaign_cycle, or finalize)

campaign_cycle (subgraph, one candidate):
  analyst -> merge_analysis -> optimizer -> evaluate_candidate -> reviewer -> apply_policy
                           \-> skip_candidate (analysis ended the campaign)
```

Package map:

- `internal/campaign`: the engine. `engine.go` owns campaign lifecycle, bounds,
  and applies discovery's evidence to state; `candidate_eval.go` is the deterministic evaluation
  loop (normalize -> worktree -> build -> test gate -> A/B measure -> stats),
  run by the `evaluator` (`evaluator.go`, ADR 0036), which takes no `*Engine`:
  per-caller `evalSettings` (campaign, verify, null) and the `journal`,
  `machine` and `testBaseline` ports (`eval_ports.go`);
  `adk.go` bridges engine state into the ADK graph; `store.go` is bbolt state;
  `excerpts.go` feeds real source windows to the optimizer.
- `internal/orchestrator`: graph construction, node wiring, and `Bench`
  (`bench.go`, ADR 0038), the one port to the engine: `Discovery`, `Excerpts`,
  `Assess` (evidence and verdict), `Settle` (record, promote, tallies) and
  `Note`. The optimizer (`agents.Set`) and the Jev advisors (`CauseAnalyst`,
  `ReviewAnalyst`) are the other seams.
- `internal/agents`: the optimizer agent, OpenAI-compatible provider, model
  routing, and the model-boundary leniency layer (`fence.go`, `decode.go`,
  `types.go`). This layer only removes parse failures; it never relaxes policy.
- `internal/jev`: System One client (`/systemone`; local Ollama `tev1-16k` by
  default, TypeSafe Jev 1.13 on OpenRouter as an opt-in, each pinned to an
  exact build with its own profile), the seven cause questions, their
  measured baselines, and the pure ranking used by the analyst
  (`internal/campaign/causes.go` is the analyst node itself), plus the
  reviewer's hazard questions and the explorer's option question.
- `internal/workload`: reads the boolean options a target's source declares,
  which the explorer (`internal/campaign/explore.go`) turns into discovery
  variants.
- `internal/policy`: pure acceptance decision. No filesystem, process, or
  network access; keep it that way. Improvements are thresholded on the
  Hodges–Lehmann shift, regressions on the mean delta (ADR 0043), and the shift
  may only size a win: a reading whose mean delta points the other way never
  accepts.
- `internal/candidate`: unified-diff normalization, validation, worktrees.
- `internal/toolchain`: allowlisted wrappers for `go`, `git`, `pprof`,
  `benchstat`. It deliberately exposes no general shell API; add a typed method
  rather than a generic `Run(string)`.
- `internal/runner`: sandboxed workload execution (bubblewrap / `sandbox-exec`).
- `internal/discovery`: hot-path discovery, with no `*Engine` (ADR 0037):
  `Run(ctx, Inputs, profile.Sampler, toolchain)` samples the baseline binary
  through the fallback ladder on every acceptance-eligible seed and the
  explorer's option variants, merges the samples weighted by each seed's tier
  weight (ADR 0044), falls back to benchmark profiles, and returns an
  `Evidence` (hot list, weights, the seed samples it came from, unbuffered
  writes, PGO profile, events) that `runDiscoveryStep` applies to state. The
  explorer stays in `campaign` and is passed in as a function.
- `internal/profile`: benchmark/CPU profiling, symbol filtering, source
  position annotation, and the sampler seam: `Sampler` adapters return a
  `Transcript`, `Classify` judges it, `Replay` scripts it for tests.
- `internal/manifest`: target manifest types, defaults, embedded JSON schema.

### Things that are easy to break

- Diff normalization (`internal/candidate/normalize.go`): blank context lines
  in unified diffs are a single space and get trimmed in transit. The
  hunk-termination rules there encode hard-won cases; change them with tests.
- Model-boundary decoding (`internal/agents/fence.go`): a reasoning-only turn
  must become an error, not an empty yield, or ADK kills the run with
  `ErrMultipleOutputs`.
- Campaign bounds (`engine.go`): `max_duration` is charged against persisted
  `ElapsedRunTime` and polled on the wall clock, because Go's monotonic timers
  stop across machine suspend.
- Resume: `--resume DIR` requires re-supplying `--adk` or `--adk-stub` (agent
  clients cannot be serialized) and rejects `--repo`, `--manifest`, and
  `--campaign-dir`. Anything that must survive resume has to be persisted in
  bbolt; in-graph `CampaignState` is rebuilt on every entry. A campaign that
  ran model roles (`ADKMode` set, analyst not `jev`) is refused: it ran model
  roles this build no longer has; start a new campaign.
- Tier eligibility (`manifest.Manifest.AcceptanceEligible`, ADR 0047): whether a
  seed can carry an acceptance is the manifest's `tiers.<tier>.acceptance_eligible`
  and nothing else. `measureSeedWorkloads` measures the eligible seeds for the
  verdict; `measureStressSeeds` measures every other seed and keeps only
  behavior plus the `cpu_time_ns`/`peak_memory_bytes` guardrails, which can veto
  and never carry. Both run inside `measurePass`, which is what the contention
  re-measurement repeats, so a stress reading never survives a pass that was
  thrown away. Adding a loop that picks seeds by tier name re-opens issue
  #101, where three loops kept `stress` seeds out of the candidate's run
  entirely while the docs promised they could veto.
- Test gate (`internal/candidate/patch.go`, `worktree.go`,
  `internal/campaign/testgate.go`): a patch must never be able to edit what
  judges it. Protected paths (tests, `testdata/`, dependency files) are
  checked in every diff header and again in Git's list of changed files after
  apply, because GNU patch can edit a file validation never saw. A
  baseline-passing test that is skipped or missing rejects the candidate.
- Verdict ordering (`internal/orchestrator/bench.go`, ADR 0038): `Assess`
  reaches the verdict before the reviewer node runs and `Settle` records it as
  given, so a review can never change a decision; do not move a policy call
  after the reviewer, and do not let `Settle` recompute. `Settle` writes an
  accepted patch to `accepted/` before the record that refers to it and
  persists the tallies last, so a record on disk always has its promotion and a
  bound never counts an unrecorded verdict. Node names (`finalize_campaign`,
  `apply_policy`, the role names the degrade wrappers report under) and event
  kinds are read by `collectADKResult`, the report, scorecard and triage:
  rename neither.
- Guardrail replication (`internal/policy`, ADR 0040): a `peak_memory_bytes`
  breach rejects only when `Evidence.FreshGuardrails`, measured in a
  confirmation series, breaches too. Both policy call sites (`policyVerdict`
  and `improvementsToConfirm`) must pass the field: a caller that does not
  supply it keeps the old single-series rule, so a forgotten field looks like a
  test failure rather than a silent policy change. Every confirmation series
  records that field, in `confirmRegressions` and `confirmImprovements` alike:
  a reading under the limit on the first series can cross it only once the
  fresh series is pooled in, so record it from the step that ran the series,
  not from the reading that asked for it. The same rule covers a stress seed's
  peak memory (`replicateStressBreach`, ADR 0047): its fresh reading is recorded
  under the seed id, and `recordGuardrailSeries` keeps those workload-keyed
  entries when it replaces the pooled ones — overwriting them puts that breach
  back on the single-series rule. A stress seed's fresh series runs inside
  `measurePass`, before `secondLook`, and no confirmation series re-measures it.
- Confirmation series (`internal/campaign/candidate_eval.go`, `secondLook`): the
  second look runs `confirmRegressions`, then `confirmImprovements`, then
  `confirmSelection`, and one `interleaved-ab-confirmation` job marks it, so a
  candidate never gets two. The two steps that extend every seed run first: a
  selection re-measurement (ADR 0041) *replaces* the workload's runs instead of
  extending them, because the series that selected the workload is where the
  winner's-curse bias lives. Run it after an extending step, or an accept rests
  on the pooled series that still holds the selecting pairs.
- Model streams (`internal/agents/sse.go`): openai-go fails on SSE comment
  keepalives and accepts a stream cut before `response.completed`. Both are
  handled by the body filter, so model calls must keep going through
  `modelClient`.
- The per-node `DeterministicTimeout` covers all of `evaluate_candidate`; it
  is not `minimum_command_timeout` (a per-command floor).
- Sampler seam (`internal/profile/sampler.go`, ADR 0037): an adapter only runs
  processes and returns a `Transcript`; whether that is a sample, a lost
  target, an empty call graph or an idle one is decided in `Classify`, and the
  ladder in `internal/discovery` keys off those errors. Add a new way a sample
  can fail as a recorded transcript in `profile/testdata/transcripts` and a
  `Classify` case, not as an `if` in an adapter. `Idle` means no frame of
  `main` or of a hosted-path package (a module path without a dot reads as
  standard library). Discovery's state fields (`Discovery*`, `PGOProfilePath`)
  are unchanged so a saved campaign resumes; `Run` returns the context's error
  rather than evidence when stopped, and the engine must not mark the step done.
- Profiled source positions must be rewritten repository-relative; the excerpt
  collector rejects absolute paths.
- Patch-shape check (`internal/campaign/shape.go`, ADR 0017): it may only add
  rejections. Every rule must pass the recorded patches that built, so replay
  them before tightening one; a false rejection costs a good candidate.
- Jev baseline (`internal/jev/baseline.go`): valid only for the exact question
  text and state template, per build (`profiles.go`).
  `TestBaselineMatchesQuestions` fails on any edit; re-measure every profiled
  build with `TestLiveBaseline` rather than pasting a new digest. Never
  add the profile to Jev's state: it drags every answer toward what the
  profile is dominated by.
- Function-source transport (`internal/campaign/function_source.go`, ADR
  0022, ADR 0036): `resolveCandidatePatch` reads the target's file from the
  evaluator's base tree (`base_tree.go`), a pristine worktree of the base
  revision that is created on first use, created again if it is not exactly
  that revision with no change, and removed when the evaluation ends. It never
  reads the canonical `Repository` checkout, which a target's own tests can
  dirty (miller's rewrote tracked fixtures there), so a source read added from
  there would build a diff against the wrong tree: keep new source reads on
  the base tree. `patch` on `OptimizerResult` always
  wins over `function_source` when both are set and it holds a hunk that
  changes a line (a blank, prose or no-op `patch` yields, `patchWins`); do not flip that precedence,
  it is the fallback that keeps a model ignoring the instruction from losing
  the attempt outright. When that fallback does fail — `git apply --check`
  and the fuzzy match both refuse the patch — the graph asks the optimizer
  once more inside the same attempt for `function_source`, quoting the refusal
  (ADR 0045, `reaskable`/`reask` in `internal/orchestrator`). The trigger is
  the `candidate.ErrPatchDoesNotApply` sentinel on the evidence's
  `ReaskCause`, one ask per cycle. A `function_source` that ends inside its
  declaration (`truncationError`) and an answer with no code at all
  (`errEmptyProposal`) set the same field (issue #77); there is no second
  trigger. Do not move the ask into evaluation: it takes no
  model role (ADR 0035) and `DeterministicTimeout` bounds it. The second
  answer's record carries the refusal as `ReaskedFor`, so the report says the
  attempt took two optimizer calls; the refusal quoted to the model leaves out
  the toolchain's command line, because it spells the campaign's patch path. `findFuncDecl` matches by `funcName`'s format
  (`causes.go`), not by line number, so a target's `location` line going
  stale between analysis and optimization does not break the match.

## Target manifests

`targets/<name>/manifest.json` is the checked-in contract between a Go CLI repo
and the harness; schema in `internal/manifest/schema/target-manifest-v1.json`,
prose in `docs/target-manifest.md`. Unknown fields are rejected. Defaults live
in the loader (3% minimum improvement, 2% guardrail regression ceiling,
12 candidate patches).

Ten targets are held out (`targets/HELDOUT.md`): they judge whether the harness
generalizes and are never used to develop it. Do not run campaigns on them
while changing the harness, and do not fix a failure they reveal by tuning
against them; stability is claimed on that set, not on the development
targets the fixes came from.

CI globs `targets/*/manifest.json`, so a new target is validated automatically.
`dedupe` and `numstats` point at an unpublished repo, so they validate but
cannot run a campaign.

`internal/manifest/docs_test.go` loads the JSON block out of
`docs/target-manifest.md` through the real loader, so editing that example or
the schema without keeping them consistent fails the test suite by design.

## Model routing

The optimizer is the only model. Its environment variables (model, endpoint,
reasoning effort) and why each defaults as it does are in
`docs/architecture.md` ("Model routing"); the code is
`internal/agents/routing.go` and `openai.go`. Two facts no single file states:

- By default Jev is local: `tev1-16k` on Ollama at `localhost:11434`, no key
  (ADR 0049), and only the optimizer uses `OPENROUTER_API_KEY`. Jev 1.13
  (`GOTORQUE_JEV_MODEL=typesafe/jev-1.13-20260917`) still shares the
  optimizer's OpenRouter account, so with it an empty balance or a revoked key
  takes out every role at once. Each build is ranked against its own profile
  (`internal/jev/profiles.go`); campaign state records the build
  (`State.JevModel`), and a campaign resumes only on the build that started it.
  `internal/jev`'s tests pin Jev 1.13 in `TestMain`, because most of them encode
  its recorded answers.
- Credentials are never persisted into campaign state.
- Jev's answers are stable across campaigns only because of the answer record
  (`internal/campaign/jevanswers.go`, ADR 0042), not because of the campaign
  cache: both are keyed by `jev.Digest`, so `cachingEvaluator` fills
  `req.Model` before digesting, and only `--adk` attaches the record, because
  a `--adk-stub` campaign would otherwise record `jev.Stub`'s answers under
  the pinned build's key.

## Commit messages

Subject lines are imperative and state the effect ("Bind max_duration to the
wall clock, not to process uptime"). Bodies explain the failure mode that
motivated the change and what evidence covers it, not a summary of the diff.
