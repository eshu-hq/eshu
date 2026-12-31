#!/usr/bin/env bash
#
# test-ci-install-apt-packages-fixtures.sh -- fixture and assertion helpers
# for scripts/tests/test-ci-install-apt-packages.sh. Split out to keep that mirror
# under the repo's 500-line file cap (the same split shape as
# scripts/lib/golden-corpus-fixtures.sh and
# scripts/lib/telemetry-coverage-row-check.sh).
#
# Sourced by scripts/tests/test-ci-install-apt-packages.sh; not meant to run
# standalone. Expects `set -euo pipefail` to already be active and provides:
# tmp_root (plus its EXIT trap), the PASS/FAIL counters, record_pass,
# record_fail, sha256_of, build_ripgrep_fixture, eight generic assertion
# wrappers (assert_exit_zero, assert_exit_nonzero, assert_path_absent,
# assert_path_present, assert_output_has, assert_output_lacks,
# assert_output_has_all, assert_output_lacks_any) that collapse the case
# functions' most repeated if/record_pass/else/record_fail shapes to one
# call, and two source-line value parsers (curl_flag_value,
# script_var_default) the transfer-bound case uses to harden its curl-flag
# assertion past mere presence. Each assertion wrapper takes the
# already-computed condition input (an exit status already captured via
# `cmd || rc=$?`, a path, or an output file) plus the caller's exact pass and
# fail message text -- it changes no assertion, only how many lines it takes
# to state one. All consumed by the case functions the caller defines after
# sourcing this file.
#
# Registered as a trigger of the ci-install-apt-packages gate in
# specs/ci-gates.v1.yaml alongside the mirror itself, so a change confined to
# this file still re-runs the mirror that exercises it.

tmp_root="$(mktemp -d)"
trap 'rm -rf "${tmp_root}"' EXIT

PASS=0
FAIL=0

record_pass() {
	PASS=$((PASS + 1))
	printf 'ok - %s\n' "$1"
}

record_fail() {
	FAIL=$((FAIL + 1))
	printf 'not ok - %s\n' "$1" >&2
}

# The apt mirror runs inside the go-core composite, which test.yml must call.
# Check the owner job as well as the live composite step; a stray script name
# elsewhere in the workflow does not establish CI coverage.
ci_go_core_apt_mirror_wired() {
	local root="$1" workflow="${1}/.github/workflows/test.yml"
	local action="${1}/.github/actions/ci-go-core/action.yml"
	local block
	[ -f "${workflow}" ] && [ -f "${action}" ] || return 1
	# Buffer awk output before rg -q so an early rg exit cannot SIGPIPE awk
	# under set -o pipefail (same flake class as #9123).
	block="$(awk '/^  go-core:/{inside=1; next} inside && /^  [[:alnum:]_-]+:/{exit} inside {print}' "${workflow}")" || return 1
	rg -q '^[[:space:]]+uses: \./\.github/actions/ci-go-core$' <<<"${block}" || return 1
	rg -q '^  using: composite$' "${action}" &&
		rg -q '^      run: bash scripts/tests/test-ci-install-apt-packages\.sh$' "${action}"
}

