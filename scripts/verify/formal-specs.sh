#!/usr/bin/env bash
# verify-formal-specs.sh - model-check the queue and lease TLA+ specs under
# specs/formal/ with TLC (#12040), and check that each spec keeps its Mermaid
# stateDiagram-v2 in specs/formal/README.md.
#
# Every top-level specs/formal/<Module>.cfg or <Module>.<variant>.cfg is a
# TLC model of specs/formal/<Module>.tla. A model passes only when TLC exits
# 0 AND prints "Model checking completed. No error has been found."; a parse
# error, a violated invariant or property, or a TLC crash all fail the gate.
# The violated property's name is echoed so CI logs and the RED/GREEN mirror
# can tell a real violation from a broken run.
#
# A strict expected failure pins a known, tracked defect without weakening a
# property. Its cfg carries three header lines:
#   \* EXPECTED-VIOLATION: Invariant NoLostReopenSafety is violated
#   \* EXPECTED-TRACE: RecoveryReplay Retention
#   \* KNOWN-ISSUE: eshu-hq/eshu#12049
# It passes only when TLC names exactly that violation and the
# counterexample's actions include the EXPECTED-TRACE actions in that order.
# A pass, another property, a parse error, or a missing KNOWN-ISSUE fails it,
# so the gate turns red when the defect is fixed or changes shape.
#
# Toolchain: scripts/ci/install-tla-toolchain.sh fetches the pinned,
# sha256-verified TLC jar and JRE (ESHU_TLA_TOOLS_DIR sets its cache). There
# is no fallback to a java on PATH.
#
# ESHU_TLC_JAVA and ESHU_TLA2TOOLS, set together, replace that toolchain and
# are NOT checksum-verified: this script runs whatever they name. They exist so
# the self-test can pass on the installer's output without re-hashing the JRE
# per model. No workflow sets them; a result obtained with your own values says
# nothing about the pinned TLC.
#
# TLC runs with one worker thread (tlaplus/tlaplus#971: multi-worker
# liveness checking missed violations before v1.7.4) and with its state
# directory and extracted standard modules in a temp dir, so the tree stays
# clean. Modules under specs/formal/ are on the TLA-Library path, so a model
# elsewhere (the self-test's seeded mutants) can EXTEND a spec here.
#
# Usage:
#   scripts/verify/formal-specs.sh                  # every specs/formal/*.cfg
#   scripts/verify/formal-specs.sh path/to/X.cfg …  # only these models
#   scripts/verify/formal-specs.sh --list           # print the default models
#   scripts/verify/formal-specs.sh --trace-validate <spec> <trace.ndjson>
#       # validate one recorded NDJSON execution against a Trace*.tla spec
#       # (#12387): <spec> is TraceReducerLease or TraceProjectorGeneration
#       # (a path to its .tla/.cfg also works). The trace must be a behavior
#       # of the base spec's next-state relation; a record with no enabled
#       # model step fails with its 1-based index, and a step that breaks a
#       # base invariant fails with that invariant's name.
#
# Environment:
#   ESHU_TLC_LOG_DIR  keep each model's full TLC output here (default: temp)
#   ESHU_FORMAL_README  README to check for diagrams (default:
#                       specs/formal/README.md; the self-test points it at a
#                       seeded copy)
#
# Exit codes: 0 every model passed and every diagram is present; 1 otherwise.
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
# shellcheck source=scripts/lib/common/gate-fix-hint.sh
. "${repo_root}/scripts/lib/common/gate-fix-hint.sh"

formal_dir="${repo_root}/specs/formal"
readme="${ESHU_FORMAL_README:-${formal_dir}/README.md}"

die() {
	printf 'verify-formal-specs: %s\n' "$1" >&2
	if [[ -n "${2:-}" ]]; then
		gate_print_fix "$2"
	else
		gate_print_fix "bash scripts/verify/formal-specs.sh --list, then run bash scripts/verify/formal-specs.sh <cfg>"
	fi
	exit 1
}

