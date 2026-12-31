#!/usr/bin/env bash
# Contract tests for the SHARD_MODULE routing in scripts/ci/run-go-race-shard.sh:
# each full-mode job runs exactly one module, SHARD_TOTAL is that module's own
# total, and a missing or unknown module fails closed. Uses a stub `go` binary.
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
runner="${repo_root}/scripts/ci/run-go-race-shard.sh"

pass=0
fail=0
ok() {
	printf 'ok - %s\n' "$1"
	pass=$((pass + 1))
}
bad() {
	printf 'NOT OK - %s\n' "$1" >&2
	fail=$((fail + 1))
}

tmp="$(mktemp -d)"
trap 'rm -rf "${tmp}"' EXIT

fake_repo="${tmp}/repo"
log_file="${tmp}/go-args.log"
weights_stub="${tmp}/weights.tsv"
printf './pkg1\t100.00\n' >"${weights_stub}"

# 14a. Module routing: SHARD_MODULE picks the module and SHARD_TOTAL is the
# module's own total, so main shards never run go/tools and vice versa.
mkdir -p "${fake_repo}/go/tools"
printf 'module example/tools\n' >"${fake_repo}/go/tools/go.mod"
mod_bin="${tmp}/mod-bin"
mkdir -p "${mod_bin}"
cat >"${mod_bin}/go" <<'STUB'
#!/usr/bin/env bash
if [[ "${1:-}" == "list" ]]; then
	printf './pkg1\n./pkg2\n./pkg3\n./pkg4\n'
	exit 0
fi
printf '%s %s\n' "$(basename "${PWD}")" "$*" >>"${GO_LOG_FILE}"
STUB
chmod +x "${mod_bin}/go"
run_module_shard() {
	(
		cd "${fake_repo}/go"
		env PATH="${mod_bin}:${PATH}" GO_LOG_FILE="${log_file}" GO_RACE_WEIGHTS_FILE="${weights_stub}" \
			GITHUB_EVENT_NAME=push GO_RACE_SCOPE=full "$@" \
			bash "${runner}" >/dev/null 2>&1
	)
}
: >"${log_file}"
run_module_shard SHARD_INDEX=1 SHARD_TOTAL=2 SHARD_MODULE=tools
run_module_shard SHARD_INDEX=1 SHARD_TOTAL=2 SHARD_MODULE=main
if [[ "$(sed -n '1p' "${log_file}")" == 'tools test -count=1 -race -timeout 900s -p 2 ./pkg1' &&
	"$(sed -n '2p' "${log_file}")" == 'go test -count=1 -race -timeout 900s -p 2 ./pkg1' &&
	"$(wc -l <"${log_file}" | tr -d ' ')" -eq 2 ]]; then
	ok "run-go-race-shard.sh runs SHARD_MODULE=tools from go/tools and main from go/, one module per job"
else
	bad "run-go-race-shard.sh module routing unexpected: $(cat "${log_file}")"
fi
for bad_module in "" bogus changed; do
	: >"${log_file}"
	if run_module_shard SHARD_INDEX=1 SHARD_TOTAL=2 "SHARD_MODULE=${bad_module}" || [[ -s "${log_file}" ]]; then
		bad "run-go-race-shard.sh must fail closed in full mode on SHARD_MODULE='${bad_module}'"
	else
		ok "run-go-race-shard.sh fails closed in full mode on SHARD_MODULE='${bad_module}'"
	fi
done
: >"${log_file}"
if run_module_shard SHARD_INDEX=1 SHARD_TOTAL=2 || [[ -s "${log_file}" ]]; then
	bad "run-go-race-shard.sh must fail closed in full mode when SHARD_MODULE is unset"
else
	ok "run-go-race-shard.sh fails closed in full mode when SHARD_MODULE is unset"
fi

printf '\n%d passed, %d failed\n' "${pass}" "${fail}"
[[ "${fail}" -eq 0 ]]
