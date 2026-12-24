#!/bin/sh
# Runs gotorque end to end on a scratch clone of gojq, with no model and no API key.
#
#   smoke.sh           the stub campaign CI runs, about a minute. Covers discovery, the ADK
#                      graph, state and the report. The stub's only patch never applies, so
#                      nothing is built, measured or judged.
#   smoke.sh null [N]  also evaluates N (default 1) candidates that change nothing, which does
#                      go through build, test gate, A/B runs, statistics and policy. Minutes
#                      per candidate; keep the machine otherwise idle. Needs jq.
#
# Exits 1 when something is broken: a campaign that doesn't complete, a null candidate that was
# accepted, or one that never reached measurement. Exits 3 when a null candidate was measured and
# then rejected: noise on a busy machine, a bug if it repeats on an idle one.
#
# GOJQ_REPO=<path> clones from a local checkout instead of GitHub.
set -eu

mode=${1:-stub}
count=${2:-1}
case $mode in stub | null) ;; *) echo "usage: smoke.sh [null [N]]" >&2; exit 2 ;; esac
case $count in '' | *[!0-9]* | 0) echo "smoke: N must be a positive number" >&2; exit 2 ;; esac

[ "$mode" = stub ] || command -v jq >/dev/null || { echo "smoke: null mode needs jq" >&2; exit 2; }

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

campaign stub --adk-stub
if [ "$mode" = null ]; then
	campaign null --null-candidates "$count"
	report=$work/null/report.json
	jq -r '.candidate_records[] | "smoke: null candidate \(.attempt): \(.decision), \(.comparisons // [] | length) comparisons: \((.reasons // []) | join("; "))"' "$report"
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
	if [ "$(records '.decision == "rejected"')" -ne 0 ]; then
		echo "smoke: UNCLEAR: identical code was measured as a regression (load: $(uptime | sed 's/.*averages*: //')). Rerun on an idle machine." >&2
		exit 3
	fi
	echo "smoke: null candidates were measured and not accepted, as they should be"
fi
