# Jev cause benchmark

`fixes.jsonl` lists 85 single-function performance fixes by reference only:
80 from golang/go history (commits whose message carries a benchmark table,
one non-test file and exactly one function changed, with the cause taken from
the subject) and 5 unbuffered-IO fixes from public GitHub repositories. It is
a rebuild of the 93-fix benchmark ADR 0012 describes, which was never checked
in; the mix differs (2 superlinear fixes rather than 5).

    python3 scripts/jevbench/build.py /tmp/jevbench      # fetch and extract
    GOTORQUE_JEV_BASELINE_CASES=/tmp/jevbench/functions.jsonl \
    GOTORQUE_JEV_BASELINE_OUT=/tmp/jevbench/base.jsonl \
      go test ./internal/jev -run TestLiveBaseline -v -timeout 60m
    GOTORQUE_JEV_REVIEW_CASES=/tmp/jevbench/patches.jsonl \
    GOTORQUE_JEV_REVIEW_OUT=/tmp/jevbench/review.jsonl \
      go test ./internal/jev -run TestLiveReviewBaseline -v -timeout 60m
    python3 scripts/jevbench/score.py /tmp/jevbench/labels.jsonl /tmp/jevbench/base.jsonl /tmp/jevbench/review.jsonl

Point the GOTORQUE_JEV_* endpoint variables at the build to measure.
