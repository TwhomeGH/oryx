#!/usr/bin/env python3
"""Guard the media test groups against silent coverage loss.

CI splits the `WithStream` suite into parallel groups. A new media test that is added to
`test/*.go` but not to any group would simply never run, and nothing would turn red — the worst
kind of gap. This check fails when:
  * a WithStream test exists in the source but is missing from every group,
  * the same test appears in more than one group (duplicate work / double failure),
  * a group names a test that no longer exists (typo or renamed test).

Run with --check in CI; prints the groups it found so a failure is self-explanatory.
"""
import io
import re
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
WORKFLOW = ROOT / ".github" / "workflows" / "pullrequest.yml"
WORKFLOW_DEV = ROOT / ".github" / "workflows" / "test.yml"
TESTS_DIR = ROOT / "test"


def source_tests() -> set[str]:
    names = set()
    for path in TESTS_DIR.glob("*.go"):
        text = io.open(path, encoding="utf-8").read()
        names.update(re.findall(r"^func (Test\w*WithStream\w*)\(", text, flags=re.M))
    return names


def workflow_groups(path: Path = None) -> dict[int, list[str]]:
    text = io.open(path or WORKFLOW, encoding="utf-8").read()
    marker = text.index("  test-media:")
    end = text.index("    steps:", marker)
    block = text[marker:end]
    groups = {}
    for m in re.finditer(r"- group: (\d+)\s*\n\s*tests: '([^']+)'", block):
        groups[int(m.group(1))] = m.group(2).split("|")
    return groups


def main() -> int:
    groups = workflow_groups()
    if not groups:
        print("FAIL: no media groups found in %s" % WORKFLOW)
        return 1

    dev = workflow_groups(WORKFLOW_DEV)
    if dev != groups:
        print("FAIL: the media matrix differs between test.yml and pullrequest.yml")
        print("  pullrequest:", {k: len(v) for k, v in sorted(groups.items())})
        print("  test.yml:   ", {k: len(v) for k, v in sorted(dev.items())})
        return 1

    listed = [name for names in groups.values() for name in names]
    duplicates = sorted({n for n in listed if listed.count(n) > 1})
    covered = set(listed)
    source = source_tests()

    seen = set()
    for group, names in sorted(groups.items()):
        print("group %d: %d tests" % (group, len(names)))
        seen.update(names)

    problems = []
    missing = sorted(source - covered)
    unknown = sorted(covered - source)
    if missing:
        problems.append("not in any group: %s" % ", ".join(missing))
    if unknown:
        problems.append("listed but no such test: %s" % ", ".join(unknown))
    if duplicates:
        problems.append("in more than one group: %s" % ", ".join(duplicates))

    if problems:
        for p in problems:
            print("FAIL:", p)
        print("Fix the media matrix in %s (or the test names in test/*.go)." % WORKFLOW)
        return 1

    print("ok: %d WithStream tests, all assigned exactly once" % len(source))
    return 0


if __name__ == "__main__":
    sys.exit(main())
