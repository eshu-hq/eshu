#!/usr/bin/env bash
# Offline test suite for scripts/install.sh (no network, no Go build).
set -euo pipefail

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
install_script="${script_dir}/install.sh"

work_dir="$(mktemp -d)"
trap 'rm -rf "${work_dir}"' EXIT

fail() {
  printf 'FAIL: %s\n' "$*" >&2
  exit 1
}

sha256_of() {
  local path="$1"
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "${path}" | awk '{ print tolower($1) }'
  elif command -v shasum >/dev/null 2>&1; then
    shasum -a 256 "${path}" | awk '{ print tolower($1) }'
  else
    fail "need sha256sum or shasum to build test fixtures"
  fi
}

assert_no_installed_binary() {
  local dir="$1"
  if [[ -e "${dir}/eshu" ]]; then
    fail "unexpected installed binary at ${dir}/eshu"
  fi
  if compgen -G "${dir}/.eshu.tmp.*" >/dev/null; then
    fail "leftover staged temp binary in ${dir}"
  fi
}

# Build valid offline fixture release with all 4 release targets.
valid_dir="${work_dir}/release-valid"
mkdir -p "${valid_dir}"
assets=(
  eshu-linux-x86_64
  eshu-linux-arm64
  eshu-macos-arm64
  eshu-macos-x86_64
)
: >"${valid_dir}/SHA256SUMS"
for asset in "${assets[@]}"; do
  cat >"${valid_dir}/${asset}" <<EOF
#!/bin/sh
printf 'eshu-fixture:%s\n' '${asset}'
EOF
  sum="$(sha256_of "${valid_dir}/${asset}")"
  printf '%s  %s\n' "${sum}" "${asset}" >>"${valid_dir}/SHA256SUMS"
done

# 1. Valid binary + matching SHA256SUMS across all 4 OS/arch pairs.
check_valid_target() {
  local os="$1"
  local arch="$2"
  local expected_asset="$3"
  local dest="${work_dir}/install-${expected_asset}"
  local out_file="${work_dir}/out-${expected_asset}.txt"

  if ! ESHU_OS="${os}" \
    ESHU_ARCH="${arch}" \
    ESHU_INSTALL_DIR="${dest}" \
    ESHU_RELEASE_BASE_URL="file://${valid_dir}" \
    sh "${install_script}" >"${out_file}" 2>&1; then
    cat "${out_file}" >&2
    fail "valid install failed for ${os}/${arch}"
  fi

  [[ -x "${dest}/eshu" ]] || fail "installed binary is not executable for ${expected_asset}"
  got="$("${dest}/eshu")"
  [[ "${got}" == "eshu-fixture:${expected_asset}" ]] || fail "unexpected binary output '${got}' for ${expected_asset}"
  if ! awk '/install-local-binaries\.sh/ { found=1 } END { exit !found }' "${out_file}"; then
    fail "missing local-service mode note in output for ${expected_asset}"
  fi
  if ! awk -v d="${dest}" 'index($0, d) > 0 && /PATH/ { found=1 } END { exit !found }' "${out_file}"; then
    fail "missing PATH guidance in output for ${expected_asset}"
  fi
}

check_valid_target Linux x86_64 eshu-linux-x86_64
check_valid_target Linux aarch64 eshu-linux-arm64
check_valid_target Darwin arm64 eshu-macos-arm64
check_valid_target Darwin x86_64 eshu-macos-x86_64

# 2. Tampered binary (checksum mismatch) must fail closed and leave target absent.
tampered_dir="${work_dir}/release-tampered"
cp -R "${valid_dir}" "${tampered_dir}"
printf '#!/bin/sh\necho tampered\n' >"${tampered_dir}/eshu-linux-x86_64"
tampered_dest="${work_dir}/install-tampered"
tampered_err="${work_dir}/err-tampered.txt"
if ESHU_OS=Linux \
  ESHU_ARCH=x86_64 \
  ESHU_INSTALL_DIR="${tampered_dest}" \
  ESHU_RELEASE_BASE_URL="file://${tampered_dir}" \
  sh "${install_script}" >"${tampered_err}" 2>&1; then
  fail "expected checksum mismatch to fail"
fi
if ! awk '/SHA256 mismatch/ { found=1 } END { exit !found }' "${tampered_err}"; then
  cat "${tampered_err}" >&2
  fail "expected SHA256 mismatch message"
fi
assert_no_installed_binary "${tampered_dest}"

# 3. Missing asset entry in SHA256SUMS must fail closed and leave target absent.
missing_sum_dir="${work_dir}/release-missing-sum"
cp -R "${valid_dir}" "${missing_sum_dir}"
awk '$2 != "eshu-macos-arm64"' "${valid_dir}/SHA256SUMS" >"${missing_sum_dir}/SHA256SUMS"
missing_dest="${work_dir}/install-missing-sum"
missing_err="${work_dir}/err-missing-sum.txt"
if ESHU_OS=Darwin \
  ESHU_ARCH=arm64 \
  ESHU_INSTALL_DIR="${missing_dest}" \
  ESHU_RELEASE_BASE_URL="file://${missing_sum_dir}" \
  sh "${install_script}" >"${missing_err}" 2>&1; then
  fail "expected missing SHA256SUMS entry to fail"
fi
if ! awk '/missing or invalid in SHA256SUMS/ { found=1 } END { exit !found }' "${missing_err}"; then
  cat "${missing_err}" >&2
  fail "expected missing SHA256SUMS message"
fi
assert_no_installed_binary "${missing_dest}"

# 4. Unsupported OS and unsupported arch must fail closed with clear errors.
bad_os_dest="${work_dir}/install-bad-os"
bad_os_err="${work_dir}/err-bad-os.txt"
if ESHU_OS=freebsd \
  ESHU_ARCH=x86_64 \
  ESHU_INSTALL_DIR="${bad_os_dest}" \
  ESHU_RELEASE_BASE_URL="file://${valid_dir}" \
  sh "${install_script}" >"${bad_os_err}" 2>&1; then
  fail "expected unsupported OS to fail"
fi
if ! awk '/unsupported OS/ { found=1 } END { exit !found }' "${bad_os_err}"; then
  cat "${bad_os_err}" >&2
  fail "expected unsupported OS message"
fi
assert_no_installed_binary "${bad_os_dest}"

bad_arch_dest="${work_dir}/install-bad-arch"
bad_arch_err="${work_dir}/err-bad-arch.txt"
if ESHU_OS=Linux \
  ESHU_ARCH=riscv64 \
  ESHU_INSTALL_DIR="${bad_arch_dest}" \
  ESHU_RELEASE_BASE_URL="file://${valid_dir}" \
  sh "${install_script}" >"${bad_arch_err}" 2>&1; then
  fail "expected unsupported architecture to fail"
fi
if ! awk '/unsupported architecture/ { found=1 } END { exit !found }' "${bad_arch_err}"; then
  cat "${bad_arch_err}" >&2
  fail "expected unsupported architecture message"
fi
assert_no_installed_binary "${bad_arch_dest}"

printf 'PASS: scripts/test-install-sh.sh (valid 4-target matrix, tampered binary, missing SHA256SUMS entry, unsupported OS/arch)\n'
