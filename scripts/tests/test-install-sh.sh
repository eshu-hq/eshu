#!/usr/bin/env bash
# Offline test suite for scripts/install.sh (no network, no Go build).
set -euo pipefail

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
install_script="${script_dir}/../install.sh"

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
  if awk '/eshu graph start/ { found=1 } END { exit !found }' "${out_file}"; then
    fail "retired 'eshu graph start' hint appeared in output for ${expected_asset}"
  fi
  if ! awk '/eshu-deploy/ && /eshu local/ { found=1 } END { exit !found }' "${out_file}"; then
    fail "missing updated stack/local guidance in output for ${expected_asset}"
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

# 5. Default $HOME/.local/bin install when ESHU_INSTALL_DIR is unset + TMPDIR cleanup.
default_home="${work_dir}/home-default"
default_tmp="${work_dir}/tmp-default"
mkdir -p "${default_home}" "${default_tmp}"
default_out="${work_dir}/out-default-home.txt"
if ! env -u ESHU_INSTALL_DIR \
  HOME="${default_home}" \
  TMPDIR="${default_tmp}" \
  ESHU_OS=Linux \
  ESHU_ARCH=x86_64 \
  ESHU_RELEASE_BASE_URL="file://${valid_dir}" \
  sh "${install_script}" >"${default_out}" 2>&1; then
  cat "${default_out}" >&2
  fail "default HOME/.local/bin install failed"
fi
[[ -x "${default_home}/.local/bin/eshu" ]] || fail "expected binary at ${default_home}/.local/bin/eshu"
[[ "$("${default_home}/.local/bin/eshu")" == "eshu-fixture:eshu-linux-x86_64" ]] || fail "unexpected default-home binary output"
if [[ -n "$(ls -A "${default_tmp}")" ]]; then
  fail "leftover temp files in ${default_tmp} after successful install"
fi

# 6. Malformed (short-hex) and duplicate SHA256SUMS entries must fail closed + clean TMPDIR.
malformed_dir="${work_dir}/release-malformed"
cp -R "${valid_dir}" "${malformed_dir}"
printf 'deadbeef  eshu-linux-x86_64\n' >"${malformed_dir}/SHA256SUMS"
malformed_dest="${work_dir}/install-malformed"
malformed_tmp="${work_dir}/tmp-malformed"
mkdir -p "${malformed_tmp}"
if TMPDIR="${malformed_tmp}" \
  ESHU_OS=Linux \
  ESHU_ARCH=x86_64 \
  ESHU_INSTALL_DIR="${malformed_dest}" \
  ESHU_RELEASE_BASE_URL="file://${malformed_dir}" \
  sh "${install_script}" >/dev/null 2>&1; then
  fail "expected malformed short-hex SHA256SUMS entry to fail"
fi
assert_no_installed_binary "${malformed_dest}"
if [[ -n "$(ls -A "${malformed_tmp}")" ]]; then
  fail "leftover temp files in ${malformed_tmp} after failed install"
fi

dup_dir="${work_dir}/release-dup"
cp -R "${valid_dir}" "${dup_dir}"
cat "${valid_dir}/SHA256SUMS" >>"${dup_dir}/SHA256SUMS"
dup_dest="${work_dir}/install-dup"
if ESHU_OS=Linux \
  ESHU_ARCH=x86_64 \
  ESHU_INSTALL_DIR="${dup_dest}" \
  ESHU_RELEASE_BASE_URL="file://${dup_dir}" \
  sh "${install_script}" >/dev/null 2>&1; then
  fail "expected duplicate SHA256SUMS entry to fail"
fi
assert_no_installed_binary "${dup_dest}"

# 7. Invalid ESHU_VERSION traversal/punctuation must fail closed before download.
for bad_ver in ".." "." "v1.0.0?foo=bar" "v1.0.0/evil" "v1.0.0#frag"; do
  bad_ver_dest="${work_dir}/install-bad-ver"
  bad_ver_err="${work_dir}/err-bad-ver.txt"
  if env -u ESHU_RELEASE_BASE_URL \
    ESHU_OS=Linux \
    ESHU_ARCH=x86_64 \
    ESHU_VERSION="${bad_ver}" \
    ESHU_INSTALL_DIR="${bad_ver_dest}" \
    sh "${install_script}" >"${bad_ver_err}" 2>&1; then
    fail "expected invalid ESHU_VERSION '${bad_ver}' to fail"
  fi
  if ! awk '/invalid ESHU_VERSION/ { found=1 } END { exit !found }' "${bad_ver_err}"; then
    cat "${bad_ver_err}" >&2
    fail "expected invalid ESHU_VERSION message for '${bad_ver}'"
  fi
  assert_no_installed_binary "${bad_ver_dest}"
done

