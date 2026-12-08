#!/usr/bin/env bash
# Custom golangci-lint plugin build+cache for scripts/dev/precommit-go.sh
# (sourced, never executed directly). #12384: local lint used to strip the
# custom plugins, so pre-push ran fewer analyzers than CI and
# nolintlint.allow-unused had to stay true. Now the lint arms build both
# plugin .so files (filelength + eshu) once per plugin-source change and
# point a worktree-local config copy at the cached artifacts, so local
# runs execute the exact analyzer set CI runs.
#
# Caller provides: repo_root, go_dir, tool_cache_dir, worktree_cache_dir,
# golangci_version, note(), die(). Sets globals: plugin_key, plugin_dir.
#
# Cache key = plugin sources (both tools modules: *.go, *.txt baselines,
# go.mod, go.sum) + pinned golangci-lint version + local go version. The
# golangci analyzer cache is also keyed by it (run_golangci) because
# golangci-lint's own cache does not observe .so contents: a rebuilt
# plugin under an old cache replays stale diagnostics.
# Self-test: scripts/test-golangci-eshu-analyzers.sh (cache hit/miss).

plugin_cache_key() {
	local files
	files="$(cd "${repo_root}" && ls tools/golangci-lint-filelength/*.go tools/golangci-lint-filelength/go.mod tools/golangci-lint-filelength/go.sum tools/golangci-lint-eshu/*.go tools/golangci-lint-eshu/*.txt tools/golangci-lint-eshu/go.mod tools/golangci-lint-eshu/go.sum 2>/dev/null | LC_ALL=C sort)"
	{ printf '%s\n%s\n' "${golangci_version}" "$(env -u GOROOT go version 2>/dev/null)"
		printf '%s\n' "${files}" | while IFS= read -r f; do [[ -n "${f}" ]] && cat "${repo_root}/${f}"; done
	} | if command -v sha256sum >/dev/null 2>&1; then sha256sum; else shasum -a 256; fi | cut -c1-16
}

build_plugin() {
	local mod_dir="$1" out="$2"
	( cd "${repo_root}/${mod_dir}" && CGO_ENABLED=1 env -u GOROOT go build -buildmode=plugin -o "${out}.tmp" . ) \
		|| die "failed to build ${mod_dir} plugin — FIX: cd ${mod_dir} && make build (needs CGO and the pinned golangci-lint x/tools revision; see ${mod_dir}/go.mod)"
	mv "${out}.tmp" "${out}"
}

# ensure_plugins builds the cached .so pair on a key miss and reuses it
# on a hit. Prints nothing; progress goes to stderr via note().
ensure_plugins() {
	[[ -n "${plugin_key:-}" && -n "${plugin_dir:-}" ]] && return 0
	plugin_key="$(plugin_cache_key)"
	plugin_dir="${tool_cache_dir}/plugins-${plugin_key}"
	if [[ -f "${plugin_dir}/filelength.so" && -f "${plugin_dir}/eshu.so" ]]; then
		note "custom plugin cache hit (${plugin_key})"
		return 0
	fi
	note "custom plugin cache miss (${plugin_key}) — building filelength + eshu plugins (one-time per plugin source change)"
	mkdir -p "${plugin_dir}"
	build_plugin tools/golangci-lint-filelength "${plugin_dir}/filelength.so"
	build_plugin tools/golangci-lint-eshu "${plugin_dir}/eshu.so"
}

# custom_config writes the worktree-local golangci config copy with the
# custom plugin paths rewritten to the cached .so artifacts and prints
# its path. Everything else is byte-identical to go/.golangci.yml, so
# the analyzer set matches CI exactly.
custom_config() {
	ensure_plugins
	local out="${worktree_cache_dir}/golangci-custom.yml"
	sed -e "s|path: ../tools/golangci-lint-filelength/filelength.so|path: ${plugin_dir}/filelength.so|" \
		-e "s|path: ../tools/golangci-lint-eshu/eshu.so|path: ${plugin_dir}/eshu.so|" \
		"${go_dir}/.golangci.yml" > "${out}"
	printf '%s' "${out}"
}
