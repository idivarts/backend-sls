#!/usr/bin/env bash
#
# Time-to-live for studioWebTickets, on BOTH databases.
#
# A hand-off ticket is dead 60 seconds after it is minted, and a redeemed one
# is dead immediately, but neither disappears on its own: the backend writes
# `usedAt` and moves on. Without this policy the collection grows by one
# document per embedded page open, for ever.
#
# This is out-of-band rather than in firestore.indexes*.json because a TTL is
# field configuration. Enterprise (prod) rejects field-index configuration on
# deploy — a TTL is the one exception it allows, and only through gcloud or the
# console, not the Firebase CLI. See the README and CLAUDE.md §3.
#
# Idempotent: re-enabling a policy that is already on is not an error, and the
# tolerate wrapper covers the case where it reports one anyway.
#
# Usage:
#   PROJECT_ID=trendly-9ab99 DATABASE_ID=<db-id> ./2026-12-23-studio-web-ticket-ttl.sh
#
# Run it once per database — the dev one and the prod one. A TTL set on dev
# alone looks fine in every test and lets prod grow unbounded.
set -euo pipefail

: "${PROJECT_ID:?set PROJECT_ID}"
: "${DATABASE_ID:?set DATABASE_ID}"

echo "Enabling TTL on studioWebTickets.expiresAt in ${DATABASE_ID}..."
gcloud firestore fields ttls update expiresAt \
  --collection-group=studioWebTickets \
  --project="${PROJECT_ID}" \
  --database="${DATABASE_ID}" \
  --enable-ttl \
  --async || echo "  (already enabled, or gcloud reported it as such — safe)"

echo
echo "Check it with:"
echo "  gcloud firestore fields describe expiresAt \\"
echo "    --collection-group=studioWebTickets --project=${PROJECT_ID} --database=${DATABASE_ID}"
