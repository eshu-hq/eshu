#!/usr/bin/env bash
# Seeded RED/GREEN proof for the #12384 custom analyzers in
# tools/golangci-lint-eshu (eshuclock, eshunolint, eshuexhaustive),
# through the real golangci-lint binary with the plugin loaded.
#
# RED seeds plant one violation per analyzer in a scratch copy of the
# Go module (same module path, so the stub facts enum carries the
# production import path the analyzer keys on); GREEN seeds are the
# compliant shapes. The tree half lints the real packages the
# analyzers scope to. Also proves the precommit plugin cache: a
# second precommit lint must report a cache hit and leave the cached
# .so untouched. The plugin's unit tests carry the ratchet churn
# probe table (net-zero churn across functions, the W1 same-func
# identical-line statement swap, closure-to-closure moves, net+1,
# pure deletion, and +50 line shifts), which a scratch module cannot
# express because the baselines are embedded in the plugin.
#
# Usage: test-golangci-eshu-analyzers.sh [--skip-tree]
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
go_dir="${repo_root}/go"
skip_tree=0
[ "${1:-}" = "--skip-tree" ] && skip_tree=1

# shellcheck source=scripts/lib/common/gate-fix-hint.sh
. "${repo_root}/scripts/lib/common/gate-fix-hint.sh"

# One owner of the pinned golangci-lint version: precommit-go.sh. Never
# lint with an unverified $PATH golangci-lint: a dev host's copy (and its
# Go build) routinely disagrees with the CI pin, and a Go plugin only loads
# into a host binary built by the exact same Go release.
golangci_bin="$(bash "${repo_root}/scripts/dev/precommit-go.sh" golangci-bin)" &&
  [ -x "${golangci_bin}" ] || {
  gate_fail_with_fix "pinned golangci-lint is unavailable" \
    "run bash scripts/dev/precommit-go.sh golangci-bin and fix its install error (needs go and network for the one-time install)"
  exit 2
}

tmp_root="$(mktemp -d)"
trap 'rm -rf "${tmp_root}" 2>/dev/null || true' EXIT
export GOFLAGS=-mod=mod
unset GOROOT

fail() {
  gate_fail_with_fix "$1" \
    "inspect the analyzer and its fixtures: cd tools/golangci-lint-eshu && go test -count=1 . (then re-run bash scripts/tests/test-golangci-eshu-analyzers.sh)"
  exit 1
}

# The real config must enable all three analyzers and the flipped
# nolintlint gate; --enable-only below would mask a config regression.
for linter in eshuclock eshunolint eshuexhaustive; do
  rg --quiet "^    - ${linter}$" "${go_dir}/.golangci.yml" ||
    fail "CONFIG: ${linter} is not in linters.enable in go/.golangci.yml"
done
rg --quiet 'allow-unused: false' "${go_dir}/.golangci.yml" ||
  fail "CONFIG: nolintlint.allow-unused is not false in go/.golangci.yml"

# Ratchet churn probe table (identity_test.go / baseline_test.go in
# the plugin package): statement-span identities must report every
# churn shape and pass every benign shape.
(cd "${repo_root}/tools/golangci-lint-eshu" && go test -count=1 .) \
  >"${tmp_root}/unit.out" 2>&1 ||
  { cat "${tmp_root}/unit.out" >&2; fail "UNIT: plugin tests (churn probe table) failed"; }

# Build the plugin with the Go release that built the pinned host binary
# (plugin.Open rejects any other build), while linting runs under the
# go/go.mod toolchain so go/packages loads the module with the right
# compiler (#9098). The two differ on hosts whose cached binary predates
# a go.mod bump.
# shellcheck source=scripts/lib/common/precommit-go-plugins.sh
. "${repo_root}/scripts/lib/common/precommit-go-plugins.sh"
die() { gate_fail_with_fix "$1" "reinstall the pinned binary: rm it from the tool cache, then bash scripts/dev/precommit-go.sh golangci-bin"; exit 2; }
plugin_toolchain="$(plugin_gotoolchain "${golangci_bin}")"
# shellcheck source=scripts/lib/common/go-toolchain.sh
. "${repo_root}/scripts/lib/common/go-toolchain.sh"
lint_toolchain="$(eshu_go_toolchain "${repo_root}")"
# shellcheck source=scripts/lib/common/cgo-cflags.sh
. "${repo_root}/scripts/lib/common/cgo-cflags.sh"
eshu_export_cgo_cflags
lint_env=()
if [ -n "${lint_toolchain}" ]; then
  lint_env+=("GOTOOLCHAIN=${lint_toolchain}")
fi
golangci() { env ${lint_env[@]+"${lint_env[@]}"} "${golangci_bin}" "$@"; }

plugin_so="${tmp_root}/eshu.so"
(cd "${repo_root}/tools/golangci-lint-eshu" &&
  CGO_ENABLED=1 GOTOOLCHAIN="${plugin_toolchain}" go build -buildmode=plugin -o "${plugin_so}" .) ||
  fail "BUILD: tools/golangci-lint-eshu plugin failed to build"

