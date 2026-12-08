#!/usr/bin/env python3
"""Score a build on the cause benchmark, as ADR 0012 scored Jev.

usage: score.py LABELS BASELINE_OUT [REVIEW_OUT]
  LABELS        labels.jsonl from build.py
  BASELINE_OUT  TestLiveBaseline's GOTORQUE_JEV_BASELINE_OUT for the same functions
  REVIEW_OUT    TestLiveReviewBaseline's GOTORQUE_JEV_REVIEW_OUT for patches.jsonl

Reports, per build, what ADR 0012 reported for Jev 1.13 (0.88 / 0.59 / 0.51):
the share of fixes whose labelled cause scores higher before the fix than
after, the share that drops by at least 0.1, and the share whose labelled
cause ranks first before the fix when every answer is z-scored against the
build's own mean and spread over the benchmark. With REVIEW_OUT, also the
share of real merged patches that would raise a hazard.
"""
import json, statistics, sys

CAUSES = ["alloc", "unbuffered_io", "string_build", "fast_path", "superlinear", "prealloc", "redundant"]
Z, FLOOR = 2.0, 0.5  # HazardThreshold and HazardFloor in internal/jev/review.go


def yes(a):
    """The yes probability: TestLiveReviewBaseline writes it as "probability"."""
    return a.get("noul", a.get("probability", 0))


def load(path):
    return [json.loads(line) for line in open(path)]


def main():
    labels = {r["id"]: r["cause"] for r in load(sys.argv[1])}
    answers = {r["id"]: {k: v.get("noul", v.get("probability")) for k, v in r["answers"].items()} for r in load(sys.argv[2])}
    stats = {c: (statistics.mean(a[c] for a in answers.values()), statistics.pstdev(a[c] for a in answers.values())) for c in CAUSES}
    higher = drop = named = n = 0
    per = {c: [0, 0] for c in CAUSES}
    for fid, cause in labels.items():
        b, a = answers.get(fid + "-before"), answers.get(fid + "-after")
        if not b or not a:
            continue
        n += 1
        higher += b[cause] > a[cause]
        drop += b[cause] - a[cause] >= 0.1
        top = max(CAUSES, key=lambda c: (b[c] - stats[c][0]) / stats[c][1])
        named += top == cause
        per[cause][0] += top == cause
        per[cause][1] += 1
    print(f"fixes scored: {n}")
    print(f"labelled cause higher before than after: {higher / n:.2f}  (Jev 1.13: 0.88)")
    print(f"... dropping by at least 0.1:            {drop / n:.2f}  (Jev 1.13: 0.59)")
    print(f"labelled cause ranked first, own z:      {named / n:.2f}  (Jev 1.13: 0.51)")
    for c in CAUSES:
        print(f"  {c:14s} {per[c][0]}/{per[c][1]}")
    print("baseline over the benchmark (mean, sd):")
    for c in CAUSES:
        print(f"  {c:14s} {stats[c][0]:.4f} {stats[c][1]:.4f}")
    if len(sys.argv) > 3:
        review = load(sys.argv[3])
        hz = sorted({k for r in review for k in r["answers"]})
        rs = {h: (statistics.mean(yes(r["answers"][h]) for r in review), statistics.pstdev(yes(r["answers"][h]) for r in review)) for h in hz}
        raised = 0
        for r in review:
            for h in hz:
                p = yes(r["answers"][h])
                if rs[h][1] > 0 and (p - rs[h][0]) / rs[h][1] >= Z and p >= FLOOR:
                    raised += 1
                    break
        print(f"real patches raising a hazard: {raised}/{len(review)} = {raised / len(review):.2f}  (Jev 1.13: 0.14)")


if __name__ == "__main__":
    main()
