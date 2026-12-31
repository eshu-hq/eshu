#!/usr/bin/env bash
#
# refresh-eol-snapshot.sh — #9163: re-fetch the vendored endoflife.date
# snapshot for the eight mapped runtimes and stamp snapshot_date.
#
# The query read path (go/internal/env/eol) reads only
# these vendored files, so air-gapped deployments behave identically modulo
# staleness. Run this, review the diff, and open the update as a normal PR.
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
snapshot_dir="${repo_root}/go/internal/env/eol/snapshots"
mkdir -p "${snapshot_dir}"

command -v curl >/dev/null 2>&1 || { printf 'refresh-eol-snapshot: missing curl\n' >&2; exit 1; }

for slug in nodejs go python ruby php rust terraform dotnet; do
	curl -sS --fail --max-time 60 "https://endoflife.date/api/${slug}.json" -o "${snapshot_dir}/${slug}.json"
done
date -u +%F > "${snapshot_dir}/snapshot_date"

# Validate the fetched snapshot through the same ParseSnapshot seam the read
# path uses: the package tests load the vendored files, so a bad fetch fails
# here before it is committed.
(cd "${repo_root}/go" && go test ./internal/env/eol/)

printf 'refresh-eol-snapshot: wrote %s (%s, %s total)\n' \
	"${snapshot_dir}" "$(cat "${snapshot_dir}/snapshot_date")" \
	"$(du -sh "${snapshot_dir}" | cut -f1)" >&2
