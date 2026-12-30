#!/usr/bin/env bash
# Hermetic self-test for scripts/dev/bootstrap-hooks.sh (#13612).
set -euo pipefail

script_dir="$(cd "$(dirname "$0")" && pwd)"
repo_root="$(cd "${script_dir}/../.." && pwd)"
target="${repo_root}/scripts/dev/bootstrap-hooks.sh"

fail() {
	printf 'test-bootstrap-hooks: FAIL: %s\n' "$*" >&2
	exit 1
}

bash -n "${target}" || fail "syntax check failed"

# Header workflow pointer stays live.
rg -qF -- '.github/workflows/contracts.yml' "${target}" \
	|| fail "header must reference .github/workflows/contracts.yml"
[[ -f "${repo_root}/.github/workflows/contracts.yml" ]] \
	|| fail ".github/workflows/contracts.yml is missing"

scratch="$(mktemp -d)"
trap 'rm -rf "${scratch}"' EXIT

# Missing pre-commit binary fails closed with an install hint.
empty_bin="${scratch}/empty-bin"
mkdir -p "${empty_bin}"
ln -s "$(command -v dirname)" "${empty_bin}/dirname"
set +e
missing_out="$(PATH="${empty_bin}" /bin/bash "${target}" 2>&1)"
missing_rc=$?
set -e
[[ "${missing_rc}" -eq 1 ]] || fail "expected exit 1 without pre-commit, got ${missing_rc}"
printf '%s\n' "${missing_out}" | rg -qF -- 'pre-commit is not installed' \
	|| fail "missing pre-commit message absent: ${missing_out}"

# Stub pre-commit records the three expected install invocations.
fake_bin="${scratch}/fake-bin"
mkdir -p "${fake_bin}"
log="${scratch}/pre-commit.log"
cat >"${fake_bin}/pre-commit" <<EOF
#!/usr/bin/env bash
printf '%s\n' "\$*" >>"${log}"
EOF
chmod +x "${fake_bin}/pre-commit"

PATH="${fake_bin}:${PATH}" bash "${target}" >/dev/null \
	|| fail "expected exit 0 with stub pre-commit"

expected="$(printf '%s\n' \
	'install --install-hooks' \
	'install --hook-type pre-push' \
	'install --hook-type commit-msg')"
actual="$(cat "${log}")"
[[ "${actual}" == "${expected}" ]] \
	|| fail "unexpected pre-commit invocations: ${actual}"

printf 'test-bootstrap-hooks: PASS\n'