# 7b. SHA256SUMS.txt fallback works for pinned older eshu-cli releases (e.g. v0.2.1),
#     still rejects tampered binaries, and fails closed if neither checksum file exists.
txt_dir="${work_dir}/release-sums-txt"
mkdir -p "${txt_dir}"
cp "${valid_dir}/eshu-linux-x86_64" "${txt_dir}/eshu-linux-x86_64"
cp "${valid_dir}/SHA256SUMS" "${txt_dir}/SHA256SUMS.txt"
txt_dest="${work_dir}/install-sums-txt"
txt_out="${work_dir}/out-sums-txt.txt"
if ! ESHU_OS=Linux \
  ESHU_ARCH=x86_64 \
  ESHU_INSTALL_DIR="${txt_dest}" \
  ESHU_RELEASE_BASE_URL="file://${txt_dir}" \
  sh "${install_script}" >"${txt_out}" 2>&1; then
  cat "${txt_out}" >&2
  fail "SHA256SUMS.txt fallback install failed"
fi
[[ -x "${txt_dest}/eshu" ]] || fail "expected binary installed via SHA256SUMS.txt fallback"
[[ "$("${txt_dest}/eshu")" == "eshu-fixture:eshu-linux-x86_64" ]] || fail "unexpected binary output via SHA256SUMS.txt fallback"

txt_tampered_dir="${work_dir}/release-sums-txt-tampered"
cp -R "${txt_dir}" "${txt_tampered_dir}"
printf '#!/bin/sh\necho tampered\n' >"${txt_tampered_dir}/eshu-linux-x86_64"
txt_tampered_dest="${work_dir}/install-sums-txt-tampered"
if ESHU_OS=Linux \
  ESHU_ARCH=x86_64 \
  ESHU_INSTALL_DIR="${txt_tampered_dest}" \
  ESHU_RELEASE_BASE_URL="file://${txt_tampered_dir}" \
  sh "${install_script}" >/dev/null 2>&1; then
  fail "expected tampered binary against SHA256SUMS.txt fallback to fail"
fi
assert_no_installed_binary "${txt_tampered_dest}"

no_sums_dir="${work_dir}/release-no-sums"
mkdir -p "${no_sums_dir}"
cp "${valid_dir}/eshu-linux-x86_64" "${no_sums_dir}/eshu-linux-x86_64"
no_sums_dest="${work_dir}/install-no-sums"
no_sums_err="${work_dir}/err-no-sums.txt"
if ESHU_OS=Linux \
  ESHU_ARCH=x86_64 \
  ESHU_INSTALL_DIR="${no_sums_dest}" \
  ESHU_RELEASE_BASE_URL="file://${no_sums_dir}" \
  sh "${install_script}" >"${no_sums_err}" 2>&1; then
  fail "expected missing SHA256SUMS and SHA256SUMS.txt to fail"
fi
if ! awk '/SHA256SUMS/ { found=1 } END { exit !found }' "${no_sums_err}"; then
  cat "${no_sums_err}" >&2
  fail "expected missing checksums error message"
fi
assert_no_installed_binary "${no_sums_dest}"

# 7c. Default repository slug points to eshu-hq/eshu-cli.
if ! awk '/^REPO_SLUG="eshu-hq\/eshu-cli"$/ { found=1 } END { exit !found }' "${install_script}"; then
  fail "scripts/install.sh REPO_SLUG must target eshu-hq/eshu-cli"
fi

# 8. Local binary installer ESHU_MCP_REF and ESHU_API_REF stay in lockstep with the gate host helper.
local_bin_script="${script_dir}/../install-local-binaries.sh"
host_helpers_script="${script_dir}/../lib/common/host-helpers.sh"
bash -n "${local_bin_script}" || fail "scripts/install-local-binaries.sh failed bash -n"
local_mcp_ref="$(sed -n 's/.*ESHU_MCP_REF:=\([^}]*\)}.*/\1/p' "${local_bin_script}" | head -n 1)"
gate_mcp_ref="$(sed -n 's/.*ESHU_MCP_REF:=\([^}]*\)}.*/\1/p' "${host_helpers_script}" | head -n 1)"
[[ -n "${local_mcp_ref}" ]] || fail "missing ESHU_MCP_REF default in scripts/install-local-binaries.sh"
[[ "${local_mcp_ref}" == "${gate_mcp_ref}" ]] || fail "ESHU_MCP_REF drift: install-local-binaries.sh=${local_mcp_ref} vs scripts/lib/common/host-helpers.sh=${gate_mcp_ref}"
local_api_ref="$(sed -n 's/.*ESHU_API_REF:=\([^}]*\)}.*/\1/p' "${local_bin_script}" | head -n 1)"
gate_api_ref="$(sed -n 's/.*ESHU_API_REF:=\([^}]*\)}.*/\1/p' "${host_helpers_script}" | head -n 1)"
[[ -n "${local_api_ref}" ]] || fail "missing ESHU_API_REF default in scripts/install-local-binaries.sh"
[[ "${local_api_ref}" == "${gate_api_ref}" ]] || fail "ESHU_API_REF drift: install-local-binaries.sh=${local_api_ref} vs scripts/lib/common/host-helpers.sh=${gate_api_ref}"

printf 'PASS: scripts/tests/test-install-sh.sh (4-target matrix, default HOME, TMPDIR cleanup, tampered/missing/malformed/duplicate SHA256SUMS, SHA256SUMS.txt fallback, REPO_SLUG, invalid ESHU_VERSION, unsupported OS/arch, ESHU_MCP_REF/ESHU_API_REF lockstep)\n'
