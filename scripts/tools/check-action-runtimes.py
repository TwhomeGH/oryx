#!/usr/bin/env python3
"""Fail when a workflow pins an action whose runtime is an end-of-life Node version.

GitHub is retiring Node 20 for actions: runners already force those actions onto Node 24 and emit a
warning on every job, and at some point the forced shim goes away. The runtime lives in each action
repository's `action.yml` (`runs.using`), not in our workflow, so it is invisible to a review — this
check makes it visible and keeps the whole repo from accumulating stale `@vN` pins.

Runs against the GitHub API with the job's GITHUB_TOKEN (5,000 requests/hour; this uses a handful).
Usage:
  python3 scripts/tools/check-action-runtimes.py            # check
  python3 scripts/tools/check-action-runtimes.py --list     # print a table and exit 0
"""
import argparse
import base64
import io
import json
import os
import re
import sys
import urllib.error
import urllib.request
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
WORKFLOWS = sorted((ROOT / ".github" / "workflows").glob("*.yml"))
API = "https://api.github.com"
EOL_NODES = {"node12", "node16", "node20"}


def token() -> str:
    tok = os.environ.get("GITHUB_TOKEN") or os.environ.get("GH_TOKEN")
    if tok:
        return tok
    import subprocess
    out = subprocess.run(["gh", "auth", "token"], capture_output=True, text=True)
    return out.stdout.strip()


def api_json(path: str, tok: str):
    req = urllib.request.Request(API + path, headers={
        "Authorization": "Bearer " + tok,
        "Accept": "application/vnd.github+json",
        "User-Agent": "oryx-action-runtime-check",
    })
    with urllib.request.urlopen(req, timeout=20) as r:
        return json.load(r)


def action_refs():
    refs = {}
    for path in WORKFLOWS:
        text = io.open(path, encoding="utf-8").read()
        for m in re.finditer(r"uses:\s*([A-Za-z0-9_.-]+/[A-Za-z0-9_.\-/]+)@([A-Za-z0-9_.\-]+)", text):
            repo, ref = m.group(1), m.group(2)
            if repo.startswith("actions/" ) or "/" in repo:  # owner/repo[/path]
                owner_repo = "/".join(repo.split("/")[:2])
                refs.setdefault((owner_repo, ref), set()).add(path.name)
    return refs


def runtime_of(repo: str, ref: str, tok: str):
    for name in ("action.yml", "action.yaml"):
        try:
            d = api_json("/repos/%s/contents/%s?ref=%s" % (repo, name, ref), tok)
        except urllib.error.HTTPError as e:
            if e.code == 404:
                continue
            raise
        text = base64.b64decode(d["content"]).decode("utf-8", errors="replace")
        m = re.search(r"using:\s*['\"]?([A-Za-z0-9]+)", text)
        return (m.group(1).lower() if m else "?")
    return "missing"


def main() -> int:
    ap = argparse.ArgumentParser()
    ap.add_argument("--list", action="store_true", help="print the table and exit 0")
    args = ap.parse_args()

    tok = token()
    if not tok:
        print("FAIL: no GitHub token (set GITHUB_TOKEN or authenticate gh)")
        return 1

    rows, bad = [], []
    for (repo, ref), files in sorted(action_refs().items()):
        using = runtime_of(repo, ref, tok)
        rows.append((repo, ref, using, ",".join(sorted(files))))
        if using in EOL_NODES:
            bad.append((repo, ref, using))

    for repo, ref, using, files in rows:
        print("%-34s @%-6s %-10s %s" % (repo, ref, using, files))

    if args.list:
        return 0
    if bad:
        print("\nFAIL: these actions still declare an end-of-life Node runtime:")
        for repo, ref, using in bad:
            print("  %s@%s -> %s" % (repo, ref, using))
        print("Bump each to the major release whose action.yml declares node24.")
        return 1
    print("\nok: no action declares an end-of-life Node runtime")
    return 0


if __name__ == "__main__":
    sys.exit(main())
