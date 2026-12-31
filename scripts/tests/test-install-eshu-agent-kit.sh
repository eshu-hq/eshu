#!/usr/bin/env bash
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
#
# Hermetic tests for scripts/ci/install-eshu-agent-kit.sh:
# - default ESHU_AGENT_KIT_REF is a pinned 40-hex commit SHA and .agent-kit-version is vX.Y.Z
# - GREEN: matching kit VERSION installs all four kit modes cleanly
# - RED: mismatched kit VERSION fails closed loudly with a version mismatch error
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
script="${repo_root}/scripts/ci/install-eshu-agent-kit.sh"

passed=0
failed=0
ok() {
	printf 'ok - %s\n' "$1"
	passed=$((passed + 1))
}
no() {
	printf 'not ok - %s\n' "$1" >&2
	failed=$((failed + 1))
}

work="$(mktemp -d)"
trap 'rm -rf "${work}"' EXIT

if bash -n "${script}"; then
	ok "install-eshu-agent-kit.sh parses cleanly"
else
	no "install-eshu-agent-kit.sh parses cleanly"
fi

pinned_ver="$(tr -d '[:space:]' <"${repo_root}/.agent-kit-version")"
if [[ "${pinned_ver}" =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
	ok ".agent-kit-version pins a SemVer tag (${pinned_ver})"
else
	no ".agent-kit-version pins a SemVer tag (got '${pinned_ver}')"
fi

pinned_sha="$(sed -nE 's/^readonly ESHU_AGENT_KIT_REF="\$\{ESHU_AGENT_KIT_REF:-([0-9a-f]{40})\}"$/\1/p' "${script}")"
if [[ "${pinned_sha}" =~ ^[0-9a-f]{40}$ ]]; then
	ok "ESHU_AGENT_KIT_REF defaults to an immutable 40-hex commit SHA"
else
	no "ESHU_AGENT_KIT_REF defaults to an immutable 40-hex commit SHA"
fi

make_kit_tarball() {
	local ver="$1" out="$2"
	local stage="${work}/stage-${ver}"
	rm -rf "${stage}"
	mkdir -p "${stage}/kit-root/templates/repo-overlay"
	printf '%s\n' "${ver}" >"${stage}/kit-root/VERSION"
	: >"${stage}/kit-root/templates/repo-overlay/eshu-aliases.tsv"
	cat <<'SH' >"${stage}/kit-root/install.sh"
#!/usr/bin/env bash
set -euo pipefail
printf '%s\n' "$*" >>"${FAKE_INSTALL_LOG}"
SH
	chmod +x "${stage}/kit-root/install.sh"
	tar -czf "${out}" -C "${stage}" kit-root
}

fake_bin="${work}/bin"
mkdir -p "${fake_bin}"
cat <<'SH' >"${fake_bin}/curl"
#!/usr/bin/env bash
set -euo pipefail
out=""
while [ "$#" -gt 0 ]; do
	if [ "$1" = "-o" ]; then
		out="$2"
		shift 2
		continue
	fi
	shift
done
cp "${FAKE_KIT_TARBALL}" "${out}"
SH
chmod +x "${fake_bin}/curl"

# GREEN: tarball VERSION matches .agent-kit-version -> installs all 4 modes.
green_tgz="${work}/kit-green.tar.gz"
make_kit_tarball "${pinned_ver}" "${green_tgz}"
green_target="${work}/target-green"
mkdir -p "${green_target}"
green_log="${work}/install-green.log"
: >"${green_log}"
if PATH="${fake_bin}:${PATH}" FAKE_KIT_TARBALL="${green_tgz}" FAKE_INSTALL_LOG="${green_log}" \
	bash "${script}" "${green_target}" >/dev/null 2>&1; then
	ok "GREEN: matching VERSION (${pinned_ver}) installs cleanly"
else
	no "GREEN: matching VERSION (${pinned_ver}) installs cleanly"
fi
if [ "$(wc -l <"${green_log}" | tr -d '[:space:]')" = "4" ]; then
	ok "GREEN: invokes kit install.sh for all 4 modes (--repo/--aliases, --agents, --hooks, --rules)"
else
	no "GREEN: expected 4 install.sh calls, got $(wc -l <"${green_log}" | tr -d '[:space:]')"
fi

# RED: tarball VERSION disagrees with .agent-kit-version -> fails closed loudly.
red_tgz="${work}/kit-red.tar.gz"
make_kit_tarball "v9.9.9" "${red_tgz}"
red_target="${work}/target-red"
mkdir -p "${red_target}"
red_log="${work}/install-red.log"
: >"${red_log}"
red_out=""
set +e
red_out="$(PATH="${fake_bin}:${PATH}" FAKE_KIT_TARBALL="${red_tgz}" FAKE_INSTALL_LOG="${red_log}" \
	bash "${script}" "${red_target}" 2>&1)"
red_rc=$?
set -e
if [ "${red_rc}" -ne 0 ] && printf '%s' "${red_out}" | rg -q 'version mismatch'; then
	ok "RED: mismatched VERSION fails closed with version mismatch error"
else
	no "RED: mismatched VERSION should fail with version mismatch (rc=${red_rc}, out=${red_out})"
fi
if [ ! -s "${red_log}" ]; then
	ok "RED: mismatched VERSION never runs kit install.sh"
else
	no "RED: mismatched VERSION ran install.sh unexpectedly"
fi

printf '\ninstall-eshu-agent-kit: %s passed, %s failed\n' "${passed}" "${failed}"
[ "${failed}" -eq 0 ]
