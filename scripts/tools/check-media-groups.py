#!/usr/bin/env python3
"""Guard the media test groups against silent coverage loss.

The groups live in `test/media-groups.json`, which BOTH workflows consume through a matrix
expression, so there is one definition instead of two copies that can drift. A new media test that
is not assigned to any group would simply never run and nothing would turn red, so this check fails
when:
  * a WithStream test exists in the source but is missing from every group,
  * the same test appears in more than one group,
  * a group names a test that no longer exists (typo or renamed test).
"""
import io
import json
import re
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
GROUPS = ROOT / "test" / "media-groups.json"
TESTS_DIR = ROOT / "test"
WORKFLOWS = [ROOT / ".github" / "workflows" / "test.yml",
             ROOT / ".github" / "workflows" / "pullrequest.yml"]
MATRIX_EXPR = "fromJson(needs.envs.outputs.mediaMatrix)"


def source_tests() -> set[str]:
    names = set()
    for path in TESTS_DIR.glob("*.go"):
        text = io.open(path, encoding="utf-8").read()
        names.update(re.findall(r"^func (Test\w*WithStream\w*)\(", text, flags=re.M))
    return names


def main() -> int:
    data = json.loads(io.open(GROUPS, encoding="utf-8").read())
    groups = {int(g["group"]): g["tests"].split("|") for g in data.get("include", [])}
    if not groups:
        print("FAIL: no groups in %s" % GROUPS)
        return 1

    listed = [name for names in groups.values() for name in names]
    duplicates = sorted({n for n in listed if listed.count(n) > 1})
    covered = set(listed)
    source = source_tests()

    for group, names in sorted(groups.items()):
        print("group %d: %d tests" % (group, len(names)))

    problems = []

    # The workflows must consume the shared file, not carry their own copy (two copies drift).
    for path in WORKFLOWS:
        text = io.open(path, encoding="utf-8").read()
        if MATRIX_EXPR not in text:
            problems.append("%s does not use %s" % (path.name, MATRIX_EXPR))
        if "- group:" in text:
            problems.append("%s still contains an inline group list; edit test/media-groups.json" % path.name)
    if missing := sorted(source - covered):
        problems.append("not in any group: %s" % ", ".join(missing))
    if unknown := sorted(covered - source):
        problems.append("listed but no such test: %s" % ", ".join(unknown))
    if duplicates:
        problems.append("in more than one group: %s" % ", ".join(duplicates))

    if problems:
        for p in problems:
            print("FAIL:", p)
        print("Fix %s (or the test names in test/*.go)." % GROUPS)
        return 1

    print("ok: %d WithStream tests, all assigned exactly once" % len(source))
    return 0


if __name__ == "__main__":
    sys.exit(main())
