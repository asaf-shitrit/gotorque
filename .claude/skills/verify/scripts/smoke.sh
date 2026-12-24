#!/bin/sh
# Runs gotorque end to end on a scratch clone of gojq, with no model and no API key.
#
#   smoke.sh           the stub campaign CI runs, about a minute. Covers discovery, the ADK
#                      graph, state and the report. The stub's only patch never applies, so
#                      nothing is built, measured or judged.
#   smoke.sh null [N]  also evaluates N (default 1) candidates that change nothing, which do go
#                      through build, test gate, A/B runs, statistics and policy, then one that
#                      breaks a gojq test, which the test gate must reject. Minutes per
#                      candidate; keep the machine otherwise idle. Needs jq.
#
#   smoke.sh resume    stops a stub campaign after the baseline tests, continues it with --resume,
#                      and checks that it completes without building the baseline again.
#
# Exits 1 when something is broken: a campaign that doesn't complete, a null candidate that was
# accepted, never reached measurement, was rejected for anything but a timing or memory reading,
# or whose binary is not the size of the baseline's, or a broken candidate the test gate let
# through. Exits 3 when only a timing or memory reading rejected the null candidate: noise on a
# busy machine, a bug if it repeats on an idle one.
#
# GOJQ_REPO=<path> clones from a local checkout instead of GitHub.
set -eu

mode=${1:-stub}
count=${2:-1}
case $mode in stub | null | resume) ;; *) echo "usage: smoke.sh [null [N] | resume]" >&2; exit 2 ;; esac
case $count in '' | *[!0-9]* | 0) echo "smoke: N must be a positive number" >&2; exit 2 ;; esac

[ "$mode" != null ] || command -v jq >/dev/null || { echo "smoke: null mode needs jq" >&2; exit 2; }

root=$(cd "$(dirname "$0")/../../../.." && pwd)
work=$(mktemp -d "${TMPDIR:-/tmp}/gotorque-smoke.XXXXXX")
echo "smoke: logs and campaigns in $work"

