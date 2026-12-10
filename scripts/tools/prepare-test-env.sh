#!/bin/sh
# Fixtures the system/media tests depend on, in ONE place.
#
# Why this exists: the media tests run as the runner user and write into the container's data volume
# (/data/upload), which the container itself owns as root. The permission had been opened inline in
# one job; when the suite was split into parallel groups the new jobs silently lost it and only the
# vLive tests failed. Keeping the fixture here means every caller (serial job, media group, future
# runner) gets the same prerequisites instead of re-deriving them.
#
# The media sample is pinned to an immutable upstream commit and verified by checksum. It used to be
# downloaded from `develop`, and on 2026-11-30 upstream replaced it with a 854x480 Main profile clip,
# which broke the vLive tests that assert the 768x320 High profile of this fixture. A moving ref is
# not a fixture: pin the commit, pin the hash, and update both together with the assertions if the
# sample ever has to change.
#
# Idempotent; safe to call more than once.
set -e

script_dir=$(cd "$(dirname "$0")" && pwd)
repo_root=$(cd "$script_dir/../.." && pwd)

sample_url=${ORYX_TEST_SAMPLE_URL:-https://raw.githubusercontent.com/ossrs/srs/55b4218a6ba7f28950ba5df1897130f100fd6da0/doc/source.flv}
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

current=""
if [ -f "$sample_path" ]; then
  current=$(sha256sum "$sample_path" | cut -d' ' -f1)
fi
if [ "$current" != "$sample_sha256" ]; then
  echo "Downloading test fixture from the pinned commit."
  curl --fail --location --output "$sample_path.part" "$sample_url"
  current=$(sha256sum "$sample_path.part" | cut -d' ' -f1)
  if [ "$current" != "$sample_sha256" ]; then
    rm -f "$sample_path.part"
    echo "::error::test fixture checksum mismatch: expected $sample_sha256 got $current"
    echo "If the sample was intentionally updated, change ORYX_TEST_SAMPLE_SHA256, the pinned"
    echo "commit in ORYX_TEST_SAMPLE_URL, and the codec assertions in test/*_test.go together."
    exit 1
  fi
  mv "$sample_path.part" "$sample_path"
fi

size=$(stat -c%s "$sample_path" 2>/dev/null || stat -f%z "$sample_path")
echo "test input file: ${size} bytes, sha256 verified"
