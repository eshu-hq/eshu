#!/usr/bin/env bash
# govulncheck arm for scripts/dev/precommit-go.sh (sourced, never executed directly).

# shellcheck disable=SC2154
run_govulncheck() {
	# Whole-module govulncheck against the Go vulnerability database,
	# mirroring security-scan.yml. `-scan package` (not the default symbol
	# mode) avoids the x/tools SSA panic on Go 1.26 generics. Needs network
	# to fetch the vuln database.
	local bin root
	bin="$(ensure_govulncheck)"
	( cd "${go_dir}" && "${bin}" -scan package ./... ) \
		|| die "govulncheck: vulnerabilities found (see output above)"
	# Nested modules under go/ (go/tools) are invisible to the scan
	# above; scan each from its own root, mirroring security-scan.yml.
	ensure_nested_roots
	for root in ${nested_roots[@]+"${nested_roots[@]}"}; do
		case "${root}" in
			go/*)
				( cd "${repo_root}/${root}" && "${bin}" -scan package ./... ) \
					|| die "govulncheck: vulnerabilities found in ${root} (see output above)"
				;;
		esac
	done
	# A go.mod replace hides its module from the scan above (govulncheck
	# looks advisories up by the replacement path); mirror the CI re-check
	# (#10212). It finds govulncheck on PATH.
	PATH="$(dirname "${bin}"):${PATH}" bash "${script_root}/scripts/ci/govulncheck-replace-recheck.sh" "${go_dir}" \
		|| die "govulncheck: replaced-module re-check failed (see output above)"
	for root in ${nested_roots[@]+"${nested_roots[@]}"}; do
		case "${root}" in
			go/*)
				PATH="$(dirname "${bin}"):${PATH}" bash "${script_root}/scripts/ci/govulncheck-replace-recheck.sh" "${repo_root}/${root}" \
					|| die "govulncheck: replaced-module re-check failed for ${root} (see output above)"
				;;
		esac
	done
}
