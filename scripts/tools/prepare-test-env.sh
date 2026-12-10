#!/bin/sh
# Fixtures the system/media tests depend on, in ONE place.
#
# Why this exists: the media tests run as the runner user and write into the container's data volume
# (/data/upload), which the container itself owns as root. The permission had been opened inline in
# one job; when the suite was split into parallel groups the new jobs silently lost it and only the
# vLive tests failed. Keeping the fixture here means every caller (serial job, media group, future
# runner) gets the same prerequisites instead of re-deriving them.
#
# The media sample is VERSIONED IN THIS REPO (test/source.200kbps.768x320.flv), not downloaded from
# ossrs/srs. This fork is an independent product line and must not break when upstream replaces its
# demo file; on 2026-11-30 it did exactly that (854x480 Main), failing the vLive tests that assert the
# 768x320 High profile. The bytes come from ossrs/srs at 55b4218a6ba7 (MIT) and are checked by sha256
# so an accidental replacement is caught here instead of in a codec assertion.
#
# Idempotent; safe to call more than once.
set -e

script_dir=$(cd "$(dirname "$0")" && pwd)
repo_root=$(cd "$script_dir/../.." && pwd)

sample_sha256=${ORYX_TEST_SAMPLE_SHA256:-4bcba9c69abade633de8db528d13e172e6154a0cb3405131d0d096a4f7a23e61}
sample_path="$repo_root/test/source.200kbps.768x320.flv"

want_fixture=0
if [ "$1" = "--media" ]; then
  want_fixture=1
fi

if [ "${ORYX_SKIP_DATA_PERMS:-0}" != "1" ]; then
  sudo mkdir -p /data/upload
  sudo chmod 777 /data/upload
fi

# Only media tests read the sample; other jobs skip the 6.6MB download.
if [ "$want_fixture" != "1" ]; then
  echo "test fixture skipped (no --media)"
  exit 0
fi

if [ ! -f "$sample_path" ]; then
  echo "::error::test fixture missing: $sample_path"
  echo "It is tracked in git; restore it with: git checkout -- test/source.200kbps.768x320.flv"
  exit 1
fi
current=$(sha256sum "$sample_path" | cut -d' ' -f1)
if [ "$current" != "$sample_sha256" ]; then
  echo "::error::test fixture checksum mismatch: expected $sample_sha256 got $current"
  echo "The fixture is versioned on purpose. If it was intentionally replaced, update"
  echo "ORYX_TEST_SAMPLE_SHA256 here and the codec assertions in test/*_test.go together."
  exit 1
fi

size=$(stat -c%s "$sample_path" 2>/dev/null || stat -f%z "$sample_path")
echo "test input file: ${size} bytes, sha256 verified"
