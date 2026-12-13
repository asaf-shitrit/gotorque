# Architecture

## Responsibility split

Google ADK Go 2.x is the internal orchestration runtime. It does not
reimplement deterministic Go, Git, profiling, coverage, or statistical tools.

```text
CLI
    |
    v
in-process campaign engine
    |
    v
ADK workflow graph -------- campaign state and artifacts (bbolt)
    |
    +-- deterministic nodes: inspect, discovery, evaluate candidate, policy, routing
    |
    +-- optimizer: the only model role
    |
    +-- Jev (TypeSafe): analyst, reviewer and explorer questions, ranked in code
```

Campaign state lives in a bbolt store (`campaign.db`) inside the campaign
directory. State is saved before every event append, so an interrupted run
resumes from the last persisted step. Artifacts (run stdout and stderr,
coverage files, profiles, patches, benchstat samples) are content-addressed
under the campaign directory.

## ADK workflow

The workflow is a bounded graph rather than an unconstrained chat loop. The
optimizer is the only node that calls a model. The analyst and reviewer are
function nodes over `Dependencies.Causes` and `Dependencies.Review`, which Jev
answers (ADR 0035). Nothing plans a cycle before discovery: the extra workloads
are chosen before the graph starts (Jev explorer, below), and code chooses each
cycle's target after the analysis (`planTarget`). The actual node sequence
built by `internal/orchestrator` is:

```text
initialize_campaign
  -> run_discovery (deterministic; once per graph entry: baseline discovery evidence)
  -> campaign_cycle (subgraph; one candidate per run)
       analyst (Jev cause classification, ranked in code)
       -> merge_analysis (deterministic; attach source excerpts)
            continue -> optimizer (one focused patch)
                        -> evaluate_candidate (deterministic; see below; the acceptance
                           policy judges the evidence here, so the verdict exists
                           before the reviewer runs)
                             reask -> back to optimizer, once per attempt, carrying a
                               pre-build refusal (ADR 0045)
                             continue -> reviewer (Jev behaviour-hazard checks, advisory only)
                        -> apply_policy (deterministic; counts the verdict and settles
                           it: the record, the accepted patch, the tallies)
            finish   -> skip_candidate (the analysis ended the campaign)
  -> route_campaign
        continue -> back to campaign_cycle
        finish   -> finalize_campaign
```

One cycle is its own ADK subgraph (`workflow.NewWorkflowNode`), and the loop
runs in the outer graph. The subgraph's output is its terminal node's output,
the campaign state from `apply_policy` or `skip_candidate`, and that is what
`route_campaign` judges; a stop decided by `merge_analysis` reaches it with
`StopReason` already set and passes straight to `finalize_campaign`. ADK
strips the `Output` from the events a subgraph forwards, so a reader of the
runner's events sees a cycle's settled state on `route_campaign`, not on
`apply_policy`. Inner nodes' event paths gain a `campaign_cycle@1/` segment;
the readers match node names by substring, so they are unaffected.

The route node stops the loop when the manifest's maximum candidate count or
consecutive-failure limit is reached; the engine's `max_duration` bound (see
Campaign bounds) can also end a run from outside the graph, at whatever node
is executing when it expires.

The graph reaches the deterministic half through one port, `Bench`
(`internal/orchestrator/bench.go`, ADR 0038), and the engine is its only
production adapter (`engineBench` in `internal/campaign/adk.go`). `Discovery`
returns the evidence the engine finished before the graph started, once per
graph entry; `Excerpts` reads source windows around the hot paths and its
failure only costs the cycle its excerpts; `Assess` evaluates a proposal and
returns the evidence together with the acceptance policy's verdict, reached
before the reviewer runs; `Settle` records that verdict as given, promotes an
accepted patch, and persists the tallies; `Note` reports the campaign
starting, a role degrading or being repaired, a role asked again within an
attempt, and the campaign finishing. The
optimizer (`agents.Set`) and the two Jev advisors (`CauseAnalyst`,
`ReviewAnalyst`) stay separate seams, because they are the parts that vary
(live or stubbed) and degrade. Tests drive the graph with one `fakeBench`.