# Keep the mirror's two ownership links sensitive to actual source removal.
test_mirror_is_wired_into_ci() {
	if ci_go_core_apt_mirror_wired "${repo_root}"; then
		record_pass "ci-wiring: test.yml go-core invokes the composite apt mirror"
	else
		record_fail "ci-wiring: go-core does not invoke the composite apt mirror"
	fi
	assert_output_has "${repo_root}/specs/ci/gates.d" "scripts/tests/test-ci-install-apt-packages.sh" \
		"ci-wiring: ci-gates registry references this mirror" \
		"ci-wiring: ci-gates registry does not reference the apt mirror"

	local fixture="${tmp_root}/apt-mirror-wiring" action workflow
	action="${fixture}/.github/actions/ci-go-core/action.yml"
	workflow="${fixture}/.github/workflows/test.yml"
	mkdir -p "$(dirname "${action}")" "$(dirname "${workflow}")"
	cp "${repo_root}/.github/actions/ci-go-core/action.yml" "${action}"
	cp "${repo_root}/.github/workflows/test.yml" "${workflow}"
	if ! ci_go_core_apt_mirror_wired "${fixture}"; then
		record_fail "ci-wiring: unedited fixture loses composite ownership"
		return
	fi
	record_pass "ci-wiring: unedited composite fixture passes"

	sed '/run: bash scripts\/tests\/test-ci-install-apt-packages\.sh/d' "${action}" >"${action}.mutant"
	if ! cmp -s "${action}" "${action}.mutant"; then
		mv "${action}.mutant" "${action}"
		if ci_go_core_apt_mirror_wired "${fixture}"; then
			record_fail "ci-wiring: removing the composite apt mirror passed"
		else
			record_pass "ci-wiring: removing the composite apt mirror fails"
		fi
	else
		record_fail "ci-wiring: apt mirror removal seed did not apply"
	fi
	cp "${repo_root}/.github/actions/ci-go-core/action.yml" "${action}"
	sed 's|run: bash scripts/tests/test-ci-install-apt-packages\.sh|# &|' "${action}" >"${action}.mutant"
	if cmp -s "${action}" "${action}.mutant"; then
		record_fail "ci-wiring: commented apt mirror seed did not apply"
	else
		mv "${action}.mutant" "${action}"
		if ci_go_core_apt_mirror_wired "${fixture}"; then
			record_fail "ci-wiring: commented composite apt mirror passed"
		else
			record_pass "ci-wiring: commented composite apt mirror fails"
		fi
	fi
	cp "${repo_root}/.github/actions/ci-go-core/action.yml" "${action}"
	sed 's|uses: \./\.github/actions/ci-go-core|uses: ./\.github/actions/other|' "${workflow}" >"${workflow}.mutant"
	if cmp -s "${workflow}" "${workflow}.mutant"; then
		record_fail "ci-wiring: disconnected owner seed did not apply"
	else
		mv "${workflow}.mutant" "${workflow}"
		if ci_go_core_apt_mirror_wired "${fixture}"; then
			record_fail "ci-wiring: disconnected go-core owner passed"
		else
			record_pass "ci-wiring: disconnected go-core owner fails"
		fi
	fi

	# Regression proof for the awk|rg -q SIGPIPE race under set -o pipefail:
	# a slow awk that releases 4 KB then pauses must not fail a valid match.
	local slow_dir="${tmp_root}/slow-awk" real_awk
	real_awk="$(command -v awk)"
	mkdir -p "${slow_dir}"
	printf '#!/usr/bin/env bash\n%s "$@" | { dd bs=4096 count=1 iflag=fullblock 2>/dev/null; sleep 0.2; cat; }\n' "${real_awk}" >"${slow_dir}/awk"
	chmod +x "${slow_dir}/awk"
	if PATH="${slow_dir}:${PATH}" ci_go_core_apt_mirror_wired "${repo_root}"; then
		record_pass "ci-wiring: slow awk producer does not SIGPIPE under pipefail"
	else
		record_fail "ci-wiring: slow awk producer failed valid go-core wiring check"
	fi
}

# sha256_of prints the sha256 of $1 as a bare lowercase hex digest, using
# whichever of sha256sum/shasum is on PATH -- the same detection order as
# scripts/run-two-team-governance-proof.sh.
sha256_of() {
	local file="$1"
	if command -v sha256sum >/dev/null 2>&1; then
		sha256sum "${file}" | awk '{print $1}'
	elif command -v shasum >/dev/null 2>&1; then
		shasum -a 256 "${file}" | awk '{print $1}'
	else
		echo "test-ci-install-apt-packages: neither sha256sum nor shasum is available" >&2
		exit 1
	fi
}

# build_ripgrep_fixture writes a fake ripgrep release tarball at
# "${1}/ripgrep.tar.gz" containing a single "<versioned-dir>/rg" member with
# placeholder bytes (never executed -- the pinned binary targets
# linux-x86_64-musl and these tests run on the macOS/arm64 dev machine, so the
# extracted rg is only ever verified by presence and content, not run). Prints
# the fixture's sha256 to stdout.
build_ripgrep_fixture() {
	local dir="$1"
	local stage="${dir}/stage/ripgrep-14.1.1-x86_64-unknown-linux-musl"
	mkdir -p "${stage}"
	printf 'scratch fixture rg binary -- not a real executable\n' >"${stage}/rg"
	local tarball="${dir}/ripgrep.tar.gz"
	tar -czf "${tarball}" -C "${dir}/stage" "ripgrep-14.1.1-x86_64-unknown-linux-musl"
	sha256_of "${tarball}"
}

