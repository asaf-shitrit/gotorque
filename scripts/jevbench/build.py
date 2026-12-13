#!/usr/bin/env python3
"""Rebuild the Jev cause benchmark from fixes.jsonl.

Each fix is a single-function performance commit (golang/go history, plus
unbuffered-IO fixes from GitHub). Only references are checked in; this fetches
each commit, extracts the changed function before and after with fnchange.go,
and writes the TestLive* case files:

  functions.jsonl  {"id","path","source"}: each function before and after its fix
  patches.jsonl    {"id","hypothesis","function","source","patch"}: each fix as a patch
  labels.jsonl     {"id","cause"}: the cause, taken from the fixing commit's subject

usage: build.py OUTDIR  (needs git and go; run from the repository root)
"""
import difflib, json, os, subprocess, sys, tempfile, time

HERE = os.path.dirname(os.path.abspath(__file__))
HYPOTHESIS = {
    "alloc": "avoidable per-call heap allocation",
    "unbuffered_io": "many small unbuffered reads or writes",
    "string_build": "inefficient string building or formatting",
    "fast_path": "common case pays for the general path",
    "superlinear": "superlinear work over its input",
    "prealloc": "incremental growth with a known final size",
    "redundant": "redundant or repeated work",
}


def git(repo_dir, *args):
    return subprocess.run(["git", "-C", repo_dir, *args], capture_output=True, text=True, check=True).stdout


def fetch(cache, repo, commit):
    """Make commit and its parent available, fetching blobs lazily."""
    d = os.path.join(cache, repo.replace("/", "__"))
    if not os.path.isdir(d):
        if repo == "golang/go":
            # Most fixes come from here: one treeless clone beats 80 fetches.
            subprocess.run(["git", "clone", "-q", "--filter=blob:none", "--no-checkout", "https://github.com/golang/go", d], check=True)
            return d
        os.makedirs(d)
        git(d, "init", "-q")
        git(d, "remote", "add", "origin", "https://github.com/" + repo)
    if subprocess.run(["git", "-C", d, "cat-file", "-e", commit + "^"], capture_output=True).returncode == 0:
        return d
    for attempt in range(3):
        if subprocess.run(["git", "-C", d, "fetch", "-q", "--depth", "2", "--filter=blob:none", "origin", commit], capture_output=True).returncode == 0:
            return d
        time.sleep(5 * (attempt + 1))
    raise RuntimeError("cannot fetch " + repo + "@" + commit)


def main():
    out = sys.argv[1]
    os.makedirs(out, exist_ok=True)
    tool = os.path.join(out, "fnchange")
    subprocess.run(["go", "build", "-o", tool, os.path.join(HERE, "fnchange.go")], check=True)
    cache = os.path.join(out, "repos")
    fixes = [json.loads(line) for line in open(os.path.join(HERE, "fixes.jsonl"))]
    skipped = 0
    with open(os.path.join(out, "functions.jsonl"), "w") as fn, open(os.path.join(out, "patches.jsonl"), "w") as pt, open(os.path.join(out, "labels.jsonl"), "w") as lb:
        for fx in fixes:
            d = fetch(cache, fx["repo"], fx["commit"])
            with tempfile.TemporaryDirectory() as tmp:
                before, after = os.path.join(tmp, "b.go"), os.path.join(tmp, "a.go")
                open(before, "w").write(git(d, "show", fx["commit"] + "^:" + fx["path"]))
                open(after, "w").write(git(d, "show", fx["commit"] + ":" + fx["path"]))
                res = subprocess.run([tool, before, after], capture_output=True, text=True)
            if res.returncode != 0:
                print("skip", fx["id"], file=sys.stderr)
                skipped += 1
                continue
            got = json.loads(res.stdout)
            if got["function"] != fx["function"]:
                print("skip", fx["id"], "changed", got["function"], file=sys.stderr)
                skipped += 1
                continue
            for ver in ("before", "after"):
                fn.write(json.dumps({"id": fx["id"] + "-" + ver, "path": fx["path"], "source": got[ver]}) + "\n")
            patch = "".join(difflib.unified_diff(got["before"].splitlines(True), got["after"].splitlines(True), "a/" + fx["path"], "b/" + fx["path"]))
            pt.write(json.dumps({"id": fx["id"], "hypothesis": HYPOTHESIS[fx["cause"]], "function": fx["function"], "source": got["before"], "patch": patch}) + "\n")
            lb.write(json.dumps({"id": fx["id"], "cause": fx["cause"]}) + "\n")
    if skipped:
        sys.exit(f"skipped {skipped} of {len(fixes)} fixes")


if __name__ == "__main__":
    main()
