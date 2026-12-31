#!/usr/bin/env bash
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
#
# Regenerate the Wave 2A v1.0 Postgres baselines (001_baseline.sql,
# 001_baseline.deferred.sql, 002_baseline_public_only.sql) by replaying
# the pre-squash migrations from a git ref on the digest-pinned
# Postgres 18 image. Re-running produces byte-identical output.
#
# Usage:
#   scripts/generate/postgres-v1-baseline.sh [SRC_REF] [OUT_DIR]
#
# SRC_REF defaults to BASELINE_SOURCE_REF or 5a383a71e4 (the pre-squash
# base; archive tag archive/pre-v1-migrations-598 names the same tree).
# OUT_DIR defaults to go/internal/storage/postgres/migrations.
set -euo pipefail

SRC_REF="${1:-${BASELINE_SOURCE_REF:-5a383a71e4}}"
REPO_ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
OUT_DIR="${2:-$REPO_ROOT/go/internal/storage/postgres/migrations}"
IMAGE="ghcr.io/eshu-hq/ci-postgres-bookworm@sha256:afc7e2d441324c0388fa80c3d24f733b4194a4eb7f47dd8ee2b08eb1a24a647c"
CONTAINER="${GEN_PG_CONTAINER:-eshu-gen-baseline-pg}"
PORT="${GEN_PG_PORT:-55499}"
TMP="$(mktemp -d)"
STARTED=""

cleanup() {
  if [ -n "$STARTED" ]; then docker rm -f "$CONTAINER" >/dev/null 2>&1 || true; fi
  rm -rf "$TMP"
}
trap cleanup EXIT

echo "extracting migrations from $SRC_REF"
git -C "$REPO_ROOT" archive "$SRC_REF" go/internal/storage/postgres/migrations | tar -x -C "$TMP"
MIG="$TMP/go/internal/storage/postgres/migrations"
mkdir -p "$OUT_DIR"

# PublicOnly set from embed.go at the source ref (single source of truth).
rg -o 'migrations/[0-9][^"]+\.sql' "$MIG/embed.go" | sed 's|.*/||' | LC_ALL=C sort -u > "$TMP/publiconly.txt"
(cd "$MIG" && LC_ALL=C ls *.sql | LC_ALL=C sort) > "$TMP/all.txt"
comm -23 "$TMP/all.txt" "$TMP/publiconly.txt" | rg -v '^558_kubernetes_live_object_ownership_current\.sql$' > "$TMP/nonpublic.txt"
echo "files: all=$(wc -l < "$TMP/all.txt") publiconly=$(wc -l < "$TMP/publiconly.txt") nonpublic001=$(wc -l < "$TMP/nonpublic.txt")"

docker rm -f "$CONTAINER" >/dev/null 2>&1 || true
docker run -d --name "$CONTAINER" -e POSTGRES_PASSWORD=pw -p "$PORT:5432" "$IMAGE" >/dev/null
STARTED=1
for _ in $(seq 1 60); do
  docker exec "$CONTAINER" pg_isready -U postgres >/dev/null 2>&1 && break
  sleep 1
done

replay() { # db listfile
  docker exec "$CONTAINER" psql -U postgres -c "DROP DATABASE IF EXISTS $1" -c "CREATE DATABASE $1" >/dev/null
  while read -r f; do
    docker exec -i "$CONTAINER" psql -U postgres -d "$1" -v ON_ERROR_STOP=1 -q -f - < "$MIG/$f" 2>"$TMP/replay.err" || {
      echo "replay failed at $f:" >&2; cat "$TMP/replay.err" >&2; exit 1
    }
  done < "$2"
  echo "replayed $(wc -l < "$2") files into $1"
}
replay gen_np "$TMP/nonpublic.txt"
replay gen_full "$TMP/all.txt"

docker exec "$CONTAINER" pg_dump -U postgres -d gen_np --schema-only --no-owner --no-privileges > "$TMP/np_dump.sql"

: > "$TMP/pubonly_concat.sql"
while read -r f; do
  echo "-- ==== $f ====" >> "$TMP/pubonly_concat.sql"
  cat "$MIG/$f" >> "$TMP/pubonly_concat.sql"
  echo >> "$TMP/pubonly_concat.sql"
done < "$TMP/publiconly.txt"

GEN_PG_CONTAINER="$CONTAINER" GEN_NP_DB=gen_np GEN_FULL_DB=gen_full \
GEN_SRC_REF="$SRC_REF" GEN_IMAGE_DIGEST="$IMAGE" \
python3 "$REPO_ROOT/scripts/generate/postgres-v1-baseline.py" "$OUT_DIR" "$TMP"

# 003 is the verbatim 558 rename, copied unchanged from the source ref.
cp "$MIG/558_kubernetes_live_object_ownership_current.sql" "$OUT_DIR/003_kubernetes_live_object_ownership_current.sql"

sha256sum "$OUT_DIR/001_baseline.sql" "$OUT_DIR/001_baseline.deferred.sql" \
  "$OUT_DIR/002_baseline_public_only.sql" "$OUT_DIR/003_kubernetes_live_object_ownership_current.sql"
echo "done (container $CONTAINER removed on exit)"