# Case: anonymous release download rate-limited (curl 403 from the shared
# runner egress IP, #8617), authenticated gh available -> the gh fallback
# installs the same pinned archive, still checksum-verified. The pinned URL
# stays in play (only the sha is pointed at the fixture), curl and gh are
# PATH stubs, uname is stubbed to x86_64 so the arch guard passes on any
# host. Lives in this lib because the mirror file is at its line cap.
test_gh_fallback_installs_after_curl_failure() {
	local case_dir="${tmp_root}/gh-fallback" bin_dir stub_bin sha256 out rc=0
	bin_dir="${case_dir}/dest"
	stub_bin="${case_dir}/stubbin"
	mkdir -p "${case_dir}" "${bin_dir}" "${stub_bin}"
	sha256="$(build_ripgrep_fixture "${case_dir}")"
	printf '#!/usr/bin/env bash\nexit 22\n' >"${stub_bin}/curl"
	printf '#!/usr/bin/env bash\nif [ "${1:-}" = "-m" ]; then echo x86_64; else exec /usr/bin/uname "$@"; fi\n' >"${stub_bin}/uname"
	cat >"${stub_bin}/gh" <<STUB
#!/usr/bin/env bash
echo "\$*" >"${case_dir}/gh-args.log"
out=""
while [ "\$#" -gt 0 ]; do
	if [ "\$1" = "--output" ]; then out="\$2"; fi
	shift
done
cp "${case_dir}/ripgrep.tar.gz" "\${out}"
STUB
	chmod +x "${stub_bin}/curl" "${stub_bin}/gh" "${stub_bin}/uname"
	out="${case_dir}/out.log"
	PATH="${stub_bin}:${PATH}" GH_TOKEN="fake-token" \
		ESHU_CI_APT_FORCE_INSTALL=1 ESHU_CI_APT_NO_SUDO=1 \
		ESHU_CI_APT_BIN_DIR="${bin_dir}" ESHU_CI_APT_RIPGREP_SHA256="${sha256}" \
		ESHU_CI_APT_RIPGREP_DOWNLOAD_ATTEMPTS=1 ESHU_CI_APT_RIPGREP_DOWNLOAD_RETRY_DELAY=0 \
		"${helper}" ripgrep >"${out}" 2>&1 || rc=$?
	assert_exit_zero "${rc}" "gh-fallback: exits 0 via gh after curl 403" \
		"gh-fallback: exited nonzero. output:
$(cat "${out}")"
	assert_path_present "${bin_dir}/rg" \
		"gh-fallback: rg installed from the gh-downloaded archive" \
		"gh-fallback: ${bin_dir}/rg missing. output:
$(cat "${out}")"
	assert_output_has "${out}" "gh release download" \
		"gh-fallback: output names the fallback" \
		"gh-fallback: fallback not named. output:
$(cat "${out}")"
	# The stub accepts any argv, so pin what production must ask gh for:
	# a wrong repo, tag, or asset here would pass every assertion above
	# while the real fallback downloads nothing (#8617 step 2, F2).
	assert_output_has_all "${case_dir}/gh-args.log" \
		"release download 15.2.0" "BurntSushi/ripgrep" "ripgrep-15.2.0-x86_64-unknown-linux-musl.tar.gz" \
		"gh-fallback: gh was asked for the pinned repo, tag, and asset" \
		"gh-fallback: gh argv does not name the pinned release. argv:
$(cat "${case_dir}/gh-args.log" 2>/dev/null)"

	# Same setup, no token: gh must NOT be invoked and the failure stays loud.
	rm -f "${bin_dir}/rg" "${case_dir}/gh-args.log"
	rc=0
	PATH="${stub_bin}:${PATH}" GH_TOKEN= GITHUB_TOKEN= \
		ESHU_CI_APT_FORCE_INSTALL=1 ESHU_CI_APT_NO_SUDO=1 \
		ESHU_CI_APT_BIN_DIR="${bin_dir}" ESHU_CI_APT_RIPGREP_SHA256="${sha256}" \
		ESHU_CI_APT_RIPGREP_DOWNLOAD_ATTEMPTS=1 ESHU_CI_APT_RIPGREP_DOWNLOAD_RETRY_DELAY=0 \
		"${helper}" ripgrep >"${out}" 2>&1 || rc=$?
	assert_exit_nonzero "${rc}" "gh-fallback: no token still fails loudly (rc=${rc})" \
		"gh-fallback: exited 0 without a token. output:
$(cat "${out}")"
	assert_path_absent "${case_dir}/gh-args.log" \
		"gh-fallback: gh not invoked without a token" \
		"gh-fallback: gh was invoked without a token"
}

