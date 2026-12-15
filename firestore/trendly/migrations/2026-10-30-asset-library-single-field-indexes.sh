#!/usr/bin/env bash
#
# Enterprise (prod) single-field index migration — the asset library.
#
# Why this file exists at all: the prod Firestore database runs the Enterprise
# edition, which REJECTS field-index configuration on
# `firebase deploy --only firestore:indexes`, so every single-field index for
# prod is created out-of-band with gcloud. See
# create-enterprise-single-field-indexes.sh for the long version.
#
# Idempotent in effect: gcloud errors if an index already exists, which is safe
# to ignore.
#
# Usage:
#   PROJECT_ID=trendly-9ab99 DATABASE_ID=<prod-db-id> \
#     ./2026-10-30-asset-library-single-field-indexes.sh
set -euo pipefail

# Run one gcloud index-create, tolerating an index that is already there.
#
# These scripts are re-run every time a line is appended to them, so a duplicate
# must not be fatal. It WAS fatal: with `set -e` and a bare `gcloud` call, the
# first already-existing index killed the run, so every line below it silently
# never executed. That is how `designs.updatedAt` ended up missing from prod
# while the script reported nothing wrong (2026-12-15).
#
# Deliberately NOT a blanket `|| true`: that would also swallow a
# PERMISSION_DENIED or a mistyped flag and make a run that created nothing look
# like a success. Only ALREADY_EXISTS is forgiven; anything else still fails the
# script.
idx_run() {
  local out rc=0
  out="$(gcloud "$@" 2>&1)" || rc=$?
  printf '%s\n' "$out"
  if (( rc != 0 )); then
    if grep -qiE 'already[ _]exists' <<<"$out"; then
      echo "  -> already exists, skipping"
      return 0
    fi
    echo "  -> FAILED (exit $rc)" >&2
    return "$rc"
  fi
}


PROJECT_ID="${PROJECT_ID:-trendly-9ab99}"
: "${DATABASE_ID:?set DATABASE_ID to the prod (Enterprise) database id}"

# contents.updatedAt (DESCENDING)
#
# Added for the asset library's derived view, which lists a brand's recent
# content to reconstruct library rows from attachments.
#
# It replaced a posting-time RANGE filter, and that is the point: a Firestore
# range filter skips documents missing the field entirely, so filtering on
# postingTimeStamp cannot see an unscheduled draft — which is exactly where an
# upload sits before anyone puts it on the calendar. Measured on dev, one brand
# had 0 of 10 contents with a posting time and 10 of 10 with an updatedAt.
#
# Enterprise still RUNS this query unindexed, just more slowly, so this is a
# performance migration rather than a correctness blocker.
idx_run firestore indexes composite create \
  --project="$PROJECT_ID" \
  --database="$DATABASE_ID" \
  --collection-group=contents \
  --query-scope=COLLECTION \
  --field-config=field-path=updatedAt,order=descending

echo "done — contents.updatedAt (desc) requested for $PROJECT_ID/$DATABASE_ID"

# assets.ingest.status (ASCENDING, COLLECTION_GROUP)
#
# Added for the footage ingest sweep, which finishes what the render worker
# started on an uploaded video. It is a COLLECTION-GROUP query because ingest
# completes on a global cron while assets are brand-scoped subcollections — a
# per-brand sweep would have to enumerate every brand first.
#
# Enterprise does not auto-create single-field indexes and rejects field-index
# config on deploy, so it is created here. It still runs the query unindexed,
# just more slowly, so this is performance rather than a correctness blocker.
idx_run firestore indexes composite create \
  --project="$PROJECT_ID" \
  --database="$DATABASE_ID" \
  --collection-group=assets \
  --query-scope=COLLECTION_GROUP \
  --field-config=field-path=ingest.status,order=ascending

echo "done — assets.ingest.status (collection group) requested"
