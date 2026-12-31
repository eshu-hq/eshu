#!/usr/bin/env bash
# Custom golangci-lint plugin build+cache for scripts/dev/precommit-go.sh
# (sourced, never executed directly). #12384: local lint used to strip the
# custom plugins, so pre-push ran fewer analyzers than CI and
# nolintlint.allow-unused had to stay true. Now the lint arms build both
# plugin .so files (filelength + eshu) once per plugin-source change and
# point a worktree-local config copy at the cached artifacts, so local
# runs execute the exact analyzer set CI runs.
#
# Caller provides: repo_root, script_root, go_dir, tool_cache_dir,
# worktree_cache_dir, golangci_version, note(), die(). Sets globals:
# plugin_host_bin, plugin_toolchain, plugin_key, plugin_dir.
#
# Plugin SOURCES resolve under script_root (the checkout that owns this
# script and tools/), never repo_root (the worktree being linted). The two
# coincide in production, but self-test fixtures run this script against a
# scratch repo_root without tools/: resolving sources via repo_root made
# plugin_cache_key's `ls` fail, and set -euo pipefail killed the lint arm
# silently right after its summary line (#12384 R1).
#
# Cache key = plugin sources (both tools modules: *.go, *.txt baselines,
# go.mod, go.sum) + pinned golangci-lint version + the Go toolchain release
# that compiles the plugins (see plugin_gotoolchain). The golangci analyzer
# cache is also keyed by it (run_golangci) because golangci-lint's own cache
# does not observe .so contents: a rebuilt plugin under an old cache replays
# stale diagnostics.
# Self-test: scripts/tests/test-golangci-eshu-analyzers.sh (cache hit/miss).

# plugin_gotoolchain prints the Go toolchain release that built the golangci
# host binary ($1), e.g. go1.26.11. A Go plugin must be built with the exact
# Go build of the host binary or plugin.Open refuses it, so the plugin build
# follows the binary rather than the ambient toolchain: self-test fixtures
# run this script against a scratch repo whose go.mod pins nothing (host
# default), while the seeded host binary was built under the repo toolchain.
plugin_gotoolchain() {
	local ver
	ver="$(env -u GOROOT go version "$1" 2>/dev/null | sed 's/.*: //')"
	[[ "${ver}" =~ ^go[0-9]+\.[0-9]+(\.[0-9]+)?$ ]] || die "cannot determine the toolchain of ${1} — FIX: reinstall it via ensure_golangci (GOBIN=\${tool_cache_dir} go install ...)"
	printf '%s' "${ver}"
}

plugin_cache_key() {
	local files
	# No 2>/dev/null on the ls and no `|| true`: a source tree that cannot
	# even be listed must fail LOUDLY via the die below, never hash as an
	# empty file list (which would reuse a stale cached plugin) and never
	# die silently to set -e + pipefail mid-substitution.
	files="$(cd "${script_root}" && ls tools/golangci-lint-filelength/*.go tools/golangci-lint-filelength/go.mod tools/golangci-lint-filelength/go.sum tools/golangci-lint-eshu/*.go tools/golangci-lint-eshu/*.txt tools/golangci-lint-eshu/go.mod tools/golangci-lint-eshu/go.sum | LC_ALL=C sort)" \
		|| die "cannot list plugin sources under ${script_root}/tools — FIX: run the precommit-go.sh from the checkout that owns scripts/ and tools/ (a copied script in a scratch repo cannot build its plugins)"
	{ printf '%s\n%s\n' "${golangci_version}" "${plugin_toolchain}"
		printf '%s\n' "${files}" | while IFS= read -r f; do [[ -n "${f}" ]] && cat "${script_root}/${f}"; done
	} | if command -v sha256sum >/dev/null 2>&1; then sha256sum; else shasum -a 256; fi | cut -c1-16
}

build_plugin() {
	local mod_dir="$1" out="$2"
	( cd "${script_root}/${mod_dir}" && CGO_ENABLED=1 GOTOOLCHAIN="${plugin_toolchain}" env -u GOROOT go build -buildmode=plugin -o "${out}.tmp" . ) \
		|| die "failed to build ${mod_dir} plugin — FIX: cd ${mod_dir} && make build (needs CGO and the pinned golangci-lint x/tools revision; see ${mod_dir}/go.mod)"
	mv "${out}.tmp" "${out}"
}

# ensure_plugins builds the cached .so pair on a key miss and reuses it
# on a hit. $1 is the golangci host binary the plugins must load into;
# it is remembered for custom_config's re-entry, which runs after the lint
# arms already ensured the plugins once. Prints nothing; progress goes to
# stderr via note().
ensure_plugins() {
	if [[ $# -gt 0 ]]; then
		plugin_host_bin="$1"
	fi
	[[ -n "${plugin_host_bin:-}" ]] || die "ensure_plugins needs the golangci host binary path — FIX: call ensure_plugins \"\${bin}\" after ensure_golangci"
	[[ -n "${plugin_key:-}" && -n "${plugin_dir:-}" ]] && return 0
	plugin_toolchain="$(plugin_gotoolchain "${plugin_host_bin}")"
	plugin_key="$(plugin_cache_key)"
	plugin_dir="${tool_cache_dir}/plugins-${plugin_key}"
	if [[ -f "${plugin_dir}/filelength.so" && -f "${plugin_dir}/eshu.so" ]]; then
		note "custom plugin cache hit (${plugin_key})"
		return 0
	fi
	note "custom plugin cache miss (${plugin_key}) — building filelength + eshu plugins with ${plugin_toolchain} (one-time per plugin source change)"
	mkdir -p "${plugin_dir}"
	build_plugin tools/golangci-lint-filelength "${plugin_dir}/filelength.so"
	build_plugin tools/golangci-lint-eshu "${plugin_dir}/eshu.so"
}

# custom_config writes the worktree-local golangci config copy with the
# custom plugin paths rewritten to the cached .so artifacts and prints
# its path. Everything else is byte-identical to go/.golangci.yml, so
# the analyzer set matches CI exactly.
custom_config() {
	ensure_plugins "${plugin_host_bin:-}"
	local out="${worktree_cache_dir}/golangci-custom.yml"
	sed -e "s|path: ../tools/golangci-lint-filelength/filelength.so|path: ${plugin_dir}/filelength.so|" \
		-e "s|path: ../tools/golangci-lint-eshu/eshu.so|path: ${plugin_dir}/eshu.so|" \
		"${go_dir}/.golangci.yml" > "${out}"
	printf '%s' "${out}"
}

# resolve_golangci_bin prints the pinned golangci-lint path so scripts never
# hard-code the version. Prefers a PATH binary when both its version and Go
# build match the repo pin (CI pre-installs golangci-lint onto PATH);
# otherwise falls back to ensure_golangci in the shared precommit cache.
resolve_golangci_bin() {
	local path_bin
	path_bin="$(command -v golangci-lint 2>/dev/null || true)"
	if [[ -n "${path_bin}" && -n "${GOTOOLCHAIN:-}" ]] && \
		[[ "$("${path_bin}" version --short 2>/dev/null || true)" == "${golangci_version#v}" ]] && \
		[[ "$(env -u GOROOT go version "${path_bin}" 2>/dev/null | sed 's/.*: //')" == "${GOTOOLCHAIN}" ]]; then
		printf '%s\n' "${path_bin}"
	else
		printf '%s\n' "$(ensure_golangci)"
	fi
}
