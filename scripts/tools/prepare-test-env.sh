#!/bin/sh
# Fixtures the system/media tests depend on, in ONE place.
#
# Why this exists: the media tests run as the runner user and write into the container's data volume
# (/data/upload), which the container itself owns as root. The permission had been opened inline in
# one job; when the suite was split into parallel groups the new jobs silently lost it and only the
# vLive tests failed. Keeping the fixture here means every caller (serial job, media group, future
# runner) gets the same prerequisites instead of re-deriving them.
#
# Idempotent; safe to call more than once.
set -e

sudo mkdir -p /data/upload
sudo chmod 777 /data/upload
