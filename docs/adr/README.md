# Decisions

One file per structural decision, in the order they were taken. Each records the evidence that
forced it and the alternatives considered, so a later architecture survey does not re-suggest
something already declined. `docs/architecture.md` describes the current state;
`campaign.ReportSchemaVersion` records the shape of written reports.

| ADR | Decision | Status |
| --- | --- | --- |
| [0001](0001-workload-identity-is-structured.md) | Workload identity is structured, not spelled into a name | accepted |
| [0002](0002-verdicts-may-rest-on-any-eligible-reading.md) | A verdict may rest on any acceptance-eligible reading | accepted |
| [0003](0003-manifest-performance-block-is-the-contract.md) | The target manifest's performance block is the acceptance contract | accepted |
| [0004](0004-measurement-power-and-benchstat-lane.md) | Measurement uses 25 interleaved pairs and a benchstat lane verified against the real binary | accepted, amended by 0048 |
| [0005](0005-behavior-gate-subtracts-preexisting-failures.md) | The behavior gate subtracts pre-existing failures and refuses unattributable baselines | accepted |
| [0006](0006-model-calls-stream-bounded-by-silence.md) | Model calls stream, and silence — not total duration — is the bound | accepted |
| [0007](0007-pgo-lane-is-budget-bounded.md) | The informational PGO lane cannot spend a verdict's budget | accepted |
| [0008](0008-budget-spent-campaigns-report-themselves.md) | A campaign that spends its budget reports it, and an absorbed role failure is recorded | accepted |
| [0009](0009-deferred-evaluation-module-seam.md) | Deferred: give candidate evaluation its own module seam | superseded by 0036 |
| [0010](0010-verify-model-availability-before-routing.md) | Verify a model is available before a campaign spends on it | accepted |
| [0011](0011-no-upstream-proposals.md) | No upstream proposals from this effort | deferred |
| [0012](0012-jev-cause-analyst.md) | Jev cause classification may replace the analyst model | accepted, amended by 0035 |
| [0013](0013-code-chooses-the-target.md) | With causes ranked, code chooses each candidate's target | accepted (opt-in) |
| [0014](0014-jev-reviewer.md) | Jev behaviour-hazard checks may replace the reviewer model, and reviews are kept | accepted, amended by 0035 |
| [0015](0015-jev-explorer.md) | Code-generated option variants, judged by Jev, may replace the explorer model | accepted, amended by 0035 |
| [0016](0016-regressions-reject-on-significance.md) | A regression rejects only when it is significant, after a second series if needed | accepted |
| [0017](0017-patch-shape-check.md) | A patch is held to its shape before it is built, and an unmeasured target is retried once | accepted, amended 2026-10-07 |
| [0018](0018-targets-weigh-evidence-against-hotness.md) | Targets are ordered by evidence discounted by hotness | accepted |
| [0019](0019-fix-kinds-and-in-memory-writers.md) | Jev picks the fix within a cause, and code overrules unbuffered-I/O flags on in-memory writers | accepted (opt-in) |
| [0020](0020-tradeoffs-per-campaign.md) | A campaign may pick its own trade-offs | accepted |
| [0021](0021-improvements-are-measured-again.md) | A promising improvement is measured again, mirroring a regression | accepted |
| [0022](0022-optimizer-returns-function-source.md) | With a code-chosen target, the optimizer returns the function's new source, and code builds the diff | accepted |
| [0023](0023-nested-module-build-directory.md) | A target's build may run from a nested module directory | accepted |
| [0024](0024-memory-objective-targets.md) | A memory objective chooses memory-relevant targets | accepted |
| [0025](0025-flag-on-yes-veto-and-defer-fast-path.md) | A cause is flagged only when Jev says yes; code vetoes what it can rule out; fast path goes last | accepted |
| [0026](0026-manifest-sandbox-is-enforced.md) | The manifest's `sandbox` block is enforced, not just documented | accepted |
| [0027](0027-throwaway-result-multi-function-targets.md) | A throwaway-result signal picks a multi-function target, and the optimizer returns several function sources | accepted |
| [0028](0028-jev-answer-cache-and-batched-fix-kinds.md) | Jev answers are cached per campaign, and fix-kind questions are batched into the cause request | accepted |
| [0029](0029-jev-provider-pin-and-drift-guards.md) | Jev requests are pinned to TypeSafe's own provider, and Preflight guards against drift | superseded by 0030 |
| [0030](0030-jev-openrouter-systemone.md) | Jev is reached through OpenRouter's System One API, pinned to an exact build | accepted, amended by 0049 |
| [0031](0031-campaign-history-counts-measured-targets-as-tried.md) | Earlier campaigns' measured targets count as tried (`--history`) | accepted |
| [0032](0032-measured-unbuffered-writes.md) | Measured unbuffered writes raise a code-derived target | accepted |
| [0033](0033-guardrails-reject-on-significance.md) | Guardrails reject on significance, like workload regressions | accepted |
| [0034](0034-borderline-accepts-are-measured-again.md) | Borderline accepts are measured again before the verdict | accepted |
| [0035](0035-the-optimizer-is-the-only-model-role.md) | The optimizer is the only model role | accepted |
| [0036](0036-candidate-evaluation-is-its-own-module.md) | Candidate evaluation is its own module, with no Engine and three ports | accepted |
| [0037](0037-discovery-is-its-own-module.md) | Discovery is its own module behind a sampler seam | accepted |
| [0038](0038-the-engine-bridge-is-one-port.md) | The engine bridge is one port, `Bench` | accepted |
| [0039](0039-an-improvement-needs-significance.md) | An improvement is supported only when it is significant | accepted, amended by 0048 |
| [0040](0040-a-peak-memory-breach-is-replicated.md) | A peak-memory breach is replicated in a fresh series before it rejects | accepted |
| [0041](0041-a-selected-workload-reading-is-measured-again.md) | An accept that picks the best workload reading is measured again | accepted |
| [0042](0042-jev-answers-are-recorded-across-campaigns.md) | Jev answers are recorded across campaigns, keyed by the exact question asked | accepted |
| [0043](0043-acceptance-thresholds-on-a-robust-shift.md) | Acceptance thresholds on a Hodges–Lehmann shift, regressions keep the mean | accepted |
| [0044](0044-discovery-samples-every-acceptance-eligible-seed.md) | Discovery samples every acceptance-eligible seed, weighted by its tier | accepted |
| [0045](0045-a-refused-answer-is-asked-again-once.md) | An answer refused before it could be judged is asked again once, in the same attempt | accepted |
| [0046](0046-a-campaign-records-the-build-that-judged-it.md) | A campaign records the gotorque build that judged it, in the report and the scorecard | accepted |
| [0047](0047-ineligible-seeds-can-only-veto.md) | Seeds whose tier cannot accept are measured, and can only veto | accepted |
| [0048](0048-interleaved-pairs-are-judged-by-a-paired-test.md) | Interleaved pairs are judged by a signed-rank test on their differences | accepted |
| [0049](0049-jev-runs-locally-on-tev1-16k.md) | Jev runs locally on tev1-16k by default; Jev 1.13 on OpenRouter is an opt-in | accepted |

Statuses: `accepted` (in force), `deferred` (deliberately not done — revisit with new evidence),
`superseded by <n>` (the mechanism it decided no longer exists; its evidence and reasoning stay
accurate as history).
`amended by <n>` marks an ADR whose decision still holds but whose opt-in or alternative it describes was
removed or made the only path by a later one.
