#!/usr/bin/env bash
# Thin wrapper: run the CI gates that match the changed paths in this working tree.
# Delegates to `go run ./internal/devcmd/ci-gates run` from the go/tools/ directory.
#
# Usage: scripts/dev/run-selected-gates.sh [--base <ref>] [--tier <tier>]
#                                           [--paths-from <file|->]
#
# All flags are passed through to ci-gates run unchanged. See
# docs/public/reference/local-testing.md for the full guide.
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
# #9066: cgo needs -std=gnu17 on GCC 15 + glibc 2.43; see scripts/lib/common/cgo-cflags.sh.
# shellcheck source=../lib/common/cgo-cflags.sh
source "${repo_root}/scripts/lib/common/cgo-cflags.sh"
eshu_export_cgo_cflags
registry="${repo_root}/specs/ci-gates.v1.yaml"

# --repo-root is passed explicitly so selected gate commands (which are
# repo-root-relative, e.g. "bash scripts/...", "cd go && ...") run from the repo
# root, not from go/tools/ where `go -C` places this process.
exec go -C "${repo_root}/go/tools" run ./internal/devcmd/ci-gates run \
	--registry "${registry}" \
	--repo-root "${repo_root}" \
	"$@"
