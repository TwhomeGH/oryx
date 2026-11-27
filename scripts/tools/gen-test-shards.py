#!/usr/bin/env python3
"""Generate (or check) the parallel test shards from the test sources — no hand-kept list.

Why: a hand-maintained list of test names silently rots. A new test that nobody adds to the list
never runs and nothing turns red. Here the shard membership is DERIVED every time from
`test/*.go` plus a small rule file (`test/media-suite.json`):

  * always_include  - a name matching any pattern is a shard test (e.g. "WithStream")
  * exclude         - otherwise, a name matching any pattern is a fast API/unit suite, left to the
                      image jobs
  * neither         - ERROR: the author must decide by naming the test or extending the rules

Shards are balanced with measured durations (weights) so one group does not carry two 80s tests.
Usage:
  gen-test-shards.py            # matrix JSON on one line (for $GITHUB_OUTPUT)
  gen-test-shards.py --pretty   # readable table
  gen-test-shards.py --check    # exit 1 on an unclassified test or a broken workflow wiring
"""
import argparse
import io
import json
import re
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
TESTS_DIR = ROOT / "test"
CONFIG = TESTS_DIR / "media-suite.json"
WORKFLOWS = [ROOT / ".github" / "workflows" / "test.yml",
             ROOT / ".github" / "workflows" / "pullrequest.yml"]
MATRIX_EXPR = "fromJson(needs.envs.outputs.testShards)"


def discover() -> list[str]:
    names = set()
    for path in TESTS_DIR.glob("*.go"):
        text = io.open(path, encoding="utf-8").read()
        names.update(re.findall(r"^func (Test\w+)\(", text, flags=re.M))
    return sorted(names)


def classify(cfg: dict, names: list[str]):
    include, exclude = cfg["always_include"], cfg["exclude"]
    selected, skipped, unknown = [], [], []
    for name in names:
        if any(re.search(p, name) for p in include):
            selected.append(name)
        elif any(re.search(p, name) for p in exclude):
            skipped.append(name)
        else:
            unknown.append(name)
    return selected, skipped, unknown


def shard(cfg: dict, tests: list[str]) -> list[dict]:
    weights = cfg.get("weights", {})
    default = float(cfg.get("defaultWeightSec", 30))
    count = int(cfg["shards"])
    buckets = [[] for _ in range(count)]
    loads = [0.0] * count
    # Heaviest first keeps the greedy pack close to the ideal split.
    for name in sorted(tests, key=lambda n: (-float(weights.get(n, default)), n)):
        i = loads.index(min(loads))
        buckets[i].append(name)
        loads[i] += float(weights.get(name, default))
    return [{"group": i + 1, "tests": "|".join(sorted(b)), "weightSec": round(loads[i], 1)}
            for i, b in enumerate(buckets)]


def main() -> int:
    ap = argparse.ArgumentParser()
    ap.add_argument("--pretty", action="store_true")
    ap.add_argument("--check", action="store_true")
    args = ap.parse_args()

    cfg = json.loads(io.open(CONFIG, encoding="utf-8").read())
    names = discover()
    selected, skipped, unknown = classify(cfg, names)
    groups = shard(cfg, selected)

    problems = []
    if unknown:
        problems.append("unclassified test(s): %s (add a rule to %s)" % (", ".join(unknown), CONFIG.name))
    if not selected:
        problems.append("no shard tests selected")
    for path in WORKFLOWS:
        text = io.open(path, encoding="utf-8").read()
        if MATRIX_EXPR not in text:
            problems.append("%s does not use %s" % (path.name, MATRIX_EXPR))
        if "- group:" in text:
            problems.append("%s contains an inline group list; edit %s instead" % (path.name, CONFIG.name))

    if args.pretty:
        print("%d tests total, %d sharded, %d left to the image jobs" % (len(names), len(selected), len(skipped)))
        for g in groups:
            print("group %d: %4.0fs  %d tests" % (g["group"], g["weightSec"], len(g["tests"].split("|"))))
            for t in g["tests"].split("|"):
                print("   %5.0fs %s" % (float(cfg.get("weights", {}).get(t, cfg.get("defaultWeightSec", 30))), t))
        if problems:
            for p in problems:
                print("FAIL:", p)
        return 1 if problems else 0

    if args.check:
        if problems:
            for p in problems:
                print("FAIL:", p)
            return 1
        print("ok: %d sharded tests, %d excluded API suites, %d shards" % (len(selected), len(skipped), len(groups)))
        return 0

    print(json.dumps({"include": [{"group": g["group"], "tests": g["tests"]} for g in groups]},
                     ensure_ascii=False, separators=(",", ":")))
    return 0 if not problems else 1


if __name__ == "__main__":
    sys.exit(main())