# Minimal config: only the three custom linters, at scratch paths.
config="${tmp_root}/golangci.yml"
printf '%s\n' 'version: "2"' 'linters:' '  default: none' \
  '  enable: [eshuclock, eshunolint, eshuexhaustive]' '  settings:' \
  '    custom:' >"${config}"
for linter in eshuclock eshunolint eshuexhaustive; do
  printf '%s\n' "      ${linter}:" '        type: goplugin' \
    "        path: ${plugin_so}" "        description: seed" \
    '        original-url: github.com/eshu-hq/eshu/tools/golangci-lint-eshu' \
    "        settings: {analyzer: ${linter}}" >>"${config}"
done

seed_module() {
  local dir="${tmp_root}/seed/go"
  mkdir -p "${dir}"
  cp "${go_dir}/go.mod" "${go_dir}/go.sum" "${dir}/"
  printf '%s\n' "${dir}"
}
write_seed() { mkdir -p "$(dirname "$1")"; printf '%s\n' "$2" >"$1"; }
lint_seed() { (cd "$1" && golangci run --config "${config}" --issues-exit-code 1 "$2") >"$3" 2>&1; }

dir="$(seed_module)"
hdr='// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq
'

# Stub facts enum at the production import path.
write_seed "${dir}/internal/facts/facts.go" "${hdr}package facts

type FactKindTruthProfile string

const (
	FactKindTruthDeterministic    FactKindTruthProfile = \"deterministic\"
	FactKindTruthProviderGated    FactKindTruthProfile = \"provider_gated\"
	FactKindTruthFixtureGated     FactKindTruthProfile = \"fixture_gated\"
	FactKindTruthOptionalSemantic FactKindTruthProfile = \"optional_semantic\"
)"

# RED: time.Now() in reducer scope.
write_seed "${dir}/internal/reducer/seed/seed.go" "${hdr}package seed

import \"time\"

func Bad() time.Time { return time.Now() }"
lint_seed "${dir}" ./internal/reducer/seed/... "${tmp_root}/clock-red.out" &&
  { cat "${tmp_root}/clock-red.out" >&2; fail "RED: time.Now() in internal/reducer was not reported"; }
rg --quiet 'internal/contract/clock.Clock' "${tmp_root}/clock-red.out" ||
  { cat "${tmp_root}/clock-red.out" >&2; fail "RED: eshuclock diagnostic does not name internal/contract/clock.Clock"; }

# RED: dot-import of "time" in reducer scope (hides Now from the
# selector scan; the import itself and the bare Now() call report).
write_seed "${dir}/internal/reducer/seed/seed.go" "${hdr}package seed

import . \"time\"

func BadDot() Time { return Now() }"
lint_seed "${dir}" ./internal/reducer/seed/... "${tmp_root}/clock-dot.out" &&
  { cat "${tmp_root}/clock-dot.out" >&2; fail "RED: dot-import of time in internal/reducer was not reported"; }
rg --quiet 'dot-import .*internal/contract/clock.Clock' "${tmp_root}/clock-dot.out" ||
  { cat "${tmp_root}/clock-dot.out" >&2; fail "RED: eshuclock dot-import diagnostic does not name internal/contract/clock.Clock"; }

# GREEN: injected clock seam shape (a Now func field, no time.Now call).
write_seed "${dir}/internal/reducer/seed/seed.go" "${hdr}package seed

import \"time\"

type Svc struct{ Now func() time.Time }

func (s Svc) Good() time.Time { return s.Now() }"
lint_seed "${dir}" ./internal/reducer/seed/... "${tmp_root}/clock-green.out" ||
  { cat "${tmp_root}/clock-green.out" >&2; fail "GREEN: injected clock seam was reported"; }

# RED: //nolint without an issue reference.
write_seed "${dir}/internal/reducer/seed/seed.go" "${hdr}package seed

func Bad() {} //nolint:errcheck // no issue reference here"
lint_seed "${dir}" ./internal/reducer/seed/... "${tmp_root}/nolint-red.out" &&
  { cat "${tmp_root}/nolint-red.out" >&2; fail "RED: unreferenced //nolint was not reported"; }
rg --quiet 'must cite an issue' "${tmp_root}/nolint-red.out" ||
  { cat "${tmp_root}/nolint-red.out" >&2; fail "RED: eshunolint diagnostic missing"; }

# GREEN: //nolint citing an issue.
write_seed "${dir}/internal/reducer/seed/seed.go" "${hdr}package seed

func Good() {} //nolint:errcheck // tracked in #12384"
lint_seed "${dir}" ./internal/reducer/seed/... "${tmp_root}/nolint-green.out" ||
  { cat "${tmp_root}/nolint-green.out" >&2; fail "GREEN: issue-citing //nolint was reported"; }

# RED: switch over closed enum missing members, default present.
write_seed "${dir}/internal/reducer/seed/seed.go" "${hdr}package seed