(cd "$root" && go build -o "$work/gotorque" ./cmd/gotorque)
for m in "$root"/targets/*/manifest.json; do
	"$work/gotorque" manifest validate "$m" >"$work/manifest.log" 2>&1 || {
		echo "smoke: FAILED manifest $m" >&2
		cat "$work/manifest.log" >&2
		exit 1
	}
done
echo "smoke: every target manifest validates"

git clone -q --depth 1 "${GOJQ_REPO:-https://github.com/itchyny/gojq}" "$work/gojq" 2>/dev/null ||
	{ echo "smoke: could not clone gojq" >&2; exit 1; }

# campaign NAME FLAGS...: runs one campaign and requires it to complete.
campaign() {
	name=$1
	shift
	if ! "$work/gotorque" optimize --repo "$work/gojq" --manifest "$root/targets/gojq/manifest.json" \
		--campaign-dir "$work/$name" "$@" >"$work/$name.log" 2>&1 ||
		! grep -q "^campaign .* complete" "$work/$name.log"; then
		echo "smoke: FAILED $name campaign; last lines of $work/$name.log:" >&2
		tail -20 "$work/$name.log" >&2
		exit 1
	fi
	echo "smoke: $name campaign complete, report in $work/$name/report.md"
}

if [ "$mode" = resume ]; then
	log=$work/interrupted.log
	"$work/gotorque" optimize --repo "$work/gojq" --manifest "$root/targets/gojq/manifest.json" \
		--campaign-dir "$work/resume" --adk-stub >"$log" 2>&1 &
	pid=$!
	while kill -0 "$pid" 2>/dev/null && ! grep -q "^\[baseline_tests_completed\]" "$log"; do sleep 0.2; done
	kill "$pid" 2>/dev/null || true
	if wait "$pid" || ! grep -q "^\[campaign_stopped\]" "$log"; then
		echo "smoke: FAILED: the campaign did not stop partway; last lines of $log:" >&2
		tail -20 "$log" >&2
		exit 1
	fi
	if ! "$work/gotorque" optimize --resume "$work/resume" --adk-stub >"$work/resumed.log" 2>&1 ||
		! grep -q "^campaign .* complete" "$work/resumed.log" ||
		grep -q "^\[baseline_built\]" "$work/resumed.log"; then
		echo "smoke: FAILED: the stopped campaign did not continue to completion; last lines of $work/resumed.log:" >&2
		tail -20 "$work/resumed.log" >&2
		exit 1
	fi
	echo "smoke: stopped campaign resumed and completed, report in $work/resume/report.md"
	exit 0
fi

campaign stub --adk-stub
if [ "$mode" = null ]; then
	campaign null --null-candidates "$count"
	report=$work/null/report.json
	jq -r '.candidate_records[] | "smoke: null candidate \(.attempt): \(.decision), \(.comparisons // [] | length) comparisons: \((.reasons // []) | join("; "))"' "$report"
	jq -r '.candidate_records[] | .comparisons[]?, .stress_comparisons[]? | "smoke:   \(.workload // "pooled") \(.metric): \((.delta_percent // 0) * 100 | round / 100)%\(if .significant then " significant" else "" end)"' "$report"
	records() { jq "[.candidate_records[] | select($1)] | length" "$report"; }
	if [ "$(records true)" -ne "$count" ]; then
		echo "smoke: FAILED: expected $count null candidate records" >&2
		exit 1
	fi
	if [ "$(records '.decision == "accepted"')" -ne 0 ]; then
		echo "smoke: FAILED: a candidate that changes nothing was accepted" >&2
		exit 1
	fi
	if [ "$(records '(.comparisons // []) | length == 0')" -ne 0 ]; then
		echo "smoke: FAILED: a candidate that changes nothing never reached measurement" >&2
		exit 1
	fi
	# Identical code builds to the same size give or take a few bytes of line tables, however busy
	# the machine is. A difference means the two sides are not built the same way, which skews
	# every other reading.
	if [ "$(records '[.comparisons[] | select(.metric == "binary_size_bytes") | .delta_percent // 0 | fabs] | length == 0 or max > 0.1')" -ne 0 ]; then
		echo "smoke: FAILED: baseline and null candidate binaries differ in size, so they are not built the same way" >&2
		exit 1
	fi
	if [ "$(records '.decision == "rejected" and ((.reasons // []) | any(contains("regressed by")) | not)')" -ne 0 ]; then
		echo "smoke: FAILED: a candidate that changes nothing was rejected for something other than a reading" >&2
		exit 1
	fi

	# A no-op passes whether or not the test gate runs, so the gate also has to reject a patch that
	# breaks gojq's tests. "gotorque verify" reads an attempt's patch from disk, which is the way in.
	sed 's/return len(\[\]rune(v))$/return len([]rune(v)) + 1/' "$work/gojq/func.go" >"$work/func.go"
	cp "$work/func.go" "$work/gojq/func.go"
	git -C "$work/gojq" diff >"$work/broken.diff"
	git -C "$work/gojq" checkout -q -- func.go
	[ -s "$work/broken.diff" ] || { echo "smoke: FAILED: gojq's funcLength changed; update the broken patch in smoke.sh" >&2; exit 1; }
	cp "$work/broken.diff" "$(jq -r '.candidate_records[0].patch_path' "$report")"
	"$work/gotorque" verify "$work/null" --attempt 1 --pairs 4 --json >"$work/broken.json" 2>"$work/broken.log" ||
		{ echo "smoke: FAILED to evaluate the broken candidate:" >&2; tail -20 "$work/broken.log" >&2; exit 1; }
	jq -r '.[] | "smoke: broken candidate: \(.decision): \((.reasons // []) | join("; "))"' "$work/broken.json"
	if ! jq -e '.[0].decision == "rejected" and any(.[0].reasons[]?; startswith("upstream test suite failed: new failing tests"))' "$work/broken.json" >/dev/null; then
		echo "smoke: FAILED: the test gate did not reject a candidate that breaks gojq's tests" >&2
		exit 1
	fi

	if [ "$(records '.decision == "rejected"')" -ne 0 ]; then
		echo "smoke: UNCLEAR: build, test gate and binary size are fine, but identical code was measured as a regression (load: $(uptime | sed 's/.*averages*: //')). Rerun on an idle machine." >&2
		exit 3
	fi
	echo "smoke: null candidates were measured and not accepted, and the test gate rejected a broken one, as they should be"
fi
