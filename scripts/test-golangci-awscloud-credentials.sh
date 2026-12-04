#!/usr/bin/env bash
# Seeded RED/GREEN proof for the depguard rule awscloud-service-no-credentials
# in go/.golangci.yml (#12036).
#
# The RED cases plant a violation in a scratch copy of the Go module's
# go.mod/go.sum, at the same relative path the rule's file glob names, so the
# real tree is never written. The GREEN case lints the real packages the rule
# covers. Run from anywhere; needs golangci-lint and the Go module cache (or
# network access).
#
# Usage: test-golangci-awscloud-credentials.sh [--skip-tree]
#   --skip-tree  skip the GREEN run over the real packages (the slow half).
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
go_dir="${repo_root}/go"
skip_tree=0
[ "${1:-}" = "--skip-tree" ] && skip_tree=1

command -v golangci-lint >/dev/null 2>&1 || {
  printf 'test-golangci-awscloud-credentials: golangci-lint not found\n' >&2
  exit 2
}

tmp_root="$(mktemp -d)"
trap 'rm -rf "${tmp_root}" 2>/dev/null || true' EXIT
export GIT_TRACE2_EVENT=0 GIT_TRACE2_PERF=0 GOFLAGS=-mod=mod
unset GOROOT

fail() {
  printf 'test-golangci-awscloud-credentials: %s\n' "$*" >&2
  exit 1
}

# --enable-only below runs depguard even if the config stopped enabling it, so
# check that the normal lint run still does.
awk '/^linters:/ { in_l = 1; next } /^[^ #]/ { in_l = 0 }
  in_l && /^  [a-z]+:/ { in_e = ($1 == "enable:") }
  in_l && in_e && /^    - depguard$/ { found = 1 }
  END { exit !found }' "${go_dir}/.golangci.yml" ||
  fail "depguard is not in linters.enable in go/.golangci.yml"

# The custom filelength plugin needs an exact toolchain match and plays no
# part in these rules, so lint with a copy that drops it (the same strip
# scripts/dev/precommit-go.sh applies).
config="${tmp_root}/golangci.yml"
awk '
  $0 ~ /^[[:space:]]*- filelength[[:space:]]*$/ { next }
  /^    custom:/ { skip = 1; next }
  skip == 1 { if ($0 ~ /^    [A-Za-z]/) { skip = 0 } else { next } }
  { print }
' "${go_dir}/.golangci.yml" >"${config}"

# seed_module copies go.mod/go.sum into a scratch module and writes one Go file
# at a module-relative path. It prints the module dir.
seed_module() {
  local name="$1" rel="$2" body="$3"
  local dir="${tmp_root}/${name}/go"
  mkdir -p "${dir}/${rel}"
  cp "${go_dir}/go.mod" "${go_dir}/go.sum" "${dir}/"
  printf '%s\n' "${body}" >"${dir}/${rel}/seed.go"
  printf '%s\n' "${dir}"
}

lint() {
  local dir="$1" pkg="$2" out="$3"
  (cd "${dir}" && golangci-lint run --config "${config}" --enable-only depguard \
    --issues-exit-code 1 "${pkg}") >"${out}" 2>&1
}

# --- seeded cases ----------------------------------------------------------
svc="internal/collector/awscloud/service/seedsvc"
for import in config credentials credentials/stscreds service/sts; do
  name="cred-$(printf '%s' "${import}" | tr '/' '-')"
  dir="$(seed_module "${name}" "${svc}" "package seedsvc

import _ \"github.com/aws/aws-sdk-go-v2/${import}\"")"
  out="${tmp_root}/${name}.out"
  if lint "${dir}" "./${svc}/..." "${out}"; then
    cat "${out}" >&2
    fail "RED: importing aws-sdk-go-v2/${import} under service/ was not reported"
  fi
  rg --fixed-strings --quiet 'awscloud-service-no-credentials' "${out}" ||
    { cat "${out}" >&2; fail "RED: ${import} failed for a reason other than the rule"; }
done

# Control: the same seed outside service/ is not this rule's business.
dir="$(seed_module outside internal/collector/awscloud/awsruntime/seedrt "package seedrt

import _ \"github.com/aws/aws-sdk-go-v2/service/sts\"")"
lint "${dir}" ./internal/collector/awscloud/awsruntime/seedrt/... "${tmp_root}/outside.out" ||
  { cat "${tmp_root}/outside.out" >&2; fail "GREEN: the rule fired outside service/"; }

# Control: an allowed import under service/ passes.
dir="$(seed_module allowed "${svc}" "package seedsvc

import _ \"github.com/aws/aws-sdk-go-v2/aws\"")"
lint "${dir}" "./${svc}/..." "${tmp_root}/allowed.out" ||
  { cat "${tmp_root}/allowed.out" >&2; fail "GREEN: an allowed import was reported"; }

if [ "${skip_tree}" -eq 0 ]; then
  (cd "${go_dir}" && env -u GOFLAGS golangci-lint run --config "${config}" \
    --enable-only depguard ./internal/collector/awscloud/service/...) \
    >"${tmp_root}/tree.out" 2>&1 ||
    { cat "${tmp_root}/tree.out" >&2; fail "GREEN: the real service/ tree violates a rule"; }
fi

printf 'awscloud-service-no-credentials: seeded RED and GREEN cases passed\n'