A role whose call fails degrades to an empty result (`role_degraded`) instead
of ending the run, because every role has a deterministic fallback for an
absent answer. A provider that is down, or a revoked key, used to exploit that:
every role degraded on every cycle, the optimizer's empty patch was rejected as
if a model had written it, and the campaign ended `completed` at the rejection
streak, blaming the patches for the provider. Each degraded role appends to
`CampaignState.CycleFailures`. How a campaign ends is decided in one place,
`ended` (`internal/orchestrator/termination.go`), at three checkpoints: before
the first cycle, after the analysis and after each verdict. The graph only
routes on its answer. The optimizer's failures count toward an outage; a
failing Jev role degrades to discovery's hot paths or no concerns. Jev and the
optimizer share one OpenRouter account (ADR 0030), though, so when the analyst
answered for no hot function in a campaign that stops on an empty ranking,
`ended` stops it as `analysis unavailable`, failed, instead of reporting that
the analysis flagged nothing (#86). When the optimizer
fails in two consecutive cycles (`outageCycles`), the campaign stops with a
stop reason naming the last failure, and `finishCampaign` returns
`ErrProviderUnavailable`, so it ends `failed` and can be resumed once the
provider answers. A cycle in which the optimizer succeeds clears the record, so
failures that are not consecutive never add up to an outage. One failed cycle
is not enough because the degrading wrapper already absorbs a single failed
call, and one slow cycle had ended a gojq campaign two candidates early.
Permanent HTTP statuses are still not retried, so a revoked key stops a
campaign within two quick cycles.

The final acceptance transition is
always produced by deterministic policy (`internal/policy`); agent output,
including the reviewer's recommendation, never decides acceptance by itself.

## Candidate evaluation loop

`internal/campaign/candidate_eval.go` runs the deterministic half of each
candidate cycle. The model never self-approves: every terminal judgment is
produced here or in policy.

Evaluation is its own module (ADR 0036, superseding 0009): an unexported
`evaluator` (`evaluator.go`) that holds no `*Engine`. `Engine.newEvaluator`
copies in what an evaluation needs from the campaign's current state, once per
call, and `evaluate(ctx, req, settings)` returns the
`orchestrator.CandidateEvidence` the graph consumes; `Engine.evaluateCandidate`
is the campaign's thin wrapper. What differs between the three callers is an
argument, `evalSettings`: a campaign attempt (25 pairs, the repeat and
accepted-fix refusals from `knownCandidates`, the PGO lane, the campaign's own
test baseline), a verification (its pair count, no refusals, no PGO lane, a
scratch copy of the test baseline) and a null candidate (the campaign's).
Confirmation notes name the pair count that ran. Three ports (`eval_ports.go`)
are the places evaluation reaches outside itself, each with a second adapter:
`journal` (events and sandbox isolation notes; the campaign's adapter saves
synchronously), `machine` (load, the contended threshold and the quiet wait;
tests script a load burst) and `testBaseline` (what the test gate holds a
candidate to and may narrow; the campaign's adapter writes the persisted
state, verification's is a copy). Toolchain and runner stay concrete. Verdicts
are recorded by one function, `persistVerdict`, for the graph's settlement
(`Settle`) and the null loop alike. `Settle` writes an accepted patch to
`accepted/` before the record that refers to it, saves the record with its
accepted marker in one state, and persists the tallies last, so a record on
disk always has its promotion and a stop bound never counts a verdict that is
not recorded.

0. **Transport resolution (ADR 0022).** With a code-chosen target, the
   optimizer may return `function_source` (the target function's complete new
   declaration) and `imports` instead of a hand-written `patch`.
   `resolveCandidatePatch` in `internal/campaign/function_source.go` chooses
   which the rest of the loop sees: a `patch` holding a hunk always wins (it
   is also the only transport when there is no target), otherwise a target
   plus a non-empty `function_source` builds the diff deterministically. A
   `patch` with no hunk (two cue answers carried a lone newline) yields to a
   `function_source` when one came with it, and is judged as before when
   none did. Each answer is kept as `patches/<id>.proposal.json` beside the
   diff built from it. Building
   parses the target's file at the base revision, finds the `FuncDecl` named
   `target.Function` (the same format `causes.go`'s `funcName` produces),
   splices the gofmt'd new declaration over it (keeping the old doc comment
   unless the new source carries one), with any new helper functions after it
   and any new package-level `var`, `const` or `type` before it. A name the
   file already declares is refused, as is an `import` block (imports have
   their own field). Held-out dyff's optimizer hoisted a per-call map literal
   into a package-level `var`, which a hand-written diff may do and this path
   used to reject. Building then adds any missing imports, drops any
   import the replacement took the file's last use of, and diffs the
   result against the original with `toolchain.DiffFiles`
   (`git diff --no-index`, headers rewritten to the repository-relative path).
   A step that fails — function not found, `function_source` that does not
   parse as exactly one matching declaration, an empty diff — is a pre-build
   rejection, `Unmeasured`, exactly like a hand-written patch that fails
   `git apply --check`. What reaches step 1 is always a unified diff; nothing
   past this point can tell which transport produced it, which is the point.
   `domain.Candidate.Transport` records which one did, for the report.
   One of those rejections is answered instead of recorded: with a
   code-chosen target, an answer that hand-wrote a patch, sent no
   `function_source`, and had it refused by git is asked once more inside the
   same attempt, for `function_source`, with the refusal quoted (ADR 0045,
   `reaskable` in `internal/orchestrator`). The trigger is the
   `candidate.ErrPatchDoesNotApply` sentinel reaching the evidence as
   `ReaskCause`. Two more refusals set the same field (issue #77): a
   `function_source` whose parse fails at the end of the text
   (`truncationError`), quoted with the declaration's line count at the base
   revision, and an answer with no code at all (`errEmptyProposal`). The
   second answer is judged by every gate the first would
   have faced, and the answer that was refused earns no verdict. The answer
   that survives carries the refusal as `ReaskedFor`, so the record and
   `report.md` say the attempt took two optimizer calls.
1. **Diff validation and normalization.** The proposed unified diff is
   normalized by `internal/candidate/normalize.go`, which repairs hunk line
   counts, truncates hunks at the first malformed body line, drops emptied
   hunks with their file headers, and canonicalizes the trailing newline.
   It also restores blank context lines. A unified diff writes a blank source
   line as a single space, and that lone trailing space is the first thing
   lost when a diff crosses a model, a JSON string, or anything that trims
   line ends; ending a hunk at every empty line truncated genuine patches at
   their first blank source line, and when the blank fell on the first body
   line the hunk emptied out, its file headers went with it, and the campaign
   rejected a valid candidate as a malformed diff. A hunk body is contiguous,
   so an empty run with more body lines after it can only be blank context,
   while an empty run at the end is trailing slack and still ends the hunk.
   `ValidateUnifiedDiff` then rejects empty or oversized patches, binary
   content, diagnostic instrumentation files, and, depending on the
   manifest's optimization policy, prohibited techniques such as `unsafe`,
   assembly, or cgo. It checks every name git apply or patch could act on:
   `---`, `+++`, `diff --git`, rename/copy, `***` and `Index:` headers, each as
   written and as `-p1` strips it, deletions to `/dev/null` included. Paths
   that escape the repository are rejected, and so are protected paths:
   `go.mod`, `go.sum`, `go.work`, `go.work.sum`, `default.pgo`, `vendor/`,
   `*_test.go`, `testdata/`, `.git` and `.gitattributes`. Mode, symlink,
   submodule and git-binary changes are refused too. The test files are on
   that list because they define the gate in step 4: a patch that can edit a
   golden file or skip an assertion can make itself pass. Checking only `+++`
   paths let a deletion (`+++ /dev/null`) or a rename past the dependency
   rule.
2. **Isolated worktree at the base revision.** A Git worktree is created from
   the recorded base revision under the campaign directory. The normalized
   patch is applied with strict `git apply --check`; when that fails because
   model context lines are approximate, GNU patch with `--fuzz=5` is tried as
   a fallback. patch picks its target file by its own rules, not by the
   header validation read: with `--- a/go.mod` / `+++ b/other.go` it edits
   `go.mod`, and it follows a tracked symlink into `testdata/` that git
   apply refuses. So once the patch is applied, `toolchain.ChangedFiles`
   lists every path Git sees as changed in the worktree, ignored and
   untracked files included. A protected path or a new symlink rejects the
   candidate before build, with the path named in its failure detail. Apply
   errors are returned with captured stderr so the optimizer can see why its
   diff was rejected.
   The applied change is then held to its shape (ADR 0017,
   `internal/campaign/shape.go`), read from `toolchain.ChangedLines`, Git's
   zero-context diff of the worktree. Every changed Go file must parse; a
   selector on a common standard package (`bufio.`, `strings.`, `strconv.`...)
   on a changed line must be imported, unless the file or package declares
   that name. With a code-chosen target, no existing function other than
   the target may change; imports, package-level declarations and wholly new
   helpers may. And for the three causes whose remedy has one recognisable
   mechanism, the added lines must carry it: a `bufio.` reader or writer
   (flushed, when it is a writer) for unbuffered I/O, a `strings.Builder`,
   `bytes.Buffer`, `strconv.`, `append(` or `Grow(` for string building, a
   `make(` or `Grow(` for preallocation. A string-building patch may also
   take the cost away instead of adding a mechanism: a net removal of a
   `string(...)` conversion, a string concatenation or a `fmt.Sprint*` call
   passes the same rule (issue #76). A failure rejects before build with
   the reason as failure detail. A target function that wraps a writer in a
   `bufio.Writer` must also route every write through it: a direct write left
   on the wrapped writer lands before the buffered output and reorders it,
   which is how a gojq patch that buffered `printValues`' values but not its
   newlines reached the test gate. A patch that rewrites a keyed struct
   literal may not drop a field from it, nor switch one to a bare `true`,
   `false`, `nil`, `""` or empty composite (`checkLiteralDrift`): a
   function_source rewrite of fzf's `defaultOptions` buffered the Printer as
   asked and retyped the `Options` literal from memory, losing `Unicode` and
   turning `ClearOnExit` off, and fzf's tests passed it. Over the 186 patches
   recorded before it the rule never fired (`TestLiteralDriftReplaysRecordedPatches`
   replays them when the work directory is present). The check can only add a
   rejection: when Git cannot produce the diff, the build decides as before.
3. **Release build.** The patched tree is built with release-equivalent flags
   into the campaign builds directory. Build failures end the attempt with
   the compiler stderr attached to the candidate record. When
   `target.build.directory` names a nested Go module (ADR 0023, e.g.
   `alecthomas/chroma`'s `cmd/chroma`, which keeps its own go.mod with a
   `replace ../../`), the build runs with that directory as `go build`'s
   working directory and `target.build.package` resolves relative to it;
   every build in the campaign — baseline, its coverage twin, every
   candidate, and the PGO lane's baseline/candidate pair — does the same.
   Left unset, a build runs from the repository root exactly as before ADR
   0023. The upstream test-suite gate below and discovery's benchmark
   profiling stay root-module-only regardless.

   A candidate that fails in steps 1-3 is recorded as `unmeasured`: it says
   nothing about its target, so `planTarget` hands the same target to the
   next cycle, with the reason in `prior_candidates`. A second unmeasured
   attempt closes the target, so one the optimizer cannot patch does not
   hold the campaign.
4. **Upstream test-suite gate.** `go test -json` must not regress against the
   unpatched revision before measurement starts: the campaign runs the
   target's own suite once during baseline discovery, records the failing
   tests it finds there (`baseline_test_failures`), and rejects a candidate
   only for failures absent from that set. Without the subtraction an
   environment-drifted suite rejects everything — on Go 1.27 gojq's tests
   assert an `encoding/json` error string a later release changed, so no
   patch could ever have passed — and a test failure that predates the patch
   is evidence about the operator's toolchain, not about the candidate. A
   baseline run whose tests never executed at all (build or setup failure)
   stops the campaign instead, because subtracting it would leave the gate
   switched off while still reporting verdicts. The baseline run also
   records every test that passed, subtests included
   (`baseline_test_passes`). Every `go test` the harness runs passes
   `-vet=off`: the gate asks about behavior, and a vet finding in upstream
   test code stops the whole package's tests building. Under Go 1.26 that
   silently removed 565 of otto's interpreter tests from its gate. Comparing failures alone never noticed a
   baseline-passing test that the candidate run skipped or never ran, so a
   test disabled by the patch passed the gate. Every candidate run is now
   classified, clean exits included, and a candidate is rejected when any
   baseline-passing test fails, skips, or does not run. The rejection is
   made without any timing comparison, and the report names the tests. State
   written before the pass set existed re-runs the baseline step once
   (`CompletedSteps["baseline_test_passes"]`) instead of running the rest of
   the campaign without the check. A test can name its subtests from a
   random seed (cue's `TestSortRandom` runs one subtest per permutation of
   random inputs), so a baseline pass may simply not recur. When a
   candidate's only fault is baseline passes that did not run,
   `pruneUnstablePasses` re-runs the unpatched suite with `-count=1` (the
   test cache would replay the first run) and stops requiring every test
   that run does not pass either, then judges the candidate again. A
   subtest missing from that run marks its top-level test's whole subtree
   as regenerated per run, so none of its subtests stay required; the
   top-level test does, and it fails whenever a subtest fails. Dropping only
   the names that vanished never converged on cue: 2452 were dropped and the
   next candidate still missed another permutation subtest. The re-run
   is of the base revision, so a patch cannot decide what counts as
   unstable, and a test that passes again stays required. A campaign spends at
   most two such re-runs (`maxBaselineRechecks`). The baseline suite, like
   every candidate's, runs in a fresh worktree at the base revision, never
   in the canonical checkout: miller's tests rewrite tracked fixtures.
5. **Interleaved A/B measurement.** For each seed whose tier the manifest
   makes acceptance-eligible (its `tiers.<tier>.acceptance_eligible`, ADR
   0046), baseline and candidate binaries are measured in serialized
   alternating pairs (twenty-five pairs per workload, the side that runs first
   alternating pair by pair) so CPU
   contention affects both sides equally. The pair count is sized against the
   noise of short CLI workloads: a target that runs for 10-25 ms per seed
   carries 6-8% per-run spread, and at seven pairs a real 3.75% win measured
   as unsupported while thirty pairs resolved the same effect at p<1e-4.
   Interleaving cancels steady load, not load that comes and goes, so the
   one-minute load average is sampled before and after a candidate's
   measurement (`loadavg.go`) and recorded on its record. The report flags a
   candidate whose load exceeded 0.7 per CPU as contended; the
   verdict never reads it. Before measuring, the engine also waits up to
   three minutes for the load to fall under that threshold (`quietWaiter`),
   because the contention seen in practice came in bursts of a few minutes;
   a wait that runs out is recorded and the candidate is measured anyway.
   The wait only protects the start, so when the load sampled after the
   pairs is contended the engine discards them, waits again and measures
   every seed once more from scratch (`measureSeedsOnQuietMachine`); only the
   second pass reaches the verdict, and the report names the discarded
   pass's load. A pass is the eligible seeds plus, per ADR 0047, the seeds
   that can only veto, so a burst during a stress series is discarded with
   the rest instead of reaching the verdict.
   Tests, which disable local isolation, never wait. `gotorque verify DIR` checks an accepted verdict
   after the fact: it evaluates each accepted candidate again from its
   recorded patch through the same evaluation and policy, with 60 pairs per
   workload by default instead of 25 and with the duplicate and accepted-fix
   refusals and the PGO lane off, and records whether the acceptance held. It
   prints the policy's reasons, every metric comparison with its delta and
   significance, and the output variants that differed under the verdict line
   (`--json` emits the verifications alone on stdout, with the engine's
   progress on stderr), and the report's Verification
   section carries the same detail, so reading why an accept did not hold never
   means opening the campaign database. Its
   test gate narrows a scratch copy of the baseline, never the campaign's. It automates the
   re-measurement that exposed overnight-miller-1's false acceptance. `--null-candidates N` measures the other
   side: instead of running agents, the campaign evaluates N code-generated
   candidates that each add one comment line after a build-package file's
   package clause (`runNullCandidates`, which builds each patch against the base tree). The code is identical and only line
   numbers move, so a sound harness accepts none of them and rejects almost
   none; the run's verdicts are its false-acceptance and false-rejection
   rates. `gotorque scorecard` reads the persisted bound
   (`null_candidates`, above zero for such a campaign) and reports those
   campaigns in their own section, so a null accept can never be added
   to an agent campaign's accepted, verified or held column. An A/A check on csvtk (the same binary on both
   sides, fifty pairs, baseline first) found no order bias, but the same check
   on miller's filter-value-threshold found the second run of each pair 2.66%
   slower in 41 of 60 pairs with byte-identical binaries, enough to reject
   candidates against the 2% guardrail. Runs therefore alternate which side
   goes first (`RunInterleaved`, ABBA), so a position effect falls on both
   sides equally.
   Before the pairs run, the baseline
   is executed twice against itself: if two identical runs produce different
   stdout digests, the workload is treated as nondeterministic and behavior
   comparison switches to an order-insensitive sorted-lines digest, so
   cosmetic row ordering cannot reject a behavior-preserving patch. Two runs
   miss output that varies only sometimes (scc's `--by-file` rows for files
   with equal counts came out in a different order in 31 of 40 runs), so the
   same switch is made whenever the baseline's own repetitions in the A/B
   series printed different stdout (`sameStdout`).
   Exit codes must match in all cases. When an eligible reading (below)
   regresses past the limit without significance, every acceptance-eligible
   workload is measured over a second series of twenty-five pairs, held to
   the same behavior check, and every comparison is derived again from both
   series (`confirmRegressions`, ADR 0016). A `peak_memory_bytes` breach that
   is already significant gets the same series for a different reason
   (`policy.GuardrailsToReplicate`, ADR 0040): peak RSS is a per-run
   high-water mark that steps with allocator and GC pacing, so it rejects only
   when the fresh series' own readings reproduce the breach, and those
   readings are kept in `Evidence.FreshGuardrails` for the policy and the
   report. Every confirmation series records that reading, whichever step
   asked for it: a peak-memory reading under the limit on the first series can
   cross it only once the fresh series is pooled in, so a breach without
   significance that runs the series as an unconfirmed guardrail, or a
   borderline accept that runs it from `confirmImprovements`, would leave the
   policy judging the pooled reading alone if the fresh one were not recorded.
   The first series' own readings of the re-measured guardrails go in
   `Evidence.FirstSeriesGuardrails`, because the pooled comparisons hold one
   value for both series once the fresh one has run, and a reason that says
   what the first series read has to quote what it produced. All workloads
   are extended, not only the one that read high, because the pooled reading
   folds them per repetition. The second series has no budget of its own: it
   costs what the first did, and the campaign deadline bounds both. The same thing
   happens on the acceptance side: when the candidate would otherwise end
   inconclusive only because an eligible reading improved by at least
   `minimum_improvement_percent` without statistical support, and nothing is
   about to reject it, every workload is measured again the same way
   (`confirmImprovements`, ADR 0021). An accept that rests on a borderline
   win, the best supported improvement clearing the minimum by less than a
   factor of two (`policy.BorderlineImprovements`), is measured again the
   same way before the verdict (ADR 0034): held-out dyff was accepted on a
   supported -3.16% against 3% and verified at -2.17%. That covers a pooled
   accept. An accept that rests on one workload's reading chose it because it
   read best of several, so the winner's curse sits in the reading itself: that
   workload alone is measured over a fresh series and the verdict rests on it
   alone, the selecting series replaced rather than extended (`confirmSelection`,
   `policy.SelectedImprovements`, ADR 0041). The rule repeats while the verdict
   still rests on a per-workload reading, measuring each such workload at most
   once more, so a fresh reading that no longer clears the bar cannot hand the
   accept to the reading that selected it. The regression and improvement
   confirmations run at most one series per candidate between them: if the
   regression confirmation already extended every seed, the improvement check
   runs no series of its own. Selection is the exception, and runs its fresh
   series even then: an extended seed is not a replaced one, so the pairs that
   selected the workload would still be in a pooled reading. That fresh series
   is as long as the one it replaces, because the pooled reading folds the
   seeds per repetition.
6. **Statistics.** The A/B series are paired by index (`RunInterleaved`
   alternates which side of a pair runs first), so each metric is judged by a
   two-sided Wilcoxon signed-rank test on the per-pair differences
   (`internal/campaign/paired.go`, `p < 0.05`, ADR 0048). Drift of the
   machine between pairs moves both halves of a pair together and cancels in
   the difference, where a two-sample test counts it as noise. Support is
   never reported from fewer than four pairs. Two series that cannot be paired
   (unequal lengths, fewer than four whole pairs) are compared as independent
   samples with a Welch t-test against a conservative critical value
   (`|t| > 2.2`, roughly p < 0.05), which is the path ADRs 0004 to 0043
   describe. When the optional `benchstat` binary is installed
   (`internal/campaign/benchstat.go`), raw wall-time samples are written per
   workload and its output is kept for the report. For paired series it does
   not decide, because its rank test compares the two columns as independent
   samples; for unpaired ones a parseable p-value below 0.05
   grants support, a parseable but insignificant p-value withdraws support
   the coarse t-test may have granted, and delta-only legacy output is
   informational and can never grant support by itself. Each comparison
   also records `significant`, and `test` (`wilcoxon_signed_rank` or `welch`)
   with `p_value` for the signed-rank test. That is not the same as support. Support has a
   second route, for a reading that is **not** an improvement: when the 95%
   interval of its delta lies entirely below the metric's regression limit
   (`policy.RegressionLimit`: the guardrail's own
   `maximum_regression_percent`, which is where `--tradeoff` and `--allow`
   land, or the manifest's `maximum_guardrail_regression_percent`), the data
   confidently rules out a material regression even though no significant
   change was detected, which is what a jittery flat guardrail needs. An
   improvement gets no such support: ruling out a regression says nothing
   about whether a win is real, so an improved reading is supported only when
   it is significant (ADR 0039). The interval of a paired reading is built from
   the standard error of the per-pair differences. `significant` is what a
   regression is judged on. Trimmed benchstat
   output is kept in the candidate record for reports. Representative
   workloads are folded per repetition before the pooled comparison: the
   mean across workloads for wall and CPU time, the maximum for peak memory,
   which is a high-water mark rather than an additive quantity. Concatenating
   raw samples from workloads of different scale instead inflates the pooled
   spread with between-workload variance: on gron a real 20.8% win on the
   large workload produced a pooled `t` of 1.06 against 10.69 measured on the
   affected workload alone, and the candidate was reported inconclusive.

   Acceptance does not threshold on that mean. Every sample-derived
   comparison also records a Hodges–Lehmann shift (`shift_percent`, ADR
   0043): the median of every candidate-minus-baseline pairwise difference, as
   a percentage of the baseline median (`campaign.hodgesLehmannShift`,
   `robustShiftPercent`). `policy.ImprovementDelta` returns the shift when one
   was measured and the mean otherwise, and acceptance, the accept reason and
   both confirmation triggers (ADR 0021, ADR 0034) read it. The shift may only
   size a win, not create one: `policy.estimatorsAgree` refuses a reading whose
   mean delta points the other way, because support there came from
   `metricSupport`'s equivalence branch, which rules out a regression rather
   than showing a win. The regression
   and guardrail checks deliberately keep the mean delta: in the recorded
   replay a robust regression reading turned six A/A null candidates from
   inconclusive into rejected, and a robust estimate can understate a real
   regression as easily as a real win. The report prints both columns. The
   replay gate is `TestRecordedVerdictsSurviveTheRobustShift`; its checked-in
   fixtures (`internal/campaign/testdata/replay-campaigns`) run it in CI, and it
   also replays `~/projects/gotorque-work/campaigns` (or
   `GOTORQUE_REPLAY_CAMPAIGNS`) when they are present. It skips every campaign
   on a held-out target.

### What a verdict rests on

Acceptance is decided over the set of **acceptance-eligible readings**: the
pooled primary metric plus one comparison per seed whose tier the manifest
makes acceptance-eligible (`measureSeedWorkloads` skips the rest, so every
per-workload primary comparison is eligible by construction). A checked-in
manifest makes `representative` eligible and `plausible`/`stress` not. A
candidate passes when any member of that set improves by
at least the manifest's `minimum_improvement_percent` with statistical
support — read from the Hodges–Lehmann shift (ADR 0043), with the mean delta
agreeing that the reading improved — and no member
regresses significantly past `maximum_guardrail_regression_percent`, read from
the mean delta.

Two further gates come from workloads that cannot carry an acceptance. Every
seed whose tier is not eligible is measured too, in the same pass as the
eligible seeds (`measureStressSeeds`, from `measurePass`), so a contended pass
re-measures them with the rest, and two things there can reject: a behavior
mismatch, compared exactly as an eligible seed's is, and a regression of
`cpu_time_ns` or `peak_memory_bytes` past its limit with statistical support.
The candidate's `wall_time_ns` on those seeds is never compared, so nothing
measured there can carry an acceptance. This is the stress veto the target
manifest has documented since it described its tiers; before ADR 0047 the
candidate was never run on those seeds at all. A `peak_memory_bytes` breach
there follows the same replication rule as the pooled one (ADR 0040): the
engine measures one fresh series on that seed, and the veto stands only when
the fresh reading breaches too (`replicateStressBreach`). The fresh reading is
recorded in `Evidence.FreshGuardrails` under the seed id, because a stress
reading is never pooled with the series it is checked against.

The guardrails themselves (`peak_memory_bytes`, `cpu_time_ns`,
`binary_size_bytes` by default) are checked on the pooled comparisons as
before. The reason names the workload the verdict rests on, and the candidate
record keeps the out-of-acceptance readings so the report can show them.

Those limits come from the manifest's performance block unless the campaign
was started with a trade-off (`--tradeoff speed|balanced|lean`, `--allow
metric=percent`, ADR 0020). `manifest.Tradeoff.Apply` resolves it once, in
`Create`, into the campaign's copy of the manifest: `policyConfigFromManifest`
is the only reader of the performance block, so verdicts, the confirmation
series and resume all see the same limits with no second code path.
`State.Tradeoff` records where they came from, and the report's "Judged under"
line states them. ADR 0020 left discovery targeting a manifest's memory
objective as an open limitation: discovery profiled CPU regardless, so `lean`
found memory wins only where CPU-hot code also allocated. ADR 0024 closes it
(see the Jev cause analyst and discovery sections above): the resolved
objective ranks allocation causes first and, when the module has benchmarks,
adds a benchmark `alloc_space` profile's hot functions to discovery's list.

Eligibility is encoded in the comparison, not in its name. A
`domain.MetricComparison` carries the canonical `metric` plus the `workload` it
was measured on, where an empty workload *is* the pooled reading. That replaced
a string convention — `<workloadID>/<metric>` for a single workload, the bare
metric for the pool — which the engine built, the campaign re-parsed to decide
eligibility, and the policy parsed again to name the workload in its reason.
Three packages had to agree on one format, and the workload it printed was the
derived run identifier rather than the seed id an operator writes in the
manifest. Comparisons and sample rows now carry the manifest seed id, so a
verdict reads `workload "flatten-users" improved by 4.40%`; policy still holds
every decision and still touches no filesystem, process, or network.

A regression over the limit rejects only when it is significant, if the
manifest asks for statistical support (ADR 0016). On the point estimate
alone, a no-op patch measured against itself on gron was rejected in 12 of
30 trials: bursts of slow runs moved a 25-pair mean past 2% on a seed whose
median had not moved, and a live campaign lost a -20.4% supported win to a
small-doc reading of +4.01% benchstat did not find significant. Before a
reading reaches the policy unresolved, the engine measures again (step 5),
so a real regression 25 pairs could not resolve still has more samples to
show up in. Under this rule the same 30 trials rejected one, on a reading
benchstat called significant, and accepted none. A reading that stays over
the limit without significance does not reject, and the verdict names it
(`workload "small-doc" read +4.01%, over the 2.00% limit, but the difference
is not statistically significant`). `policy.UnconfirmedRegressions` is the
rule both the engine and the verdict use, so what the engine measures again
is exactly what the policy would otherwise wave through.

The same noise floor works the other way: an eligible reading that improved by
at least `minimum_improvement_percent` but lacks statistical support leaves the
candidate inconclusive rather than accepted, and 25 pairs often cannot resolve
a 5-10% effect on a short CLI workload — three live yq candidates read 11.55%,
9.51% and 5.39% improvements that were discarded this way. When the candidate
would otherwise end inconclusive only for that reason, with nothing about to
reject it, the engine measures every representative workload again the same
way it does for a regression (`confirmImprovements`, ADR 0021), using
`policy.UnconfirmedImprovements` as the mirrored predicate. At most one extra
series runs per candidate: if the regression confirmation already extended
every seed, the improvement check does not run a second. An accept resting on a
per-workload reading takes the same second look the other way (ADR 0041): that
workload alone is measured again from scratch and judged on the fresh series
alone, because a reading chosen as the best of k noisy estimates is biased
upward and pooling the fresh pairs with the selecting ones keeps the bias.

The pooled figure alone was the wrong instrument. A seed whose measured run is
mostly process startup cannot be improved by any patch, so pooling it dilutes
real wins toward zero: on gron the large-document seed improved 3.35% with
support (benchstat p=0.006) while the 41-byte seed sat at -0.81% unsupported,
which pooled to -2.53% against a 3% bar — a supported win reported as
inconclusive. The eligible set is supplied by the engine, which owns the
manifest and the tier rules; `internal/policy` still holds every decision and
still touches no filesystem, process, or network.

The acceptance criteria themselves come from the target's manifest
(`performance.minimum_improvement_percent`, `maximum_guardrail_regression_percent`,
`primary_metric`, `guardrails`, `statistical_support_required`). They used to
be loaded, validated, and then ignored, because the policy was handed
`policy.DefaultConfig()`; the defaults now fill in only what a manifest leaves
out.
   Folding leaves the reported delta unchanged, because dividing every sample
   by a constant leaves a Welch t unchanged.
7. **Policy.** `internal/policy` applies the fixed verdict order: behavior
   and safety failures are hard rejections; missing evidence or a primary
   metric that is not statistically supported or improves less than 3 percent
   is inconclusive; a guardrail (CPU time, peak memory, binary size) or an
   eligible reading that regresses past its limit rejects when the
   difference is significant (ADR 0016, extended to guardrails by ADR 0033),
   or on the point estimate alone when the manifest turns
   `statistical_support_required` off. An insignificant over-limit reading
   first gets a second series of pairs (`confirmRegressions`); if it stays
   insignificant it is named in the reasons and neither rejects nor makes the
   candidate inconclusive. A consistent regression is significant even with
   no spread, and binary size compares exact sizes, so a real regression still
   rejects: on the point estimate, 20 comment-only null candidates on gron lost
   2 to `cpu_time_ns` noise (+2.16%, +3.06%). Peak memory is the one
   exception, because a high-water mark can read high with support from one
   contended run or one GC step: its breach rejects only when a fresh series'
   own readings breach too (ADR 0040, `policy.GuardrailsToReplicate`), and one
   that does not reproduce is named in the reasons with both readings. That
   holds whether the breach was significant on the first series or only became
   significant once the confirmation series was pooled in, and the reason says
   which of the two it was. A
   guardrail within
   its limit never needs support: demanding proof of the absence of a
   regression from a jittery high-water mark once reported inconclusive for
   a candidate that moved it by a fraction of the limit. Every verdict is persisted with
   reasons and metric comparisons. An evaluation that never reached a
   behavior comparison carries a `FailureSummary` naming what actually
   happened (the patch failed to apply, the build failed, the upstream test
   suite failed) and policy reports that instead of the behavior-mismatch
   reason, which would misdescribe the rejection to anyone reading a report.

## Source-excerpt enrichment

After the analyst reports hot paths, `merge_analysis` calls
`internal/campaign/excerpts.go` (best effort, deterministic). The candidate
locations are the analyst's hot paths followed by discovery's own measured
locations (`discovery_hot_functions`, marked `measured during discovery`), so
a turn in which the analyst reports nothing resolvable still yields excerpts
from the profiler's evidence. Locations of the form `path.go:line` are
resolved to real source windows: up to 120 lines starting 40 lines before the
target line, capped at 8 KiB each and a total budget of twelve full windows
(96 KiB), which is why the constants read `maxExcerpts * maxExcerptBytes`
rather than two independent numbers. Five windows was the limiter the
optimizer actually hit: discovery measures 15-29 hot functions per target, so
a five-window budget showed the model about a fifth of the hot path and every
candidate could only attack the one frame it could see.
Locations that are absolute, escape the repository root, repeat a
`path:line` already taken, or do not resolve to readable files are skipped
silently. The cap counts excerpts actually produced rather than locations
examined: capping candidates first meant five unusable leading locations
yielded nothing even when later ones resolved cleanly. The excerpts travel in campaign state as `source_excerpts`, and
the optimizer's instructions direct it to anchor
diff context lines to excerpt text rather than guessing, which is what keeps
strict `git apply` viable on model-generated patches.

## Jev cause analyst

The analyst is always Jev: cause classification ranked in code (ADR 0012).
The orchestrator's analyst node is a function node that calls
`Dependencies.Causes`; `internal/campaign/causes.go` implements it and
`internal/jev` holds the System One client, the questions, their baseline, and the
ranking. The node returns an `AnalystResult`, so `merge_analysis`, excerpts, and
the optimizer consume it directly, and a failure degrades like any failed role:
an empty result, a `role_degraded` record against `analyst`, and discovery's hot
paths as the fallback. Only a cycle in which no function could be classified
fails the node; a single function that fails is listed in `additional_checks`
instead.

Jev (TypeSafe, reached through OpenRouter's System One API `/systemone`, which
the OpenAI-compatible API does not serve; ADR 0030) answers typed questions
about a state with calibrated probabilities and generates no text. For each of up to
twelve discovery hot functions with a source position, one per function, the
node sends the whole declaration with its doc comment and seven yes/no
questions, one per cause: avoidable allocation, unbuffered I/O, string
building, a missing fast path, superlinear work, missing preallocation,
repeated work. Three choices come from a benchmark of 93 real single-function
performance fixes, each asked about before and after the fix:

- The state is the function and its file, never the profile. With the gron
  benchmark profile beside the source, Jev labelled an unbuffered `Fprintln`
  loop and a per-call `bytes.Buffer` as lookup cost, because that profile was
  dominated by unicode-table lookups; without it both were named correctly.
  The profile has already done its job by choosing which functions to ask
  about.
- One yes/no question per cause rather than one "which cause" choice. The
  choice question was the weakest way to name a cause and the only format a
  misleading profile derailed; per-cause Scores on a shared scale lost the
  ability to tell fixed code from unfixed.
- Answers are compared against Jev's usual answer to each question, not raw.
  Its mean yes runs from 0.10 (unbuffered I/O) to 0.53 (allocation). With
  the current questions, raw answers and baseline z name the right cause
  about equally often (44% and 42% top-1 on the 93-fix benchmark; raw puts it
  in the top two more often, 78% against 62%), but z is what the flag rule
  needs: under it the ordering key makes no measurable difference, raw
  ordering over-picks allocation (55% of top picks against 38% of labels),
  and a raw 0.5 floor without z nearly doubles flags on fixed code (0.22
  against 0.12). The study is in `gotorque-work/jev-z-vs-raw.md`; the
  36%/50% figures quoted here before came from an earlier question wording.
  A cause is flagged when it stands +0.5 sd
  above that usual answer *and* Jev's own probability is at least 0.5, two at
  most per function (ADR 0025). The z gate alone flagged the fixing commit's
  cause on 59% of unfixed functions and on 23% of the fixed versions; the
  probability floor exists because z alone did not separate winners from
  losers in live campaigns, where every accepted fix had p >= 0.67 and the
  highest z-scores, all fast_path, never led to one. A cause that fails either
  gate, or a code veto below, is skipped rather than ending the list, so a
  lower cause that clears them still gets the slot. fast_path is kept but
  deferred: its targets form a final tier after every other cause.
- Each question names the state field it judges (`` `source` ``), as
  TypeSafe's guidance asks because Jev reads literally; that measured neutral.
  Three questions judge a relationship rather than one fact (allocates per
  call *and* could avoid it; general path *and* cheap check possible; grows
  *and* size known). Splitting them into one fact per question, as the Noul
  guidance suggests for independent conditions, cut fix detection from 0.49
  to 0.38: each part describes something that survives the fix, so only the
  relationship separates broken code from fixed code. Structured criteria
  with examples gave no net gain.

`internal/jev/baseline.go` holds that baseline, measured over the benchmark's
186 functions with no labels involved. It is valid only for the exact question
text and state template: `TestBaselineMatchesQuestions` compares a digest of
both and fails on any edit, and `TestLiveBaseline` re-measures it (opt-in, one
request per function). It is also valid only for the exact Jev build it was
measured on. OpenRouter's System One API accepts a fully pinned build id
(`jev.Model`, currently `typesafe/jev-1.13-20260917`) where the earlier
endpoint only ever exposed an unversioned alias (ADR 0012, ADR 0029); that gap
is closed by ADR 0030, which this baseline, the fix-kind baseline
(`fixkinds.go`), and the review baseline (`review_baseline.go`) were all
re-measured against.

`Client.post` (ADR 0030) refuses an answer unconditionally, with no drift
override, whenever a response's `model` is not exactly `jev.Model` or its
`provider` is not exactly `TypeSafe`: nothing recorded is valid for any other
build or provider. Because a release can still move Jev's answers behind a
build id TypeSafe controls, `Client.Preflight` still spends its one request on
a canary (`internal/jev/canary.go`) instead of a plain connectivity check: a
fixed synthetic function and all seven cause questions, with answers recorded
once (`TestLiveCanary`) and guarded by a digest the same way the baseline is.
A drifted first answer is re-asked twice and judged by the median of the
three, because Jev occasionally returns a single answer several sd out (ADR
0030's addendum); a median that moved by more than its tolerance (the larger of
`CanaryTolerance`, 0.05, and four of that answer's recorded standard
deviations, `canarySpread`)
fails the preflight, naming `TestLiveCanary`, unless `GOTORQUE_JEV_ALLOW_DRIFT` is set,
which downgrades that check alone to a warning.

Each flagged cause becomes a one-sentence remedy in `candidate_hypotheses`,
every function's first cause before any second cause, each tier ordered by
the cause's z divided by the square root of one plus its function's hotness
rank (ADR 0018), and a
function with nothing flagged is named in `additional_checks` rather than
guessed at. When the campaign's resolved objective is `peak_memory_bytes`
(`--tradeoff lean`, ADR 0020), each tier is additionally split in two before
that z/sqrt(1+rank) sort: `jev.Cause.IsAllocation` causes (`alloc`,
`prealloc`, `string_build`) lead every other cause, the discounted order kept
inside each half (ADR 0024). The objective reaches the node on
`CauseRequest.Campaign.Objective`, set once in `Engine.campaignRequest` from
the manifest already resolved by `Tradeoff.Apply`, so this never re-reads the
trade-off flags.
Code vetoes two causes whose mechanism it can see in the source, before
flagging (`internal/campaign/veto.go`, ADR 0025). unbuffered_io is vetoed
unless some read or write in the function reaches a real file or stream: a
print to the process's own streams, or a call whose destination is not
provably an in-memory buffer. Destinations are resolved from the receiver's
struct fields, the parameters and local declarations as `onlyInMemoryIO` does,
and one it cannot resolve counts as real I/O. Jev reads the source alone, so
it cannot tell `e.w.WriteByte` on a `*bytes.Buffer` field from a write to a
file; on gojq it flagged `(*encoder).writeByte` for unbuffered I/O at +2.9 sd,
and two of a campaign's three candidates went to a function that makes no
system call. prealloc is vetoed unless something grows inside a loop: an
append or map write to a container the function did not make with a size
(`make([]T, 0)` still grows). A function the parser cannot find is never
vetoed. Vetoed causes, and causes skipped for Jev's own probability, are named
under `overruled` in the `cause_analysis` event. The nine fix-kind questions
(ADR 0019; fast path was turned off after it did worse than guessing on
held-out fixes) are batched into the same request as the seven cause
questions rather than sent as a second one (ADR 0028): `combinedQuestions` in
`causes.go` merges `jev.Questions()` and `jev.KindQuestions()`, whose ids never
collide, and code reads the fix-kind answers only for a site whose flagged
causes include allocation or string building, exactly as before. TypeSafe's
docs state that an answer does not depend on the other questions in the same
request, and a 20-function live replay against the real gateway
(`jev-batch-replay.md`) measured a mean |Δp| of 0.0107 and no changed fix-kind
pick between asking the two sets separately and asking them together, so only
the number of requests changed. When a kind leads
its cause's next kind by at least `KindGate` (0.25 sd) at a z of at least 0,
the target carries `fix_kind` and that kind's narrower remedy. Hot paths keep discovery's `path:line` verbatim. Per-function scores are persisted with a
`cause_analysis` event, Jev's token usage is recorded under the analyst role,
and the report header names the analyst. None of it reaches `apply_policy`.

With causes ranked, code rather than a model chooses what each candidate
attacks (ADR 0013). The analysis carries its flags as structured `targets`
(function, location, cause, remedy) in the order above, and `merge_analysis`
picks the first one no earlier candidate tried (`planTarget`) and cuts the
source excerpts down to that
function; the optimizer's instruction forbids patching any other. With a
target, the optimizer's instruction also tells it to answer with
`function_source` (the target function's whole new declaration) and
`imports` instead of a hand-written `patch` (ADR 0022). Each target also
carries `context`: the declarations, from its own package, of the functions,
methods and types its body refers to and its receiver's type, signatures
without bodies and capped at twelve (`targetSignatures`), because the
optimizer otherwise guessed them and lost attempts to build failures (on
miller it treated a `string` return as `[]byte` twice). Names alone were not
enough: a value's type can come from a call (`opts := parseArgs()`), from a
parameter or from a first-party package's constructor, and the type name then
never appears in the body. So the context also carries, for each first-party
value the target reads through a selector, that value's declared type with its
fields and the methods it calls on it, resolved from the packages' own
AST declarations (no module load, so it stays offline and degrades to
nothing). Resolution follows the shapes a value's type is written in: a call's
first result, so `rec, err := types.New()` types `rec`; a parameter, a typed
var or a composite literal spelling `types.Record`; `new`; and a conversion.
On jj the target's whole context was `func parseArgs() args` and the
candidate invented fields on `args`. With function_source, deterministic code
finds the function by name in the base revision and builds the diff itself,
which removes context-line and header mismatches as a way to lose a
candidate. `patch` stays the transport when there is no target, and remains
an accepted fallback even with one. The
optimizer's input is then an `OptimizerBrief` (the optimization mode, the
target, its excerpts and the prior candidates) rather than the whole campaign
state: discovery evidence, the full analysis and the repository inventory are
things it has been told not to act on. The session keeps the full state for the
deterministic nodes, and a cycle with no target left hands the optimizer
everything, as before. Tried targets
are recorded with each verdict and handed back on resume, so no measured
target is attacked twice (an unmeasured one gets one retry, see step 3 of the
evaluation). Once every flagged target has been tried, the campaign finishes ("every target the analysis flagged has been tried") rather
than handing the optimizer free choice: across the 2026-09-28 overnight
campaigns, 35 free-choice candidates produced no new accepted fix (the two
they accepted rediscovered known ones) and failed to build or apply at
nearly twice the rate of code-chosen targets. `--free-choice` keeps the old
behavior, where the optimizer then chooses freely. `--history DIR` (repeatable, ADR 0031) extends "tried"
across campaigns: every target an earlier campaign of the same revision
measured is loaded when the campaign is created, persisted as
`HistoryTargets`, and passed to the graph as `PriorTargets`, so a new campaign
spends its attempts on targets nothing has measured yet. A campaign at another
revision is listed in the report as skipped rather than trusted, because its
locations may point at different code. The measured candidates' IDs (a digest of
revision and normalized patch) are carried too, and a candidate whose patch
this revision already measured, in a history campaign or earlier in this one,
is rejected before it is built (`rejectMeasuredDuplicate`). No coordinator plans
the cycle, because nothing is left for one to decide. When a coordinator model
did, it took up to 2m40s a cycle on a live gron campaign, and left with a
ranked list the optimizer ignored the top target and
micro-optimized `validIdentifier` (inconclusive, -0.85%) before taking the top
target on its second attempt: the bufio writer around the output loop, accepted
at -15.1% wall time.

**Multi-function targets (ADR 0027, proposed, `internal/campaign/callers.go`).** Every
target above is confined to one function. A separate, code-only signal —
never asked of Jev, never in its question set or baseline — can instead pick
a *set*: for a profiled hot function that always returns a fresh allocation
(every `return` is `&T{...}`, `new(T)`, or a same-package call checked one
level deep), it finds every call to it within the same package directory and
classifies each site as discarded, consumed (used only as the `X` of a
selector, a field read or a cheap method call, never stored or returned), or
escaping. `throwaway_result` fires when the callee allocates fresh and at
least half its call sites, two or more, are consumed or discarded — the dasel
case this was built against: `(*Value).UnpackKinds` ends every call with
`NewValue(res)`, and about a dozen of its own package's callers use the
result only to read a `Kind`. A firing signal produces a target in the first
tier, ahead of every Jev-ranked one, carrying the callee plus its ranked
consuming callers (capped at twelve total): `Kind` is
`agents.TargetFunctionSet` and the callers are `Target.Callers`. Callers are
ranked by discovery's profile weight first, then call-site count, then name
(`consumingCallers`, `internal/campaign/callers.go`) — call-site count alone
is a weak key once most callers tie at one site, as dasel's do, so the cap
used to keep whichever caller happened to sort first rather than whichever
one mattered. `Engine` builds `DiscoveryHotFunctionWeights` (function name to
profile hotness, uncapped by the fifteen-function hot list) alongside
`DiscoveryHotFunctions` at every point discovery profiles, threaded through
`orchestrator.DiscoveryEvidence` to the cause analyst; a caller absent from
the profile ranks after every profiled one, and an empty or nil weight map
(a benchmark-only or otherwise empty discovery) falls back to the pre-ranking
call-site-count order exactly. Every branch
that differs by kind asks `Target.IsFunctionSet()`. The optimizer answers with `function_sources` (several whole
declarations, ADR 0022's decode leniency applied to the plural field too),
and `internal/campaign/multi_function_source.go` builds one multi-file diff:
a declaration matching a name in the set replaces that function wherever it
is declared; one matching nothing in the set, and nowhere else in the
package, is a new function appended after the callee in its own file; one
matching a name that exists elsewhere in the package but outside the set is
rejected. The shape check's `checkMultiConfined` applies the same
per-function confinement across every file in the callee's directory rather
than one file. `imports` still comes back as one shared list, but each
touched file gets only the paths its own new code references
(`importsForFile`): a package name is read from the file's unresolved
selector bases, the same reading `dropOrphanedImports` and the shape check's
`checkImports` already use, so a rewritten caller in a file of its own gets
the import it needs instead of only the callee's file getting it. A name the
optimizer never listed but that resolves to an unambiguous standard-library
package (`stdlibImportPath`, the same fixed set `checkImports` treats as safe
to infer) is added the same way; nothing outside that table is ever guessed.
The single-function path (the zero `TargetFunction` kind) is unchanged, byte
for byte.

**Measured unbuffered writes (ADR 0032, `internal/profile/writes.go`,
`internal/campaign/writes.go`).** A second code-only signal reads the target
sample's call stacks rather than source. `profile.UnbufferedWrites`
attributes samples to the innermost own frame exactly as `AttributeToOwn`
does and, per function, counts the samples below `syscall.write` with no
`bufio.` frame on the path, orphaned `write` samples shared out in
proportion to each function's observed writes. A hot-list function whose
share reaches 0.5 (`unbufferedWriteShare`) is persisted in
`DiscoveryUnbufferedWrites` with up to three callers' locations and becomes a
first-tier target with cause `unbuffered_writes`, ahead of throwaway_result
and every Jev target; a Jev `unbuffered_io` target at the same location is
dropped. Callers under the classification limit join as a function set, as
places the buffering may go: the shape check asks for a flushed `bufio`
writer, as for Jev's `unbuffered_io`, and not for a caller edit. The report
labels both code-derived causes "code-derived" instead of a z-score. It sees
through closures, which Jev cannot: fzf's Printer closure, `func(str string)
{ fmt.Println(str) }`, carried the second-largest weight of the sample, and
Jev, shown the 2.4 KB options constructor it sits in, put unbuffered I/O at
0.04.

`OPENROUTER_API_KEY` (and optionally `OPENROUTER_BASE_URL`) configure the
client, the same credential and override the optimizer role already uses.
`--adk` spends one preflight request before repository work, proving the key,
access, and the pinned build (`typesafe/jev-1.13-20260917`, ADR 0030) all
work before the analyst node is reached. Calls are sequential and
retry HTTP 429 and 5xx with 1-16 s backoff: the provider throttled 36% of
attempts at twelve in flight, and even sequential calls met a 429 that
outlasted a 15 s ladder. `--adk-stub` uses a no-network stub (`jev.Stub`), and
a resumed campaign must be given `--adk` or `--adk-stub` again.

Jev only classifies what discovery lists. On gron the output loop behind the
accepted `bufio` patch appears in discovery only as `fmt.(*pp).doPrintln`, a
standard-library frame that is dropped rather than attributed to its caller,
so the analyst is never asked about it; asked directly, it flags unbuffered
I/O at +3.3 sd.

## Jev reviewer

The reviewer is always Jev (ADR 0014): `Dependencies.Review` supplies the
function node named `reviewer`, which calls `internal/campaign/review.go`, which asks Jev one yes/no
question per behaviour hazard about the patch: output order that depends on map
iteration or scheduling, changed errors or exit status, a dropped error from a
call that can fail, an effect skipped on some path, reused-buffer aliasing, new
concurrency, changed number formatting, and a diff wider than its hypothesis.
The state is the hypothesis, the diff, and the patched function's source at the
base revision, found from the diff's first hunk; nothing else.

A hazard is raised when Jev answers yes (probability at least one half) and the
answer is at least two standard deviations above its usual answer to that
question on 93 real, merged performance patches (`internal/jev/review_baseline.go`,
digest-guarded like the cause baseline). On the reviewer benchmark that caught
every injected hazard whose label was right, and raised a concern on 14% of the
real patches, most of them genuine: GitHub bufio fixes that discard the flush
error, and both gron patches gotorque itself accepted, which `defer` the flush.
With the measured baseline a yes on any question is already that unusual, so
today the floor decides and z orders the concerns; a test fails if a new
baseline breaks that.

Until this, the reviewer's answer reached a policy input the policy ignores and
nothing kept it. Its concerns are now recorded with the verdict, printed in the
report under the candidate, and carried into the next cycle's
`prior_candidates`. They remain advice: the policy
never reads them, and now cannot: the verdict is reached when the candidate is
assessed (`evaluate_candidate`), before the reviewer node runs, and
`apply_policy` settles that verdict as given.

## Jev explorer

The explorer is always Jev (ADR 0015). Without it discovery would sample each
representative seed only in its default mode, and a CLI's other modes would be
invisible to it: gron's `--stream` runs `gronStream`, which the seed never
reaches. The variants
are chosen before discovery samples anything (`internal/campaign/explore.go`,
passed to discovery as `Inputs.Explore`, since asking Jev stays in the
campaign), and the graph has no explorer node. `run_discovery` validates no proposals, and `internal/workload` only reads the
target's boolean options (`flags.go`):

1. Code lists the boolean options the target declares
   (`internal/workload.BoolFlags`): standard `flag` and pflag/cobra `Bool`,
   `BoolVar`, `BoolP` and `BoolVarP` calls on any receiver, and go-flags
   `long:` tags on bool fields. Spellings bound to one variable are one option
   (gron's `-s` and `--stream`). They are read from the build package or, when
   it declares none (gojq's live in `./cli`), from the module package that
   declares the most. Options the seed already passes are skipped.
2. Code runs the target's `--help` in the sandbox and keeps what it printed on
   either stream, whatever the exit status.
3. Jev answers, in one request whose state is the command and its help text,
   one yes/no question per option: does it change how the program processes
   its input or formats its output. An option is a processing mode at
   probability one half or more (`jev.ModeFloor`); each option is judged on its
   own, so no baseline is needed. On gron and gojq the modes answered 0.89 to
   0.98, while `--help`, `--version`, `--insecure` and `--exit-status` answered
   0.09 to 0.15, and gojq's `--from-file` 0.49. An earlier wording that asked
   whether a typical user passes the option put nearly everything below one
   half.
4. Code runs each mode once on the seed input, likeliest first, with the option
   placed before the seed's arguments (the standard flag package stops at the
   first positional argument), and keeps those that exit 0 with output
   different from the seed's: an option that fails on this input or changes
   nothing reaches no new code. At most three are kept
   (`maxExploredWorkloads`), since each costs a sampling window.
5. Discovery samples each kept variant after the seed, on the seed's amplified
   input and, if the target exits before the sampler attaches, on the seed
   input repeated one copy per line. gron's `--stream` reads one document per
   line of at most 1 MiB and exits at once on the 16 MiB single-line document,
   while its default mode would finish the line-repeated input in 10 ms, so
   neither shape serves both. A variant that cannot be sampled either way is
   recorded (`workload_sample_skipped`) and left out.
6. The samples are merged by share (`discovery.mergeAttributed`): each sample's
   attributed weights become fractions of that sample before they are summed,
   so a mode only one variant reaches ranks by its share of that variant's time
   instead of disappearing behind the seed's. Each sample's fractions are then
   scaled by its seed's tier weight, so a seed whose readings can accept a
   candidate counts for more than a lower tier's (ADR 0044). A variant carries
   the weight of the seed it runs, and when no sample carries a weight every
   sample counts equally.

On gron the variants were `--stream` (0.97), `--json` (0.95) and `--no-sort`
(0.93). `gronStream` entered the hot list third and the `--json` path
(`jsonify`, `statementsFromJSON`) entered it too, while `strconv.Atoi` and
`strings.Join`, which had filled its tail, dropped out.

Jev decides nothing here. Code finds the options, runs them, and decides which
reach the profile, and Jev only orders and filters which ones are worth a run.
The variants only widen discovery: they are never measured workloads, and no
verdict reads them. The chosen variants are kept in campaign state
(`discovery_workloads`), in the discovery step's metadata
(`explored_workloads`), and in the report header.

## Jev answer cache

The graph loops (`route_campaign` back to `analyst`) until a candidate is accepted or a bound is hit,
and at the same base revision every one of those cycles asks the analyst about
the same hot functions and the explorer about the same command and `--help`
text: recorded campaigns made 64 analyst requests for 4 optimizer calls on
go-jsonnet and 42 for 3 on dasel, almost all of them a rerun of the previous
cycle's question. `internal/campaign/jevcache.go` (ADR 0028) memoizes a Jev
response by `jev.Digest(req)` — the exact model id, state, and question set a
request carries, the same three things `Evaluate` sends over the wire — so a
repeated request is answered without a round trip. `attachJev`
(`engine.go`, called from both `attachADK` on a fresh campaign and `SetADK` on
resume) derives the cause and explore evaluators from the set's one Jev
evaluator and wraps each in a `cachingEvaluator` before either reaches the graph; the reviewer is not
wrapped, because its state carries the candidate's own patch text, which
differs by construction from one candidate to the next, so it was checked and
found not to repeat.

The cache lives in the campaign's bbolt store (`Store.JevCacheGet`/`JevCachePut`,
bucket `jev_cache`), not in engine memory, so `--resume` reuses it: anything
that must survive resume goes in bbolt, because in-graph `CampaignState` is
rebuilt on every entry. A failed or partial response is never cached — a
cached error would deny every later request the retry that might have
succeeded — and a request whose state cannot be marshaled (never expected to
happen with `jev.Request`'s field types) is asked directly rather than
crashing the campaign over what is only ever an optimization. Hit and miss
counts are kept per role in `State.JevCache` (`JevCacheSnapshot`), updated
in-process and persisted the same way `TokenUsage` is: they ride along on the
next `saveEvent`, so a killed process still leaves its counts in bbolt. The
report's "Jev cache" table (`writeJevCache` in `report.go`) reads them back,
mirroring the "Model usage" table's shape.

### The answer record

The per-campaign cache settles one campaign; it does not make two campaigns
agree. Jev's near-threshold answers move faster than the gates do (0.13 on the
recorded campaigns, which was enough to flip 26 cause flags on development
targets), so a second campaign on the same revision can flag a different set of
targets. `AnswerRecord` (`jevanswers.go`, ADR 0042) closes that gap: a bbolt
file at `<user cache>/gotorque/jev-answers.db`, keyed by the same
`jev.Digest(req)`, holding every answer Jev has given on this machine.
`cachingEvaluator` checks it after the campaign cache and before Jev, counts a
hit as `Shared`, and writes every live answer to both. `--jev-answers <path>`
names another file and `--jev-answers off` asks Jev in every campaign; the CLI
(`attachAnswerRecord` in `internal/cli/root.go`) is what opens it, only under
`--adk`, so stub answers never enter a record a live campaign reads. The exact
request the record answers is `(pinned build, state, question set)`: a change
to the function's source, to the question set, or to `jev.Model` is a miss,
which is why `cachingEvaluator` fills `req.Model` before digesting. A record
that cannot be opened or read is not an error — the campaign warns and asks
Jev, the same way it treats a failed cache write. Attaching no record also
clears `State.JevAnswersPath`, so a resume that turns the record off cannot
leave the report naming a record it did not replay.

## Discovery benchmark profiling

Before the model phase, the engine runs one best-effort profiling pass
(`discovery.Run`, in `internal/discovery`), which samples the built binary on a manifest seed
workload first and falls back to Go benchmark CPU profiles, so every target
gets hot-path evidence. Sampling comes first because the measured workloads
are what the campaign is about: a benchmark CPU profile weights every
benchmark in the module equally regardless of how much it resembles the
command, so microbenchmarks dominate the hot list and point the optimizer at
code that cannot move the measured wall time. On gron three identifier
microbenchmarks put `validFirstRune` at 36% cumulative while the measured
workload's own hot frames (`write`, `statements.Less`, `statement.String`)
never appeared, and the first two candidates of every campaign attacked rune
classification before reaching the real cost. The completed event names the
source it used (`measured N hot functions from a target sample`, `… from
target benchmarks`, or `… from no source`).

Sampling (`run.sampleSeeds`) runs every acceptance-eligible seed workload
against the release baseline binary under the platform sampler (macOS
`sample`, Linux `perf`) and merges the samples into one hot list (ADR 0044).
A seed whose tier the manifest does not mark `acceptance_eligible` reaches no
campaign reading, so it is sampled only as the ladder's stress stand-in. The
first seed's report stays the recorded summary, the extra seeds' reports are
kept next to it as `profile-sample/sample-report-seed-<n>.txt`, and the seeds
that fed the merge are persisted in `DiscoverySeedSamples` and printed as the
report's `Discovery seeds:` line. Sampling only the first seed hid whole code
paths: actionlint's second representative seed, `-format '{{json .}}'`,
exposes `(*Error).getLine`, which rescans the source from line one for every
error, and the first campaign's hot list named none of it. Each sample needs a
target that outlives the sampling window, so the workload input is amplified
first: `amplifyStdin` replicates the elements of the largest JSON array,
which keeps the document valid and multiplies the work it describes, and
falls back to repeating raw bytes for input that is not JSON. Repeating bytes
alone only lengthens the run for a target that consumes all of stdin. A
single-shot JSON CLI reads one document and ignores the rest, so gron
finished a 16 MiB concatenation of its 84 KiB seed in 21 ms, exactly as fast
as the unamplified seed, and the sampler could never attach. Inputs the
manifest declares repeatable, a fixture file's `repeat` or stdin's
`stdin_repeat`, are scaled to the same ~16 MiB instead (`amplifyRepeats`):
the declaration says the block may be written any number of times. Only stdin
used to be amplified, so a CLI that reads files ran for milliseconds and could
not be sampled; all ten held-out targets read files, and each fell back to a
benchmark profile. An input with no declared repeat (a script, one document)
is left alone, so its manifest needs a stress seed that runs past the
sampler's half-second liveness check. Sampler frames are
annotated with source positions through the same repository search the
benchmark path uses, because sampler frames name a symbol but no position.

A frame's symbol runs to the ` (in <binary>)` module marker, not to its first
space, on every sampler path (macOS top-of-stack rows, macOS call-graph rows
and Linux `perf script` frames). A generic method instantiated over an
interface shape prints its whole instantiation
(`persist.(*TransientSlice[go.shape.interface { Eval(…) … }]).Set`), and
cutting at the first space merged every method of that instantiation into one
truncated name that resolved to no declaration: in the ivy campaign the two
hottest entries were `(*TransientSlice[go.shape.interface` and
`(*Slice[go.shape.interface`, and no attempt could target them. A
`[go.shape.…]` type argument is then rewritten to `[...]` the way pprof does,
so every instantiation of one generic function reports as one symbol and
resolves to one declaration.

### The discovery module and its sampler seam

Discovery lives in `internal/discovery` (ADR 0037) and takes no `*Engine`.
`discovery.Run(ctx, Inputs, profile.Sampler, *toolchain.Toolchain)` gets plain
data: the baseline binary, the command, the seeds, the manifest's tier policy
(which seeds to sample and how heavily each sample counts, ADR 0044), a
function that returns the explorer's variants, the sandbox policy, the
repository, the build package, the module's package paths and `TargetImports`,
whether the objective is memory, and the campaign directory. It returns an
`Evidence`: the hot list, its weights, the workload samples the hot list was
merged from (`SeedSamples`), the unbuffered writes, the summary,
allocation-summary and PGO profile paths, the profile source, the isolation
notes, and the events to save. `Engine.runDiscoveryStep` applies that to the unchanged persisted State
fields (so a campaign saved before this seam resumes) and saves the events;
nothing is written to state until discovery has finished. The unbuffered-write
evidence takes the hot list as an argument, because it is only kept for sites
in that list. `Run` returns the context's error rather than evidence when the
campaign is stopped inside it, so the step is not marked complete.

The platform sampler is a port, `profile.Sampler`. An adapter only runs
processes and returns a `profile.Transcript`: the report text, the sampler's
exit status and output, whether the target had already exited when the sampler
was about to attach, and the isolation notes. `profile.Classify(Transcript)` is
the pure judgment that follows: it returns a sample or a `*profile.SampleError`
of one kind. Each kind that discovery retries matches a sentinel with
`errors.Is`:

- **exited early** (`ErrTargetExitedEarly`): the target was gone before the
  sampler attached, or `/usr/bin/sample` exited 255 with `cannot examine
  process` and "no longer appears to be running" or "for unknown reasons, even
  though it appears to exist" (it has attached to a target that ended under it;
  a refused permission, which says the same words, stays a failure);
- **no frames** (`ErrNoFrames`): the sampler attached and wrote an empty call
  graph;
- **idle** (`ErrIdle`): there are frames, but none belongs to the program or
  its dependencies (package `main`, or a package under a hosted path such as
  `github.com/...`). Only runtime, kernel wait and standard library frames mean
  the sampler looked while the target still waited for input, which the first
  pup campaign did: 35 samples, all parked, was recorded as a successful
  profile with zero hot functions and the campaign finished with no target;
- **unavailable** (the tool is missing or the host has no adapter) and
  **failed** (anything else the sampler said).

The adapters are `profile.MacOSSampler` and `profile.LinuxPerfSampler`; their
process plumbing is `sampleMacOS*` and `sampleLinuxPerf*`, which the Makefile
excludes from the CRAP gate because only their own OS can run them, and
everything with a decision in it is in covered code. `profile.Replay` is the
scripted adapter, returning transcripts recorded from real sampler runs
(`internal/profile/testdata/transcripts`), which is how the whole ladder below
runs in tests on any OS.

The fallback ladder (`discovery.Ladder`) turns a seed into a sample, each rung
answering a way a sample was seen to fail: the same input once more
(`profile.Sample`, for no frames or idle); the seed on eight times the input
when its inputs are declared repeatable; the next stress-tier seed; for an
explored variant, the seed's input repeated one copy per line. Past the last
rung the engine falls back to the module's benchmarks, and the
`discovery_sample_failed` event carries the reason of each rung.

The sampled hot list ranks the target's own functions by the samples spent on
their behalf, not by self time. The sampler's top-of-stack section says which
frames were executing but not for whom, and a Go CLI that spends its time
printing is executing `fmt` and `write`: gron's per-statement `Fprintln` loop,
whose `bufio` fix was the only patch ever accepted on it, had almost no self
time and never appeared, so no analyst was ever asked about it.
`internal/profile/stacks.go` rebuilds weighted call paths from the report's
call graph (each node's own weight is its inclusive count minus its
children's; `perf script` already lists whole stacks) and credits every sample
to the innermost frame whose package is `main` or one of the module's
(`AttributeToOwn`), so a function carries the library and system calls it
makes. One gap needs an estimate: a Go system call switches to the system stack
through `runtime.asmcgocall`, and macOS `sample` cannot unwind back across it,
so on gron 141 samples spent in `write` sat under `asmcgocall` with no Go frame
above them, while only three were caught with the whole path from the output
loop down to `syscall.write`. Such orphaned samples are shared among the own
functions observed calling the matching Go wrapper (`syscall.write` for
`write`), in proportion to how often each was seen; a call with no observed
caller, such as a thread parked in `__psynch_cvwait`, stays unattributed. On
gron the output loop moved from absent to second of fifteen, behind the sort
comparator, which now also carries the `strconv.Atoi` calls its natural sort
makes. The top-of-stack names still fill any budget attribution leaves, so a
report whose call paths do not parse lists what it listed before.

When sampling succeeds the benchmark profile is still collected if the module
declares benchmarks, because the informational PGO lane is built from it. That
lane never changes a verdict, so it is bounded rather than trusted: each
profile-guided build gets five minutes, and the lane is skipped outright when
the campaign has less than three such budgets left to spend. On gron one
`-pgo` build ran for thirty-six minutes inside a forty-minute campaign, the
deadline fired mid-lane, and a candidate whose measurement had already
completed was never recorded — the campaign ended with no verdict at all.
`run.profileHotFunctions` executes `go test -bench . -cpuprofile` against a
single package at a time, because the go command rejects `-cpuprofile` for
more than one package and `./...` is therefore never a usable profiling
target. `benchmarkPackageOrder` tries the manifest's target package first and
then every benchmark-bearing package in the module, richest first:
`internal/profile.BenchmarkPackages` counts `func Benchmark…` declarations in
`_test.go` files, breaking ties lexicographically so repeated campaigns
profile the same package. A CLI's command package typically declares no
benchmarks while the library packages it drives do (gojq benchmarks its
evaluator, not `./cmd/gojq`), and the widened attempt still gives those
targets benchmark evidence when sampling is unavailable. The widening is
limited to module packages the target's build package imports
(`Inventory.TargetImports`, from `go list`'s `Deps`): the held-out s2c target
builds from klauspost/compress, whose richest benchmark package is flate,
which s2c never imports, and its campaign spent both attempts rewriting
flate's `StatelessDeflate`. When the imports are unknown (a nested module, or
state saved before they were recorded), the order is unfiltered as before.

The profile is summarized through `go tool pprof`. Summarizing scans four
times the hot-function budget (`hotFunctionScanDepth`) to fill it, because a
Go CPU profile's hottest nodes are overwhelmingly runtime scheduler and
allocator frames; scanning only as deep as the budget yields a handful of
module functions and spends the rest on frames no patch can touch.
`hotFunctionNames` (`internal/discovery/hotlist.go`) then deduplicates and drops `runtime.` frames, and
`actionableSymbol` drops the rest of what no source change can address:
unqualified and `_`-prefixed symbols, which is how the OS sampler's kernel and
libc names (`__psynch_cvwait`, `kevent`, `nanosleep`) present and which
describe a process waiting rather than computing. Go symbols always carry a
package qualifier, so a missing dot is a reliable discriminator; `testing.`
harness frames; and the module's own `Benchmark`, `Test`, `Fuzz` and `Example`
entry points, which are measurement scaffolding rather than the program the
target ships. Agents otherwise rank that scaffolding as a top hot path and
reason about it as target code.

Up to 15 surviving names (`hotFunctionBudget`) are annotated with source
positions: `go tool pprof -list` over the same profile where it resolves,
otherwise a repository search for the declaration
(`profile.FindDeclaration`). The pprof query is the name quoted and
anchored, since `-list` takes a regular expression: unquoted,
`pkg.(*T).method` does not parse, and unanchored, a name matches every
symbol containing it. The search strips closure suffixes (`outer.func1`,
`outer.func1.2`) and matches a method only on its own receiver type and a
function only without one. A package inside the root module is searched in
its own directory, among the files this platform builds, and a `main.*`
frame in the manifest's build package, since it belongs to the binary that
was sampled; anything else is searched repository-wide and must match
exactly once. Test files are never
searched. Matching the bare name instead sent starlark's
`(*Function).CallInternal` to another package's `CallInternal`, `Binary` to a
method named `Binary` in `lib/time`, and `Int.get` into `example_test.go`.
`go tool pprof -list` reports absolute paths, and the excerpt collector
refuses those because an absolute location is indistinguishable from one
escaping the repository, so every profiled frame resolved to a location no
source window could be read from. Positions are rewritten
repository-relative, and frames in the standard library or module cache are
dropped outright rather than kept as bare paths, since no patch this campaign
may write can reach them and they would otherwise occupy the excerpt budget.
Unresolvable functions keep their bare names so no entry is lost. Names that
resolve to a location already listed are folded into it: a value method and
the pointer wrapper Go generates for it are two symbols with one declaration,
and gron's list named `statements.go:312` twice. Resolution continues through
further candidates until the budget holds fifteen distinct entries.

The annotated locations are stored in campaign state as
`discovery_hot_functions` along with the raw summary artifact, and surface to
the analyst as measured hot functions. Only when both sources
fail does the engine record a `discovery_profile_skipped` event and leave
discovery evidence empty, rather than failing the campaign.

When the campaign's resolved objective is `peak_memory_bytes` and one of the
two sources above succeeded, `run.profileAllocations` (ADR 0024) runs the
same benchmark packages a second time, this time under `-memprofile`
(`toolchain.TestRequest.Memprofile`, plumbed through `testArgs` exactly like
`Cpuprofile`, including the `-o` fix that keeps the compiled test binary out
of the canonical checkout). The heap profile is summarized by its
`alloc_space` sample index — cumulative bytes ever allocated, not bytes still
live at profile time — through a dedicated `Toolchain.PprofTopAllocSpace` /
`Collector.SummarizePprofAllocSpace` pair, since `go tool pprof -top` defaults
to `inuse_space`. The resulting functions are annotated with source positions
the same way as the CPU profile's, then merged to the front of
`discovery_hot_functions` (`discovery.mergeAllocFirst`): every allocation-heavy
location first, in its own rank order, then whatever CPU-derived locations
are not already present, deduplicated and capped at the same
`hotFunctionBudget`. A module with no benchmarks is skipped silently beyond a
`discovery_alloc_profile_skipped` event — discovery still has its CPU
evidence, exactly as it did before this objective existed. Either way,
`State.DiscoveryProfileSource` records which profile(s) chose the hot list
("a target sample", "target benchmarks", or either plus "a benchmark
alloc_space profile"), and the report's header states it.

## Run modes

- `discovery`: coverage-instrumented execution used to find reachable paths.
- `diagnosis`: pprof or execution-trace collection used to explain cost.
- `measurement`: release-equivalent execution used for authoritative timing.
- `validation`: tests, race detection, fuzzing, differential output, and
  invariants.

Instrumentation results must not be mixed with authoritative performance
measurements. Interleaved A/B candidate measurements always use measurement
mode against non-instrumented release builds.

## Model-boundary hardening

Model responses cross a leniency layer before any workflow node parses them
as typed results. The layer exists because hosted models return judgment
output in several shapes, and brittle rejections waste whole campaign turns.
Deterministic policy still validates everything downstream, so tolerance here
only removes parse failures of otherwise usable recommendations.

- Fence and prose extraction (`internal/agents/fence.go`): a single
  Markdown code fence with an optional language tag is stripped, and the
  first balanced JSON object or array is extracted from surrounding prose.
  Text with no extractable payload passes through unchanged. Only complete
  responses are rewritten; streaming partials pass through untouched.
- Common-malformation repair (`internal/agents/decode.go`): trailing
  commas before object or array closers are removed, string contents left
  untouched. If parsing still fails, unescaped double quotes embedded inside
  JSON string values are escaped heuristically and repair is retried once.
- Tolerant field shapes: fields declared as string arrays also accept a
  single string, an object collapsed to its most identifying scalar field,
  or an array of objects likewise collapsed. Booleans accept common string
  spellings. Hot-path lists accept objects, strings, or grouped objects.
- Patch transport (`internal/agents/types.go`): the optimizer is
  instructed to carry its unified diff as a JSON array of lines, and
  `flexPatch` joins one back into a diff. A diff embedded in a single JSON
  string is the shape models escape worst, and one bad escape corrupts the
  whole patch; an array confines the damage to the line containing it. The
  string form stays accepted, both because proposals persisted by earlier
  runs replay through this decoder when a campaign directory resumes, and
  because a model that ignores the instruction still produces a candidate the
  deterministic gates can judge. Wrapper objects such as `{"content": "…"}`
  collapse through the shared text extraction.
- Reasoning-only turns (`fence.go`): a response carrying no answer part is
  converted into an error rather than yielded. ADK's two consumers of such a
  turn disagree, and the disagreement is fatal: the workflow agent node stamps
  the turn's empty text as the node's output, while the LLM flow classifies it
  as thinking rather than answering and calls the model again inside the same
  node execution. The second call's answer becomes a second output-bearing
  event and the scheduler kills the run with `ErrMultipleOutputs`. An error
  costs one node instead of the campaign. A reasoning model that spends its
  whole output budget thinking produces exactly this turn. An answer that
  merely failed to parse as JSON is still yielded, because downstream decoding
  names the offending text. At most one complete response escapes a call, by
  construction rather than by trusting the inner iterator.
- Repair recording: when a payload parses only after a repair that can
  change its meaning (escaped control characters or quotes, completed
  closers, a dropped stray quote, a string closed where the output was cut
  off), `DecodeResultWithRepair` names the repair. Fence unwrapping and
  trailing-comma removal are not counted. Workflow nodes record a
  `role_repaired` event, and the optimizer's repair lands on its candidate
  record as `proposal_repair` ("Proposal salvaged" in the report). Before
  this, a patch cut off at the output-token cap was closed by the decoder,
  had its hunk counts recomputed by normalization, and read in every record
  like one the model meant. The repaired value is still judged normally, and
  policy never reads the field.
- Retry and usage decoration: the OpenAI-compatible provider wraps the
  optimizer model in a decorator that transparently retries up to three attempts
  of at most six minutes each, with 15 then 30 second backoff, while a call
  fails before producing
  any content (shared-pool rate limits otherwise abort multi-hour campaigns),
  and records token usage into a collector persisted with campaign
  state. Endpoint credentials and API keys are never persisted. HTTP 400,
  401, 402, 403, 404 and 422 end the ladder on the first attempt: they
  describe the request, the credential or the account, so a revoked key or
  an OpenRouter balance too low for the request (402 Payment Required) used
  to spend the whole ladder before degrading anyway. They are
  recognized with `errors.As` against openai-go's `*openai.Error`, which ADK
  yields raw on the streaming path. 408, 409, 429, 5xx, transport errors, stalls and
  incomplete streams still retry. The per-attempt deadline is a
  `context.WithTimeoutCause` that names its budget, and `stream.go` reports
  `context.Cause`, so a timed-out attempt no longer reads as a bare
  `context deadline exceeded` indistinguishable from Ctrl-C or `max_duration`.
- Event-stream filtering (`internal/agents/sse.go`, `transport.go`): every
  model call reads its `text/event-stream` body through a filter below
  openai-go. openai-go dispatches an event on the blank line that ends an SSE
  comment, such as OpenRouter's documented `: OPENROUTER PROCESSING`
  keepalive, then fails the call with `unexpected end of JSON input` while
  parsing that event's empty data. It also treats a connection that closes
  cleanly before `response.completed` as a finished stream, and ADK ignores
  `response.incomplete`, so a cut or length-truncated answer used to arrive as
  a normal response with finish reason Unspecified. The filter drops events
  that carry no data, which also keeps keepalives from counting as activity
  against the idle bound. It raises `ErrStreamIncomplete` when the stream ends
  without a terminal event, or with `response.incomplete` naming its reason.
  That error carries no HTTP status, so it stays retryable. Error statuses
  pass through unfiltered so the SDK still builds the status error the ladder
  classifies.
- Per-attempt call logging (`internal/agents/observer.go`): a `CallObserver`
  receives one `CallInfo` per attempt (role, attempt number, duration, error,
  and whether a retry follows), and `--adk` wires `LogCalls` to the command's
  output as `[model_call]` lines. Role calls are the slowest and least
  observable part of a campaign; without them a run prints nothing between
  starting the workflow and the first role that completes, so a slow call, a
  silent retry, and a hung endpoint are indistinguishable until the agent
  deadline expires. Diagnosing that difference otherwise costs one campaign
  per guess.

## Model routing

The optimizer is the only model role, and it receives its model through an
injected OpenAI-compatible provider (ADR 0035). Its model ID comes from
`GOTORQUE_MODEL_OPTIMIZER` and defaults to `deepseek/deepseek-v4.1-flash`
(`ModelFromEnvironment`). The other roles' variables no longer exist: the analyst,
reviewer and explorer are Jev, and code plans each cycle. All
builds, measurements, behavior checks, and acceptance transitions remain
deterministic and model-independent.

Before expensive repository work starts, the provider validates connectivity:
it requires `OPENROUTER_API_KEY` (unless `GOTORQUE_OPTIMIZER_BASE_URL` is set), checks endpoint reachability via
`OPENROUTER_BASE_URL` (defaulting to `https://openrouter.ai/api/v1`), and
verifies the configured optimizer model ID is advertised by the endpoint. It also
rejects a model whose advertised `top_provider.max_completion_tokens`
is below `MaxOutputTokens` (32768, what the optimizer requests).
Such a model would otherwise fail every call with a client error at request
time. A model that does not advertise the field passes.

### Separate endpoints

`GOTORQUE_OPTIMIZER_BASE_URL` sends the optimizer alone to its own
OpenAI-compatible endpoint, with `GOTORQUE_OPTIMIZER_API_KEY` as its key
(a placeholder when unset, since a local server needs none). The OpenRouter key
is never sent to that endpoint. The same preflight applies: the model must be
listed by the endpoint's `/models`.

Jev runs locally by default (ADR 0049): with no `GOTORQUE_JEV_BASE_URL`, the
build is `tev1-16k` (`jev.Model`) and the client posts to Ollama at
`http://localhost:11434/v1` with a placeholder key; a refused connection says to
start `ollama serve`. `GOTORQUE_JEV_MODEL=typesafe/jev-1.13-20260917`
(`jev.Jev113`) selects TypeSafe's build, which goes to OpenRouter with
`OPENROUTER_API_KEY` and keeps its provider pin. The OpenRouter key is only ever
sent to OpenRouter. Campaign state records the build that answered
(`State.JevModel`; empty means Jev 1.13, the only build before), the report
names it, and `--resume` refuses to continue a campaign under another build,
since rankings from two baselines cannot share one campaign.

`GOTORQUE_JEV_BASE_URL` and `GOTORQUE_JEV_API_KEY` send Jev to any other
endpoint; the
client appends `/systemone` as it does for OpenRouter. `GOTORQUE_JEV_MODEL`
picks the build (`jev.ActiveModel`): requests carry it, the answer cache and
record key on it, and the build check compares against it, accepting a
vendor-prefixed form of the same id and ignoring Ollama's `:latest` tag. A
build without a measured profile borrows `tev1-16k`'s numbers, its canary is
expected to drift (`GOTORQUE_JEV_ALLOW_DRIFT`), and its answers are not
comparable with campaigns on a measured build; run it with `--jev-answers off`.

Each build is scored against its own measured profile (`internal/jev/profiles.go`):
the cause, fix-kind and review baselines and the canary. A build with a profile passes the canary with no drift
override and is ranked against its own typical answers. A build without one
falls back to the default build's numbers, and the CLI says its rankings are
approximate. The default profile is `tev1-16k`, Ollama's tev1 4B with
`num_ctx 16384` (`internal/jev/tev1_16k.go` has the Modelfile, corpus and
caveats). Its baselines are measured on `scripts/jevbench`, 85 single-function
performance fixes rebuilt by reference, the same shape of corpus as ADR 0012's.
There it ranks the labelled cause first on 34% of fixes (Jev 1.14: 31%), scores
it higher before the fix than after on 65% (75%), and 13% of the real patches
raise a hazard (18%); ADR 0049 has the full table. A new profile is measured with the three `TestLive*` tests pointed at the
build and pasted as a `profile` entry; the digests are shared because they cover
question text, not answers.

First run (2026-12-05, gojq, darwin, provisional): Qwen4-35B-A3B Q4_K_M on
llama-server (M4 Pro, 42-43 tok/s) as the optimizer and Jev 1.14 on OpenCode Go.
Six attempts, one accepted (3.6% wall time). All six optimizer answers decoded,
in 6-59 s each, with no stall, timeout or re-ask; Jev 1.14's canary moved at
most 0.11 from the 1.13 baseline.

Reasoning effort is optional: `GOTORQUE_REASONING_OPTIMIZER` takes
`low`, `medium` or `high`, and anything else fails the preflight. ADK's
openaimodel maps only `MaxOutputTokens` onto the Responses API request, never
`ThinkingConfig`, so a transport (`reasoningTransport`) sets
`reasoning.effort` on the request body. Unset, the effort defaults to `low`:
code chooses the target and remedy, and the optimizer only writes one small
diff. At the provider's default a live gojq campaign ran past the
32k completion budget on all four attempts of a cycle and the breaker ended
it; at `low` every call answered in two to three minutes. An explicit
`GOTORQUE_REASONING_OPTIMIZER` still wins. Campaign state does not record the
routed model ID or effort.

Two more transports shape the request. `providerTransport` asks openrouter.ai
for providers sorted by throughput, because one model id is served from 8 to
193 tokens/s and a slow provider makes a 10-20k-token answer overrun the
six-minute attempt budget. An attempt cut off at max_output_tokens having
written nothing but reasoning is retried with reasoning disabled
(`reasoningBudget`, `internal/agents/runaway.go`), because the identical retry
ran away again every time. The reasons and evidence are in each type's comment.

Model calls and that preflight resolve their base URL through the same
`endpoint()` accessor, so they cannot disagree. Passing an empty `BaseURL` to
the OpenAI SDK silently targets `api.openai.com`, which sends the OpenRouter
key to the wrong provider and fails with HTTP 401 only after a preflight that
already passed against OpenRouter.

One model call is bounded by silence, not by total duration. ADK issues these
non-streaming (it streams only in SSE mode), so the provider decorates every
call with `internal/agents/stream.go`: it asks the endpoint to stream anyway,
rebuilds the single response a non-streaming call would have produced, and
fails the call when no chunk arrives for two minutes. The distinction is the
whole point. A whole-request timeout cannot tell a slow model from a dead
connection, and the four-minute one that used to bound these calls cut
generations that were still working: every campaign round logged two to eight
`error reading response body: context deadline exceeded` failures while
legitimate calls ran up to three minutes, and each stalled attempt consumed
its entire slot in the retry ladder. Streaming makes idleness measurable, so a
quiet call is abandoned in two minutes and retried while a producing one keeps
its time. Each attempt of the retry ladder is still capped, at six minutes,
since the optimizer, even at low effort, writes 10-12k completion tokens per
call: completed calls took up to 3m43s, and a four-minute cap cut a whole gojq
cycle's attempts while they were still producing. The client therefore
carries no total timeout at all; a header
timeout still fails a dead endpoint before any byte arrives.

Rebuilding the response is not a pass-through. ADK's streaming path yields the
answer as deltas and then, as its final item, an aggregated response that
repeats the answer with any reasoning text beside it; taking that last item
verbatim produced `{"ok":true}{"ok":true}` on a live OpenRouter call and mixed
deliberation into the payload the decoder parses. The decorator accumulates the
non-thought deltas instead and holds the last item back until another arrives,
so the answer is delivered once; usage metadata still comes from that last item,
which is where the endpoint reports it.

Token accounting survives the change: verified against the live
endpoint, one call yields exactly one response with its usage attached.

The attempt deadline in `fence.go` (four minutes per ladder attempt) remains as
the backstop, sized so attempts×timeout + backoff fits the orchestrator's
twenty-minute per-node agent deadline.

The analyst, reviewer and explorer are not on this path at all: they call
OpenRouter's System One API with `OPENROUTER_API_KEY`, pinned to an exact Jev
build (see Jev cause analyst, ADR 0030).

The optimizer's output shape is not enforced by the endpoint. Its instruction
states strict JSON rules, and `internal/agents/decode.go` repairs the defects
models actually emit (fenced blocks, unterminated strings, missing brackets).
Requesting a structured-output schema would restrict OpenRouter to providers
advertising `structured_outputs`, which for the default model is a single
saturated provider, so none is requested.

## Campaign bounds

`max_duration` names a campaign, not a process. `withCampaignDeadline` spends
what is left of the budget rather than granting it again, because an
interrupted campaign resuming with a full budget could otherwise run for
arbitrarily many multiples of `max_duration` across enough resumes. The
remaining budget is `max_duration` minus the persisted `ElapsedRunTime`, the
wall time summed over every process that has worked on the campaign;
`StartedAt` cannot stand in for it, since a campaign is idle between an
interruption and its resume and charging that idle time would expire any
campaign resumed the next day. An exhausted budget yields an already-expired
context, so a campaign with nothing left stops down the same path as one that
runs out mid-flight.

Two clocks have to agree. Go timers run on the monotonic clock, which stops
while the machine is suspended, so a laptop that sleeps two hours mid-campaign
hands a 90-minute context two extra hours of wall time, while `ElapsedRunTime`,
measured with `time.Now`, keeps counting across the suspend and charges every
one of those minutes against the same budget. `guardWallClockBudget` polls the
wall clock every 250 ms against a fixed deadline and cancels the context when
it passes, so whichever clock runs out first ends the run. The goroutine owns
no engine state beyond the clock and exits with the context.

`stop_after_failures` bounds a run of rejected candidates. By default an
inconclusive verdict — one whose measurement did not resolve either way —
counts toward the same streak, which is why every campaign in this
repository stopped at four attempts of its twelve. A manifest can set
`stop_after_inconclusive` to give unresolved verdicts their own streak
instead; the campaign then stops on whichever of the two consecutive bounds it
reaches first, and the stop reason names the bound rather than the pair. Both
streaks are persisted (`consecutive_failures`, `consecutive_inconclusive`) and
carried into the next process the same way, because the graph rebuilds its
`CampaignState` on every entry.

`DeterministicTimeout` (`internal/orchestrator/config.go`) is a separate,
per-node bound. The ADK scheduler wraps every deterministic node in
`context.WithTimeout`, and that includes `evaluate_candidate`: build, test
gate, A/B measurement and the PGO lane. The `--adk` path used to set it from
the manifest's `minimum_command_timeout`, a per-command floor that is 30s in
every shipped manifest. gron evaluations fit (6–10s), but a heavier target or
a cold build cache would have hit it. A node deadline surfaces as
`DeadlineExceeded`, deterministic nodes have no degraded fallback, and the
campaign ended `interrupted` with a bare `context deadline exceeded` that the
next resume would hit again. The CI stub config used twenty minutes, so CI
never saw it. `orchestratorConfigFromManifest` (`internal/cli/root.go`) now
keeps `DefaultConfig`'s twenty minutes, nested inside `max_duration`.

A spent budget otherwise surfaces as whatever call happened to be in flight,
a git status, a model request, an ADK graph that drained without producing a
result, naming an innocent bystander instead of the bound that stopped the
campaign, so the context cause wins: the run ends as `interrupted` with
`ErrDurationBudgetExhausted` and a stop reason naming the budget and what was
spent of it.

## Resume semantics

Campaign steps are checkpointed in bbolt (`CompletedSteps`), so an
interrupted campaign resumes completed phases instead of redoing them.
In-memory agent clients cannot be serialized, so `optimize --resume DIR`
requires re-supplying the agent mode: pass `--adk` again for the live
optimizer and Jev (the provider is rebuilt from the environment) or `--adk-stub`
for the stubs. Campaign state records `adk_mode`, and resuming a
campaign that was started with agents without passing either flag fails with
an explicit error. A campaign that ran model roles (`adk_mode` set, analyst not
`jev`) is refused with `ran model roles this build no longer has; start a new
campaign`. Because a resumed campaign takes its manifest from
persisted state and `--resume` rejects an explicit `--manifest`, the resume
path reads the manifest path out of state rather than requiring the flag.
Demanding one made `optimize --resume DIR --adk` impossible to satisfy in
either direction. `--resume` cannot be combined with `--repo`, `--manifest`,
or `--campaign-dir`.

The stop bounds are campaign-wide, not per-process. The ADK graph builds a
fresh `CampaignState` every time it is entered, so a tally living only there
restarts at zero on every resume and the bound holds only within one process.
The persisted candidate records are the one source: the engine hands them to
the graph as `RecordedCandidates`, and `initialize` folds them into the
counters (`talliesOf`, `internal/orchestrator/ledger.go`): `CandidatesTried`
is the highest recorded attempt, and both streaks are counted exactly as the
live cycles count them. The same records seed the optimizer's prior
candidates and the tried targets, including whether each was measured, so an
unmeasured target keeps its retry across a resume (ADR 0017, amended). `ended`
checks the budget before the first cycle. `State.ConsecutiveFailures` is still
written at every decision, for the report, but a resume no longer reads it. Before #91 a resumed campaign
started at zero candidates, so it could spend its `max_candidate_patches`
again and number its candidates from 1, colliding with recorded attempts.

Token usage is campaign-wide too. Provider usage collectors are created per
process, and `TokenUsage` used to be overwritten with the current process's
totals when `RunADK` returned. A resumed campaign reported only its last
process's spend, and a killed process's spend never reached bbolt.
`recordTokenUsage` now adds the process's cumulative collector snapshot to a
baseline captured before the process wrote anything. `saveEvent` refreshes it
on every event while an ADK run is active. Each refresh recomputes baseline
plus snapshot rather than adding a delta, so repeated calls never
double-count.

bbolt's exclusive lock is the liveness signal. A second process that tries to
open a campaign another one is running is told so, instead of receiving
bbolt's bare `timeout`. `gotorque report` falls back to the `report.json`
snapshot while the lock is held, so the campaign really is live. When the
report can open the database and the stored status still says `running`, the
owning process died without recording a stop. The report shows it as
`interrupted` with that stop reason and writes nothing back.

`MaxCandidates` is a known exception: `CandidatesTried` is not persisted, so
`max_candidate_patches` still binds per process and a campaign resumed enough
times can exceed it.

## Reports

`gotorque report DIR` renders Markdown or JSON from persisted state. The
report includes the environment and revision, repository inventory, baseline
workload results, and one section per candidate experiment with the verdict
(accepted, rejected, inconclusive), hypothesis, patch path, evidence summary,
policy reasons, a metric comparison table (baseline, candidate, mean delta,
Hodges–Lehmann shift when the samples supply one, statistical support), trimmed
benchstat output when benchstat
contributed, and a per-role token usage table.

The build is recorded and shown, never judged (ADR 0046). `State.Build` is the
gotorque binary that created the campaign, from the release build's ldflags
when it set a commit and from the Go VCS stamp (`vcs.revision`, `vcs.modified`)
otherwise; `State.LaterBuilds` holds one entry per resume and verify run, saved
by `recordBuild` as the run starts its first measurement. Opening a campaign
directory records nothing: `Resume` only arms the entry, so a resume the CLI
refuses, a `verify` with nothing accepted and a resume of a completed campaign
add no build that judged no verdict. The report prints `Build:` beside the
target's `Revision:`, and a `## Builds` table once a later run exists. The
fields are additive and `ReportSchemaVersion` stays at 1, so a campaign written
before the record loads, resumes and scores, and reports `unknown`. Nothing in
`internal/policy`, the evaluator or a bound reads them.

`gotorque scorecard DIR...` classifies every campaign's candidate records
and prints them as a Markdown table with a totals row. It splits the input by
the persisted `null_candidates` field: agent campaigns keep the table above
and the totals row over their own rows, and null campaigns get a second table.
For a null campaign the valid runs are its records minus harness-class
verdicts, which say nothing about the patch. An accept is a false accept; a
guardrail, test or build rejection is a false reject, because the patch
changed no code; an inconclusive verdict is the correct outcome for a null and
counts in neither. Both tables carry a `gotorque build` column naming the
build(s) the campaign ran on. Above the tables, a set of campaigns that ran on
more than one build is called out, and so is a set with any build from a
checkout with uncommitted changes: two dirty builds of one revision read the
same name and can still run different code. Neither warning changes a count:
grouping by build stays the caller's job, as splitting held-out from development
does.
Each rate is printed with its exact one-sided 95%
Clopper-Pearson upper bound (`clopper.go`): the p at which the chance of
seeing at most that many hits is 0.05, which for no hits in n runs is
1 - 0.05^(1/n), about 3/n. The exact bound rather than a normal
approximation, because the reading that matters is usually zero hits, where a
Wald interval collapses to a point at zero. The table is computed from the
persisted records alone, so campaigns already on disk score without a
migration, and held-out versus development splitting stays the caller's job:
it passes the directories it wants grouped.

A running campaign holds the database's exclusive lock, so a report read
while one is in flight used to fail with bbolt's lock timeout. The engine
rewrites `report.json` and `report.md` after every verdict, and `report`
falls back to that snapshot when the database cannot be opened: the snapshot
is the state as of the last candidate, not the live one.

## Dependency policy

Use maintained libraries aggressively for orchestration, protocols, schemas,
profile parsing, CLI structure, and tests. Invoke `go`, `go tool`, `git`,
GNU `patch`, and `benchstat` directly when they are the authoritative
implementation. All dependencies are pinned and wrapped behind narrow package
interfaces. `benchstat` is optional; campaigns complete without it using the
internal t-test.

## Security boundary and isolation probing

Target commands run without network access and with writes confined to a
fresh temporary directory unless a target manifest's `sandbox` block
explicitly grants additional capabilities (ADR 0026). That block is
translated once per campaign into a `runner.SandboxPolicy`
(`internal/campaign/engine.go`'s `sandboxPolicy`) and set on the `Runner` at
construction, not per request: every run the campaign makes — discovery,
candidate A/B, the confirmation series, the PGO lane, explore variants, and
the profiler's sampled runs — shares one policy, so a baseline and a
candidate are never isolated differently. `sandbox.network` drives network
denial (previously this was tied only to whether local isolation was
available at all, ignoring what the manifest asked for);
`sandbox.filesystem.write` drives whether writes stay confined to the
sandbox; `sandbox.environment.allow`/`passthrough` drive which environment
variables a workload process receives, so gotorque's own credentials (model
provider API keys) never reach a target. `sandbox.max_processes` is declared
and validated but never enforced, on any platform: `RLIMIT_NPROC` counts
threads on Linux and is scoped per user account rather than per process
tree, so bounding it to the value every manifest sets (1) crashes the Go
runtime's own thread creation rather than bounding a run's process tree.
`sandbox.max_memory_bytes` is attempted via the soft `RLIMIT_AS`
(`ulimit -S -v`, failing loudly with `|| exit 125` rather than silently
running unbounded) wrapped around the command before any local-isolation
exec wrapper, on Linux only, and only for a measured or discovery run —
never while profiling, where the profiler attaches to or runs the target
directly. When nothing is enforceable the command is returned completely
unwrapped, which the macOS sampler depends on: it attaches to the target's
PID immediately after starting it, and a shell wrapper in between delays
the `exec` past that attach. See `docs/target-manifest.md`'s sandbox section
for what each field enforces per platform and what it degrades to. The
runner only launches a configured build artifact and rejects workload
command paths that differ from it. Candidate changes are isolated in Git
worktrees; accepted patches are copied to the campaign's `accepted/`
directory and are never pushed anywhere by the harness.

Separately, `internal/toolchain.Toolchain.run` — which every `go build`/
`go test`/benchstat invocation goes through, including the test gate and
measurement builds that compile and run a model-written candidate patch —
strips any environment variable shaped like a credential
(`OPENROUTER_API_KEY`, or any name ending in
`_API_KEY`/`_TOKEN`/`_SECRET` or containing `PASSWORD`) from gotorque's own
process environment before passing the rest through. That is a different
leak from the sandbox's `environment.allow`/`passthrough`: it is not
manifest-controlled, and it closes off candidate code compiled and executed
as part of the test gate from reading a model provider credential that was
only ever meant for gotorque's own calls to the model API.

On Linux, isolation uses bubblewrap: read-only bind of `/`, writable sandbox
root, and `--unshare-net` when network is denied. On macOS it uses
`sandbox-exec` with a generated profile restricting writes to the sandbox.
Because some environments block the operations these tools need, the runner
probes capabilities once per process:

- If bubblewrap cannot perform even the basic bind-and-chdir setup (common in
  nested CI containers lacking mount privileges), commands run unwrapped
  rather than failing every campaign.
- If bubblewrap works but cannot create a network namespace (GitHub's nested
  virtualization blocks loopback configuration even with SYS_ADMIN), the
  wrapper degrades to filesystem-only isolation without `--unshare-net`.

Authoritative measurement environments should provide working bubblewrap;
evidence gathered with degraded isolation is not equivalent.

## CI

CI runs unit tests under the race detector, builds the CLI, validates the checked-in target
manifests, and performs a deterministic stub-agent smoke campaign against a
pinned gojq clone, with no model endpoint involved. It runs in a container
granted `SYS_ADMIN` so bubblewrap can create namespaces where the host allows
it. No workflow runs a model-driven campaign; live `--adk` campaigns are run
by hand.
