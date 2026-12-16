#!/usr/bin/env python3
"""Generate ui/src/resources/release-notes.json from docs/change-history.md.

The change history is the single source of truth: bump-version.ps1 writes a release entry there,
and this script derives the compact JSON that the console's 版本紀錄 page bundles. Keeping the
derivation checked in CI prevents the page from showing stale release notes.

Usage:
  python scripts/tools/gen-release-notes.py            # rewrite release-notes.json
  python scripts/tools/gen-release-notes.py --check    # exit 1 if out of date
"""

import argparse
import io
import json
import os
import re
import sys

ROOT = os.path.dirname(os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
CHANGELOG = os.path.join(ROOT, "docs", "change-history.md")
OUTPUT = os.path.join(ROOT, "ui", "src", "resources", "release-notes.json")
MAX_RELEASES = 8

RELEASE_RE = re.compile(r"^## (\d{4}\.\d{2}\.\d{2})(?: (\d{2}:\d{2}))? (v\d+\.\d+\.\d+) ?(.*)$")
CORE_RE = re.compile(r"^\*\*核心\*\*:\s*(.*)$")


def parse_core(line):
    srs = re.search(r"SRS `([^`]+)`(?:（([^）]+)）)?", line)
    valkey = re.search(r"Valkey `([^`]+)`(?:（([^）]+)）)?", line)
    core = {}
    if srs:
        core["srs"] = {"image": srs.group(1)}
        if srs.group(2):
            core["srs"]["version"] = srs.group(2)
    if valkey:
        core["valkey"] = {"image": valkey.group(1)}
        if valkey.group(2):
            core["valkey"]["version"] = valkey.group(2)
    return core or None


def parse_releases(text):
    entries = []
    current = None
    section = ""

    def finish():
        nonlocal current
        if current is not None:
            entries.append(current)
            current = None

    for raw in text.splitlines():
        line = raw.rstrip("\r\n")
        m = RELEASE_RE.match(line)
        if m:
            finish()
            date = m.group(1) + ((" " + m.group(2)) if m.group(2) else "")
            current = {
                "version": m.group(3),
                "date": date,
                "title": m.group(4).strip(),
                "core": None,
                "highlights": [],
                "changes": [],
            }
            section = ""
            continue
        if current is None:
            continue
        if line.strip() == "---":
            finish()
            section = ""
            continue
        if line.startswith("### "):
            if line.startswith("### 重點"):
                section = "highlights"
            elif line.startswith("### 修改"):
                section = "changes"
            else:
                section = ""
            continue
        if line.startswith("## ") or line.startswith("**"):
            if CORE_RE.match(line):
                current["core"] = parse_core(line)
            section = ""
            continue
        stripped = line.lstrip()
        if section in ("highlights", "changes") and stripped.startswith("- "):
            item = stripped[2:].strip()
            if item:
                current[section].append(item)
    finish()
    return entries


def load_releases():
    with io.open(CHANGELOG, encoding="utf-8") as f:
        return parse_releases(f.read())


def build_payload():
    return {
        "source": "docs/change-history.md",
        "releases": load_releases()[:MAX_RELEASES],
    }


def render_core(core):
    core = core or {}
    parts = []
    srs = core.get("srs") or {}
    valkey = core.get("valkey") or {}
    if srs.get("image"):
        part = "SRS `%s`" % srs["image"]
        if srs.get("version"):
            part += "（%s）" % srs["version"]
        parts.append(part)
    if valkey.get("image"):
        part = "Valkey `%s`" % valkey["image"]
        if valkey.get("version"):
            part += "（%s）" % valkey["version"]
        parts.append(part)
    return " · ".join(parts)


def render_github_body(entry):
    lines = ["## %s %s" % (entry["version"], entry["title"]), "", "**日期**: %s" % entry["date"]]
    core = render_core(entry.get("core"))
    if core:
        lines += ["", "**核心**: %s" % core]
    if entry.get("highlights"):
        lines += ["", "### 重點", ""]
        lines += ["- %s" % item for item in entry["highlights"]]
    if entry.get("changes"):
        lines += ["", "### 變更", ""]
        lines += ["- %s" % item for item in entry["changes"]]
    lines += ["", "完整變更歷史：https://twhomegh.github.io/oryx/changelog/"]
    return "\n".join(lines) + "\n"


def render(payload):
    return json.dumps(payload, ensure_ascii=False, indent=2) + "\n"


def main():
    parser = argparse.ArgumentParser(description="Generate release-notes.json from change-history.md")
    parser.add_argument("--check", action="store_true", help="fail if release-notes.json is stale")
    parser.add_argument("--github-release", action="store_true", help="print the GitHub Release body for --version")
    parser.add_argument("--version", help="release version for --github-release (e.g. v5.22.17)")
    args = parser.parse_args()

    if args.github_release:
        releases = load_releases()
        target = (args.version or (releases[0]["version"] if releases else "")).strip()
        if target and not target.startswith("v"):
            target = "v" + target
        entry = next((r for r in releases if r["version"] == target), None)
        if entry is None:
            print("no release entry for %s in docs/change-history.md" % target, file=sys.stderr)
            return 1
        sys.stdout.write(render_github_body(entry))
        return 0

    payload = build_payload()
    rendered = render(payload)
    current = ""
    if os.path.exists(OUTPUT):
        with io.open(OUTPUT, encoding="utf-8") as f:
            current = f.read()

    if args.check:
        if current != rendered:
            print("release-notes.json is out of date.")
            print("Run: python scripts/tools/gen-release-notes.py")
            return 1
        print("release-notes.json is up to date (%d releases)." % len(payload["releases"]))
        return 0

    os.makedirs(os.path.dirname(OUTPUT), exist_ok=True)
    with io.open(OUTPUT, "w", encoding="utf-8", newline="\n") as f:
        f.write(rendered)
    print("wrote %s (%d releases)" % (OUTPUT, len(payload["releases"])))
    if len(payload["releases"]) == 0:
        print("WARNING: no dated vX.Y.Z release entries found in docs/change-history.md", file=sys.stderr)
    return 0


if __name__ == "__main__":
    sys.exit(main())