if [[ "${1:-}" == "--list" ]]; then
	for cfg in "${formal_dir}"/*.cfg; do
		[[ -e "${cfg}" ]] && printf '%s\n' "${cfg#"${repo_root}"/}"
	done
	exit 0
fi

# --- trace validation (#12387) ------------------------------------------------
# Convert one NDJSON trace to the TraceLog definition of a Trace*.tla copy
# and run TLC on it. The converter (scripts/lib/tla_trace_convert.py) is
# fail-closed: unknown modules, actions,
# statuses, missing/extra fields, and non-contiguous seq values are errors,
# never coerced. Values are allowlisted before they reach the TLA text.
if [[ "${1:-}" == "--trace-validate" ]]; then
	[[ $# -eq 3 ]] || die "usage: --trace-validate <spec> <trace.ndjson>" \
		"bash scripts/verify/formal-specs.sh --trace-validate <TraceReducerLease|TraceProjectorGeneration> <trace.ndjson>"
	module="$(basename "$2")"
	module="${module%.cfg}"
	module="${module%.tla}"
	trace_file="$3"
	[[ -f "${trace_file}" ]] || die "trace file not found: ${trace_file}" \
		"pass an existing NDJSON trace file to bash scripts/verify/formal-specs.sh --trace-validate ${module} <trace.ndjson>"
	[[ -f "${formal_dir}/${module}.tla" && -f "${formal_dir}/${module}.cfg" ]] ||
		die "no trace spec ${module} under ${formal_dir}" \
			"pass TraceReducerLease or TraceProjectorGeneration to bash scripts/verify/formal-specs.sh --trace-validate <spec> ${trace_file}"
	rg -q '^TraceLog ==' "${formal_dir}/${module}.tla" ||
		die "${module}.tla has no single-line TraceLog definition" \
			"pass a Trace*.tla spec with a single-line TraceLog == definition to bash scripts/verify/formal-specs.sh --trace-validate <spec> ${trace_file}"
	work="$(mktemp -d)"
	trap 'rm -rf "${work}"' EXIT
	mkdir -p "${work}/tmp" "${work}/model"
	records="$(python3 "${repo_root}/scripts/lib/tla_trace_convert.py" "${module}" "${trace_file}" "${work}/model/${module}.tla" "${formal_dir}/${module}.tla" || true)"
	[[ "${records}" =~ ^[0-9]+$ ]] || die "trace conversion failed for ${trace_file} (see above)" \
		"fix the NDJSON trace per the converter error above, then re-run bash scripts/verify/formal-specs.sh --trace-validate ${module} ${trace_file}"
	cp "${formal_dir}/${module}.cfg" "${work}/model/${module}.cfg"
	if [[ -n "${ESHU_TLC_JAVA:-}" || -n "${ESHU_TLA2TOOLS:-}" ]]; then
		[[ -x "${ESHU_TLC_JAVA:-}" && -f "${ESHU_TLA2TOOLS:-}" ]] ||
			die "ESHU_TLC_JAVA and ESHU_TLA2TOOLS must both name an existing java binary and jar" \
				"unset ESHU_TLC_JAVA ESHU_TLA2TOOLS (to use scripts/ci/install-tla-toolchain.sh) or point both at an executable java binary and tla2tools.jar"
		java_bin="${ESHU_TLC_JAVA}"
		jar="${ESHU_TLA2TOOLS}"
	else
		toolchain="$(bash "${repo_root}/scripts/ci/install-tla-toolchain.sh")" ||
			die "toolchain install failed; refusing to run an unpinned TLC" \
				"check network/cache and re-run bash scripts/ci/install-tla-toolchain.sh"
		java_bin="$(printf '%s\n' "${toolchain}" | sed -n 's/^JAVA=//p')"
		jar="$(printf '%s\n' "${toolchain}" | sed -n 's/^TLA2TOOLS=//p')"
		[[ -x "${java_bin}" && -f "${jar}" ]] || die "installer returned no usable toolchain" \
			"check network/cache and re-run bash scripts/ci/install-tla-toolchain.sh"
	fi
	log_dir="${ESHU_TLC_LOG_DIR:-${work}/logs}"
	mkdir -p "${log_dir}"
	log="${log_dir}/${module}.trace.tlc.log"
	meta="$(mktemp -d "${work}/meta.XXXXXX")"
	status=0
	(cd "${work}/model" && "${java_bin}" -XX:+UseParallelGC \
		-Djava.io.tmpdir="${work}/tmp" -DTLA-Library="${formal_dir}" \
		-cp "${jar}" tlc2.TLC -workers 1 -metadir "${meta}" \
		-config "${work}/model/${module}.cfg" "${module}.tla") >"${log}" 2>&1 || status=$?
	if [[ "${status}" -eq 0 ]] && rg -q '^Model checking completed\. No error has been found\.' "${log}"; then
		printf 'verify-formal-specs: PASS trace-validate %s (%s records, %s)\n' "${module}" "${records}" "${trace_file}"
		exit 0
	fi
	violated="$(rg -o '(Invariant|Action property|Temporal properties) [A-Za-z0-9_]* ?(is|were) violated' "${log}" | LC_ALL=C sort -u || true)"
	if [[ -n "${violated}" ]]; then
		printf 'verify-formal-specs: FAIL trace-validate %s (%s): %s\n' "${module}" "${trace_file}" "$(tr '\n' ';' <<<"${violated}")" >&2
	elif rg -q 'Deadlock reached' "${log}"; then
		at="$(rg -o 'tpos = [0-9]+' "${log}" | tail -1 | rg -o '[0-9]+' || true)"
		printf 'verify-formal-specs: FAIL trace-validate %s (%s): trace rejected at record %s (no enabled model step)\n' "${module}" "${trace_file}" "${at:-?}" >&2
	else
		printf 'verify-formal-specs: FAIL trace-validate %s (%s): TLC exit %s; see log\n' "${module}" "${trace_file}" "${status}" >&2
		rg -n '^Error' "${log}" | head -20 >&2 || true
	fi
	printf 'verify-formal-specs: full TLC output: %s\n' "${log}" >&2
	gate_print_fix "bash scripts/verify/formal-specs.sh --trace-validate ${module} ${trace_file} after fixing the trace or specs/formal/${module}.tla"
	exit 1
fi

work="$(mktemp -d)"
trap 'rm -rf "${work}"' EXIT
log_dir="${ESHU_TLC_LOG_DIR:-${work}/logs}"
mkdir -p "${log_dir}" "${work}/tmp"

# --- Mermaid state diagrams -------------------------------------------------
# Each top-level spec needs a "<!-- state-diagram: <Module> -->" marker in
# the README followed by a ```mermaid fence whose first line is
# stateDiagram-v2. A PR that changes a modeled transition updates both.
diagram_errors=0
[[ -f "${readme}" ]] || die "README not found: ${readme}" \
	"restore specs/formal/README.md or set ESHU_FORMAL_README to an existing README"
for spec in "${formal_dir}"/*.tla; do
	[[ -e "${spec}" ]] || continue
	module="$(basename "${spec}" .tla)"
	if ! awk -v m="${module}" '
		$0 == "<!-- state-diagram: " m " -->" { want = 1; next }
		want == 1 && /^```mermaid[[:space:]]*$/ { want = 2; next }
		want == 2 && /^[[:space:]]*stateDiagram-v2[[:space:]]*$/ { found = 1; exit }
		want == 2 { want = 0 }
		want == 1 && NF > 0 { want = 0 }
		END { exit found ? 0 : 1 }
	' "${readme}"; then
		printf 'verify-formal-specs: %s has no Mermaid stateDiagram-v2 under <!-- state-diagram: %s --> in %s\n' \
			"${module}" "${module}" "${readme}" >&2
		gate_print_fix "add a <!-- state-diagram: ${module} --> marker with a mermaid stateDiagram-v2 fence to ${readme}; see specs/formal/README.md"
		diagram_errors=$((diagram_errors + 1))
	fi
done

# --- models -------------------------------------------------------------------
models=()
if [[ $# -gt 0 ]]; then
	models=("$@")
else
	for cfg in "${formal_dir}"/*.cfg; do
		[[ -e "${cfg}" ]] && models+=("${cfg}")
	done
fi
[[ ${#models[@]} -gt 0 ]] || die "no TLC models found under ${formal_dir}" \
	"restore specs/formal/*.cfg or pass explicit .cfg paths to bash scripts/verify/formal-specs.sh"

if [[ -n "${ESHU_TLC_JAVA:-}" || -n "${ESHU_TLA2TOOLS:-}" ]]; then
	[[ -x "${ESHU_TLC_JAVA:-}" && -f "${ESHU_TLA2TOOLS:-}" ]] ||
		die "ESHU_TLC_JAVA and ESHU_TLA2TOOLS must both name an existing java binary and jar" \
			"unset ESHU_TLC_JAVA ESHU_TLA2TOOLS (to use scripts/ci/install-tla-toolchain.sh) or point both at an executable java binary and tla2tools.jar"
	java_bin="${ESHU_TLC_JAVA}"
	jar="${ESHU_TLA2TOOLS}"
else
	toolchain="$(bash "${repo_root}/scripts/ci/install-tla-toolchain.sh")" ||
		die "toolchain install failed; refusing to run an unpinned TLC" \
			"check network/cache and re-run bash scripts/ci/install-tla-toolchain.sh"
	java_bin="$(printf '%s\n' "${toolchain}" | sed -n 's/^JAVA=//p')"
	jar="$(printf '%s\n' "${toolchain}" | sed -n 's/^TLA2TOOLS=//p')"
	[[ -x "${java_bin}" && -f "${jar}" ]] || die "installer returned no usable toolchain" \
		"check network/cache and re-run bash scripts/ci/install-tla-toolchain.sh"
fi

failed=0
for cfg in "${models[@]}"; do
	[[ -f "${cfg}" ]] || die "model config not found: ${cfg}" \
		"bash scripts/verify/formal-specs.sh --list, then run bash scripts/verify/formal-specs.sh <cfg>"
	cfg_abs="$(cd "$(dirname "${cfg}")" && pwd)/$(basename "${cfg}")"
	model_dir="$(dirname "${cfg_abs}")"
	model="$(basename "${cfg_abs}" .cfg)"
	module="${model%%.*}"
	[[ -f "${model_dir}/${module}.tla" ]] || die "no ${module}.tla beside ${cfg_abs}" \
		"add ${model_dir}/${module}.tla beside ${cfg_abs} or pass a valid cfg from bash scripts/verify/formal-specs.sh --list"
	log="${log_dir}/${model}.tlc.log"
	meta="$(mktemp -d "${work}/meta.XXXXXX")"
	start="$(date +%s)"
	status=0
	(cd "${model_dir}" && "${java_bin}" -XX:+UseParallelGC \
		-Djava.io.tmpdir="${work}/tmp" -DTLA-Library="${formal_dir}" \
		-cp "${jar}" tlc2.TLC -workers 1 -metadir "${meta}" \
		-config "${cfg_abs}" "${module}.tla") >"${log}" 2>&1 || status=$?
	secs=$(($(date +%s) - start))
	summary="$(rg -o '[0-9,]+ distinct states found' "${log}" | tail -1 || true)"
	depth="$(rg -o 'depth of the complete state graph search is [0-9]+' "${log}" | rg -o '[0-9]+$' || true)"
	violated="$(rg -o '(Invariant|Action property|Temporal properties) [A-Za-z0-9_]* ?(is|were) violated' "${log}" | LC_ALL=C sort -u || true)"
	clean=false
	if [[ "${status}" -eq 0 ]] && rg -q '^Model checking completed\. No error has been found\.' "${log}"; then
		clean=true
	fi
	expect="$(sed -n 's/^\\\* EXPECTED-VIOLATION: *//p' "${cfg_abs}")"
	if [[ -n "${expect}" ]]; then
		want_trace="$(sed -n 's/^\\\* EXPECTED-TRACE: *//p' "${cfg_abs}")"
		issue="$(sed -n 's/^\\\* KNOWN-ISSUE: *//p' "${cfg_abs}")"
		actions="$(rg -o '^State [0-9]+: <[A-Za-z0-9_]+' "${log}" | sed 's/.*<//' | tr '\n' ' ' || true)"
		reason=""
		if ! [[ "${issue}" =~ ^eshu-hq/eshu#[0-9]+$ ]]; then
			reason="expected-fail model has no KNOWN-ISSUE: eshu-hq/eshu#<n> line"
		elif [[ -z "${want_trace}" ]]; then
			reason="expected-fail model has no EXPECTED-TRACE line"
		elif [[ "${clean}" == true ]]; then
			reason="expected ${issue} to fail with '${expect}' but the model passed; if the issue is fixed, retire this cfg"
		elif [[ "${violated}" != "${expect}" ]]; then
			reason="expected exactly '${expect}' (${issue}), TLC reported: ${violated:-no property named; see log}"
		elif ! awk -v want="${want_trace}" -v got="${actions}" 'BEGIN {
			n = split(want, w, " "); m = split(got, g, " "); i = 1
			for (j = 1; j <= m && i <= n; j++) if (g[j] == w[i]) i++
			exit (i > n) ? 0 : 1 }'; then
			reason="'${expect}' (${issue}) on a trace without ${want_trace} in order: ${actions}"
		fi
		if [[ -z "${reason}" ]]; then
			printf 'verify-formal-specs: XFAIL %s as expected (%s): %s on %s(%ss)\n' "${model}" "${issue}" "${expect}" "${actions}" "${secs}"
		else
			failed=$((failed + 1))
			printf 'verify-formal-specs: FAIL %s (TLC exit %s, %ss): %s\n' "${model}" "${status}" "${secs}" "${reason}" >&2
			printf 'verify-formal-specs: full TLC output: %s\n' "${log}" >&2
			gate_print_fix "bash scripts/verify/formal-specs.sh ${cfg_abs} after fixing ${model_dir}/${module}.tla or retiring the EXPECTED-VIOLATION header in ${cfg_abs}"
		fi
	elif [[ "${clean}" == true ]]; then
		printf 'verify-formal-specs: PASS %s (%s, depth %s, %ss)\n' "${model}" "${summary:-? states}" "${depth:-?}" "${secs}"
	else
		failed=$((failed + 1))
		printf 'verify-formal-specs: FAIL %s (TLC exit %s, %ss): %s\n' "${model}" "${status}" "${secs}" \
			"$(tr '\n' ';' <<<"${violated:-no property named; see log}")" >&2
		rg -n '^Error|^State [0-9]+:|is violated|were violated' "${log}" | head -60 >&2 || true
		printf 'verify-formal-specs: full TLC output: %s\n' "${log}" >&2
		gate_print_fix "bash scripts/verify/formal-specs.sh ${cfg_abs} after fixing ${model_dir}/${module}.tla"
	fi
	rm -rf "${meta}"
done

if [[ "${failed}" -gt 0 || "${diagram_errors}" -gt 0 ]]; then
	printf 'verify-formal-specs: %s model(s) failed, %s diagram(s) missing\n' "${failed}" "${diagram_errors}" >&2
	gate_print_fix "bash scripts/verify/formal-specs.sh to reproduce, then fix the named specs/formal model or README diagram"
	exit 1
fi
printf 'verify-formal-specs: all %s model(s) passed; every spec has its state diagram\n' "${#models[@]}"
