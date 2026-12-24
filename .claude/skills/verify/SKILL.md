---
name: verify
description: Check a change to gotorque end to end before calling it done. Picks the checks from the diff, runs the gates, runs a real campaign without a model, and checks the rule that agents advise and code decides. Use after changing Go code, target manifests, the schema or engine docs, before opening or updating a PR, and when asked to verify or test a change.
---

# Verify a change

Unit tests alone don't show that a campaign still runs, measures and judges correctly. Pick the checks from what changed, run them, then read what the campaign did.

## 1. See what changed

```sh
git fetch -q origin
git diff --stat "$(git merge-base origin/main HEAD)"   # commits plus uncommitted edits
git status --short                                      # new files the diff leaves out
```

## 2. Run the gates

For any Go change, the same three as CI, one after another:

```sh
make lint
go test -race ./...
make crap-check
```

While iterating, narrow it: `go test ./internal/policy/ -run TestEvaluate -v`.

## 3. Run a campaign

Neither run needs a model or an API key. Both clone gojq into a temporary directory and print where the logs are.

| Changed | Run |
| --- | --- |
| `internal/orchestrator`, `internal/agents`, `internal/jev`, `internal/discovery`, `internal/profile`, `internal/workload`, `internal/manifest`, `internal/cli`, `targets/` | `.claude/skills/verify/scripts/smoke.sh` |
| `internal/campaign`, `internal/policy`, `internal/candidate`, `internal/runner`, `internal/toolchain`, or anything that builds, measures or judges a candidate | `.claude/skills/verify/scripts/smoke.sh null` |
| Only docs | neither; `go test ./internal/manifest/` checks the example in `docs/target-manifest.md` |

**The plain run says little about judging.** It is what CI runs, but the stub's only patch never applies, so nothing is built or measured. `smoke.sh null` takes a candidate that changes no code all the way through, so the only right answers are "inconclusive" or, on a noisy machine, a timing rejection. Its exit code says which:

- `0`: measured and not accepted. Good.
- `1`: broken. It was accepted (a false accept, the worst bug this project can have), never reached measurement, or the campaign did not complete.
- `3`: identical code was rejected as slower. Rerun once the machine is idle. If it repeats, run the same script on `origin/main` in a separate worktree: if that passes, your change caused it.

For a resume or state change, also stop a campaign partway and continue it with `--resume <dir> --adk-stub`.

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
