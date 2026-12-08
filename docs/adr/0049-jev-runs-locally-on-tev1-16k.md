# 0049. Jev runs locally on tev1-16k by default

- Status: accepted
- Date: 2026-12-08

## Context

Jev, the System One decision model behind the analyst, the reviewer and the explorer, has been
TypeSafe's Jev 1.13 on OpenRouter since ADR 0030. That ties every campaign to one paid account
(the optimizer's), and to a build that only one provider serves. Since ADR 0035 the optimizer is
the only generative role, and since PR #138 it can run on a local server: Qwen4-35B-A3B on
llama-server ran whole gojq campaigns on an M4 Pro. Jev was the last role that needed the network.

Ollama 0.35 and later serve the same System One API at `/v1/systemone`. Four local decision
models were compared against Jev 1.14 on 2026-12-06 and 2026-12-08 (`gotorque-runs/jev-compare`
on Asaf's machine). tev1 (4B, Together AI) agreed best once its context was raised from Ollama's
default 2048 to 16384, which it needs to see a whole hot function: top cause 47% on 101 hot
functions, mean Spearman 0.72, 91 cause flags against Jev's 82, hazard flags agreeing 99%, about
4 s a request. clef-flash agreed on the top cause more often but raised a third as many flags. A
fully local gojq campaign (Qwen4 plus tev1-16k on its own baselines, no drift override) accepted
the same bufio fix the Jev runs found (-3.7%).

Every baseline and canary in `internal/jev` was measured on Jev 1.13, and the ranking z-scores
each answer against them, so a different build cannot borrow them (PR #139 gave each build its
own profile).

## Decision

The default Jev build is `tev1-16k` (`jev.Model`), served by the local Ollama at
`http://localhost:11434/v1` with no key, and ranked against its own profile
(`internal/jev/tev1_16k.go`). Jev 1.13 stays as an opt-in:
`GOTORQUE_JEV_MODEL=typesafe/jev-1.13-20260917` sends it to OpenRouter with
`OPENROUTER_API_KEY`, keeps its provider pin, and uses its original profile.
`GOTORQUE_JEV_BASE_URL` still overrides the endpoint for either.

Campaign state records the build that answered (`State.JevModel`). The report names it; a
campaign saved before it was recorded ran Jev 1.13. `--resume` refuses to continue a campaign
under a different build, because rankings against two baselines cannot share one campaign's
targets and reviews. The answer record (ADR 0042) is already keyed by build.

The cause benchmark that measured Jev 1.13 (ADR 0012) was not kept in the repository. It is
rebuilt as `scripts/jevbench`: 85 single-function performance fixes, 80 from golang/go, fetched by
reference, so any build can be scored on the same before and after pairs. tev1-16k's cause,
fix-kind and review baselines are measured on it (170 functions, 85 patches). Scored by
`scripts/jevbench/score.py` on 2026-12-08:

| | tev1-16k | Jev 1.14 | clef-flash | Jev 1.13 (ADR 0012's corpus) |
|---|---|---|---|---|
| Labelled cause higher before the fix than after | 0.65 | 0.75 | 0.68 | 0.88 |
| ... by at least 0.1 | 0.33 | 0.40 | 0.28 | 0.59 |
| Labelled cause ranked first (own z) | 0.34 | 0.31 | 0.35 | 0.51 |
| Real patches raising a hazard | 0.13 | 0.18 | 0.24 | 0.14 |
| Seconds per request (M4 Pro / hosted) | 4.6 | 0.25 | 8 | |

tev1-16k names the cause as often as Jev 1.14 and raises the fewest false hazards on merged
patches; it is weaker at telling the slow version of a function from the fixed one. Jev 1.13's
column comes from a corpus that was not kept, and Jev 1.14 also falls well short of it here, so
the gap to 1.13 is partly the corpus; scoring Jev 1.13 on jevbench (it needs an OpenRouter key)
would settle how much.

## Consequences

- `--adk` no longer needs an OpenRouter key for Jev, and a campaign with a local optimizer needs no
  network at all. It does need Ollama running with the `tev1-16k` build created (README,
  "Separate endpoints"); a refused connection says so.
- tev1 is deterministic, so its canary tolerance sits at the floor, and three hazards
  (`skipped_effect`, `off_target`, `buffer_aliasing`) are flagged only above a raw probability
  (0.87, 0.63, 0.52), since a yes from tev1 is not unusual for them. Even so, 13% of real patches
  raise one, against Jev 1.13's 14%. `TestTev116kFlagRuleExceptions` pins the three.
- About 4.6 s a request against Jev's quarter second: the analyst's batch for a cycle takes
  seconds rather than milliseconds, small beside a candidate's build and measurement.
- `internal/jev`'s tests pin Jev 1.13 in `TestMain`: most of them replay its recorded answers.
  Tests that cover the default select it explicitly, and the campaign tests whose scripted
  answers sit against Jev 1.13's baselines pin it too.
- Old campaigns resume only with `GOTORQUE_JEV_MODEL=typesafe/jev-1.13-20260917`.
- A 4B model is a weaker classifier than Jev on some causes. The decision stays deterministic:
  a wrong top cause costs an attempt, never an acceptance, which still comes from the measurement.