import \"github.com/eshu-hq/eshu/go/internal/facts\"

func Bad(p facts.FactKindTruthProfile) int {
	switch p {
	case facts.FactKindTruthDeterministic:
		return 1
	default:
		return 0
	}
}"
lint_seed "${dir}" ./internal/reducer/seed/... "${tmp_root}/exh-red.out" &&
  { cat "${tmp_root}/exh-red.out" >&2; fail "RED: unhandled enum members were not reported"; }
rg --quiet 'missing cases: FactKindTruthFixtureGated, FactKindTruthOptionalSemantic, FactKindTruthProviderGated' "${tmp_root}/exh-red.out" ||
  { cat "${tmp_root}/exh-red.out" >&2; fail "RED: eshuexhaustive diagnostic does not name the missing members"; }

# GREEN: every member cased (default may stay).
write_seed "${dir}/internal/reducer/seed/seed.go" "${hdr}package seed

import \"github.com/eshu-hq/eshu/go/internal/facts\"

func Good(p facts.FactKindTruthProfile) int {
	switch p {
	case facts.FactKindTruthDeterministic, facts.FactKindTruthProviderGated:
		return 1
	case facts.FactKindTruthFixtureGated, facts.FactKindTruthOptionalSemantic:
		return 2
	default:
		return 0
	}
}"
lint_seed "${dir}" ./internal/reducer/seed/... "${tmp_root}/exh-green.out" ||
  { cat "${tmp_root}/exh-green.out" >&2; fail "GREEN: exhaustive switch was reported"; }

# Plugin cache proof: two precommit lint runs; the second must be a
# cache hit and the cached eshu.so mtime must not change.
cache_file="go/internal/contract/queue/models.go"
bash "${repo_root}/scripts/dev/precommit-go.sh" lint "${cache_file}" >"${tmp_root}/cache1.out" 2>&1 ||
  { cat "${tmp_root}/cache1.out" >&2; fail "CACHE: first precommit lint failed"; }
tool_cache_dir="$(bash "${repo_root}/scripts/dev/precommit-go.sh" cache-paths | rg '^tool_cache_dir=' | cut -d= -f2-)"
so_path="$(ls -t "${tool_cache_dir}"/plugins-*/eshu.so 2>/dev/null | head -1)"
[ -n "${so_path}" ] || fail "CACHE: no cached eshu.so under ${tool_cache_dir}/plugins-*"
mtime_before="$(stat -c %Y "${so_path}" 2>/dev/null || stat -f %m "${so_path}")"
sleep 1
bash "${repo_root}/scripts/dev/precommit-go.sh" lint "${cache_file}" >"${tmp_root}/cache2.out" 2>&1 ||
  { cat "${tmp_root}/cache2.out" >&2; fail "CACHE: second precommit lint failed"; }
rg --quiet 'custom plugin cache hit' "${tmp_root}/cache2.out" ||
  { cat "${tmp_root}/cache2.out" >&2; fail "CACHE: second precommit lint was not a plugin cache hit"; }
mtime_after="$(stat -c %Y "${so_path}" 2>/dev/null || stat -f %m "${so_path}")"
[ "${mtime_before}" = "${mtime_after}" ] ||
  fail "CACHE: cached eshu.so was rebuilt on a cache hit (${so_path})"

if [ "${skip_tree}" -eq 0 ]; then
  # The real config loads both custom plugins from ../tools/*/*.so, which
  # exist only after a CI-style build; point it at scratch builds made
  # with the host binary's toolchain instead of requiring them in place.
  filelength_so="${tmp_root}/filelength.so"
  (cd "${repo_root}/tools/golangci-lint-filelength" &&
    CGO_ENABLED=1 GOTOOLCHAIN="${plugin_toolchain}" go build -buildmode=plugin -o "${filelength_so}" .) ||
    fail "BUILD: tools/golangci-lint-filelength plugin failed to build"
  tree_config="${tmp_root}/golangci-tree.yml"
  sed -e "s|path: ../tools/golangci-lint-filelength/filelength.so|path: ${filelength_so}|" \
    -e "s|path: ../tools/golangci-lint-eshu/eshu.so|path: ${plugin_so}|" \
    "${go_dir}/.golangci.yml" >"${tree_config}"
  (cd "${go_dir}" && env -u GOFLAGS ${lint_env[@]+"${lint_env[@]}"} "${golangci_bin}" run \
    --config "${tree_config}" \
    --enable-only eshuclock,eshunolint,eshuexhaustive --timeout 10m \
    ./internal/reducer/... ./internal/projector/... \
    ./internal/queue/... ./internal/facts/...) \
    >"${tmp_root}/tree.out" 2>&1 ||
    { cat "${tmp_root}/tree.out" >&2; fail "GREEN: the real scoped trees violate an eshu analyzer"; }
fi

printf 'eshu analyzers: seeded RED/GREEN, config, and plugin-cache cases passed\n'