# assert_exit_zero records pass/fail for an exit status already captured in
# $1 (via `cmd || rc=$?`) -- pass iff it is exactly 0. $3 is used verbatim as
# the fail message, so callers append any $(cat "${out}") themselves.
assert_exit_zero() {
	local rc="$1" pass_msg="$2" fail_msg="$3"
	if [ "${rc}" -eq 0 ]; then
		record_pass "${pass_msg}"
	else
		record_fail "${fail_msg}"
	fi
}

# assert_exit_nonzero is assert_exit_zero's mirror for cases that must fail.
assert_exit_nonzero() {
	local rc="$1" pass_msg="$2" fail_msg="$3"
	if [ "${rc}" -ne 0 ]; then
		record_pass "${pass_msg}"
	else
		record_fail "${fail_msg}"
	fi
}

# assert_path_absent records pass/fail on whether path $1 does NOT exist.
assert_path_absent() {
	local path="$1" pass_msg="$2" fail_msg="$3"
	if [ ! -e "${path}" ]; then
		record_pass "${pass_msg}"
	else
		record_fail "${fail_msg}"
	fi
}

# assert_path_present is assert_path_absent's mirror for cases that must
# create the path.
assert_path_present() {
	local path="$1" pass_msg="$2" fail_msg="$3"
	if [ -e "${path}" ]; then
		record_pass "${pass_msg}"
	else
		record_fail "${fail_msg}"
	fi
}

# assert_output_has records pass/fail on whether the fixed string $2 is
# present in file $1.
assert_output_has() {
	local out="$1" needle="$2" pass_msg="$3" fail_msg="$4"
	if rg -q --fixed-strings "${needle}" "${out}"; then
		record_pass "${pass_msg}"
	else
		record_fail "${fail_msg}"
	fi
}

# assert_output_lacks is assert_output_has's mirror for cases that must NOT
# print the fixed string $2.
assert_output_lacks() {
	local out="$1" needle="$2" pass_msg="$3" fail_msg="$4"
	if rg -q --fixed-strings "${needle}" "${out}"; then
		record_fail "${fail_msg}"
	else
		record_pass "${pass_msg}"
	fi
}

# assert_output_has_all records pass/fail on whether BOTH fixed strings $2
# and $3 are present in file $1.
assert_output_has_all() {
	local out="$1" needle1="$2" needle2="$3" pass_msg="$4" fail_msg="$5"
	if rg -q --fixed-strings "${needle1}" "${out}" &&
		rg -q --fixed-strings "${needle2}" "${out}"; then
		record_pass "${pass_msg}"
	else
		record_fail "${fail_msg}"
	fi
}

# assert_output_lacks_any records pass/fail on whether NEITHER fixed string
# $2 nor $3 is present in file $1.
assert_output_lacks_any() {
	local out="$1" needle1="$2" needle2="$3" pass_msg="$4" fail_msg="$5"
	if rg -q --fixed-strings "${needle1}" "${out}" ||
		rg -q --fixed-strings "${needle2}" "${out}"; then
		record_fail "${fail_msg}"
	else
		record_pass "${pass_msg}"
	fi
}

# curl_flag_value prints curl flag $2's bare integer argument found on source
# line $1 (e.g. "--speed-limit 1024"), or 0 if the flag is absent or its
# argument is not a literal integer (a variable reference like "${max_time}"
# does not match, by design -- see script_var_default for that case).
curl_flag_value() {
	local line="$1" flag="$2"
	if [[ "${line}" =~ ${flag}[[:space:]]+([0-9]+) ]]; then
		printf '%s\n' "${BASH_REMATCH[1]}"
	else
		printf '0\n'
	fi
}

# script_var_default prints the fallback integer in a "${VAR:-N}" default
# expansion on the first line of file $1 matching fixed string $2, or 0 if no
# line matches or it carries no such default. Used to resolve a curl flag
# whose source-level value is a variable reference, not a literal.
script_var_default() {
	local file="$1" needle="$2" line
	line="$(rg -m1 -- "${needle}" "${file}")"
	if [[ "${line}" =~ :-([0-9]+)\} ]]; then
		printf '%s\n' "${BASH_REMATCH[1]}"
	else
		printf '0\n'
	fi
}
