# Jev cause benchmark

`fixes.jsonl` lists 85 single-function performance fixes by reference only:
80 from golang/go history (commits whose message carries a benchmark table,
one non-test file and exactly one function changed, with the cause taken from
the subject) and 5 unbuffered-IO fixes from public GitHub repositories. It is
a rebuild of the 93-fix benchmark ADR 0012 describes, which was never checked
in; the mix differs (2 superlinear fixes rather than 5).

    python3 scripts/jevbench/build.py /tmp/jevbench      # fetch and extract
    GOTORQUE_JEV_MODEL=tev1-16k \
    GOTORQUE_JEV_BASE_URL=http://localhost:11434/v1 \
    GOTORQUE_JEV_BASELINE_CASES=/tmp/jevbench/functions.jsonl \
    GOTORQUE_JEV_BASELINE_OUT=/tmp/jevbench/base.jsonl \
      go test ./internal/jev -run TestLiveBaseline -v -timeout 60m
    GOTORQUE_JEV_MODEL=tev1-16k \
    GOTORQUE_JEV_BASE_URL=http://localhost:11434/v1 \
    GOTORQUE_JEV_REVIEW_CASES=/tmp/jevbench/patches.jsonl \
    GOTORQUE_JEV_REVIEW_OUT=/tmp/jevbench/review.jsonl \
      go test ./internal/jev -run TestLiveReviewBaseline -v -timeout 60m
    python3 scripts/jevbench/score.py /tmp/jevbench/labels.jsonl /tmp/jevbench/base.jsonl /tmp/jevbench/review.jsonl

`internal/jev`'s `TestMain` pins Jev 1.13 when `GOTORQUE_JEV_MODEL` is unset, so
always set `GOTORQUE_JEV_MODEL` (and endpoint variables) to the build to measure.
