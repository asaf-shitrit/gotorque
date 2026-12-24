---
name: verify
description: Check a change to gotorque end to end before calling it done. Picks the checks from the diff, runs the gates, runs a real campaign without a model, and checks the rule that agents advise and code decides. Use after changing Go code, target manifests, the schema or engine docs, before opening or updating a PR, and when asked to verify or test a change.
---

# Verify a change

Unit tests alone don't show that a campaign still runs, measures and judges correctly. Pick the checks from what changed, run them, then read what the campaign did.

## 1. See what changed

```sh
git fetch -q origin
git diff --stat --merge-base origin/main   # commits plus uncommitted edits
git status --short                         # new files the diff leaves out
```

## 2. Run the gates

For any Go change, the same three as CI, one after another:

```sh
make lint
go test -race ./...
make crap-check
```

Run them in the background: `internal/campaign` alone takes two to seven minutes, depending on load. If lint stops with `could not load export data`, the installed Go is newer than the pinned linter can read and nothing was checked. Use the version on the `go` line of `go.mod`: `GOTOOLCHAIN=go1.26.5 make lint`.

While iterating, narrow it: `go test ./internal/policy/ -run TestEvaluate -v`.

## 3. Run a campaign

No run needs a model or an API key. Each clones gojq into a temporary directory and prints where the logs are.

| Changed | Run |
| --- | --- |
| `internal/orchestrator`, `internal/agents`, `internal/jev`, `internal/discovery`, `internal/profile`, `internal/workload`, `internal/manifest`, `internal/cli`, `targets/` | `.claude/skills/verify/scripts/smoke.sh` |
| `internal/campaign`, `internal/policy`, `internal/candidate`, `internal/runner`, `internal/toolchain`, or anything that builds, measures or judges a candidate | `.claude/skills/verify/scripts/smoke.sh null` |
| Resume, saved state or the campaign store | `.claude/skills/verify/scripts/smoke.sh resume` as well |
| Only docs | none; `go test ./internal/manifest/` checks the example in `docs/target-manifest.md` |

**The plain run says little about judging.** It is what CI runs, but the stub's only patch never applies, so nothing is built or measured. `smoke.sh null` takes a candidate that changes no code all the way through, then a candidate that breaks a gojq test, which the test gate must reject. It prints every reading. Its exit code says:

- `0`: the no-op was measured and not accepted, and the broken candidate was rejected by the tests. Good.
- `1`: broken. The `FAILED` line says how: a false accept is the worst bug this project can have.
- `3`: everything but the timing passed, and identical code was rejected as slower or bigger in memory. Rerun once when `uptime` shows a load below about 0.7 per CPU. If the machine stays busy, report the timing as not verified, not as passed. If it repeats on a quiet machine, run the script in a worktree of `origin/main`: if that passes, your change caused it.

**Exit 0 is not proof.** The no-op has no target and no model answers, so the script cannot see code that depends on them, and a small bias can stay under the thresholds. Read the printed readings: identical code should have the same binary size and memory within about 1%, while one workload's wall time can be several percent off from noise alone. Explain readings that all lean one way.

Never run `--adk` for this (it spends OpenRouter credit), and never run a campaign on a target listed in `targets/HELDOUT.md`.

## 4. Check the rules tests can miss

Read the diff against these, and `CLAUDE.md`'s "Things that are easy to break" for the files it touches:

- **Agents advise, code decides.** No model output, review or Jev answer may change a verdict. Verdicts come only from `internal/campaign/candidate_eval.go` and `internal/policy`.
- `internal/policy` stays pure: no filesystem, process or network access.
- A patch can never edit what judges it: tests, `testdata/`, dependency files.
- No threshold, lint limit or exclusion was loosened to get a pass.
- An engine change updates `docs/architecture.md`; one that goes against an ADR needs a new ADR.

## 5. Report

List each command with its result, the campaign's stop reason and verdicts, and anything you did not run and why. Never report a check as passing if it did not run.
