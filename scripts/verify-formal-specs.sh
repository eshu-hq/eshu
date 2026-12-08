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
#   scripts/verify-formal-specs.sh                  # every specs/formal/*.cfg
#   scripts/verify-formal-specs.sh path/to/X.cfg …  # only these models
#   scripts/verify-formal-specs.sh --list           # print the default models
#   scripts/verify-formal-specs.sh --trace-validate <spec> <trace.ndjson>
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

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
formal_dir="${repo_root}/specs/formal"
readme="${ESHU_FORMAL_README:-${formal_dir}/README.md}"

die() {
	printf 'verify-formal-specs: %s\n' "$*" >&2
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
# and run TLC on it. The converter is fail-closed: unknown modules, actions,
# statuses, missing/extra fields, and non-contiguous seq values are errors,
# never coerced. Values are allowlisted before they reach the TLA text.
if [[ "${1:-}" == "--trace-validate" ]]; then
	[[ $# -eq 3 ]] || die "usage: --trace-validate <spec> <trace.ndjson>"
	module="$(basename "$2")"
	module="${module%.cfg}"
	module="${module%.tla}"
	trace_file="$3"
	[[ -f "${trace_file}" ]] || die "trace file not found: ${trace_file}"
	[[ -f "${formal_dir}/${module}.tla" && -f "${formal_dir}/${module}.cfg" ]] ||
		die "no trace spec ${module} under ${formal_dir}"
	rg -q '^TraceLog ==' "${formal_dir}/${module}.tla" ||
		die "${module}.tla has no single-line TraceLog definition"
	work="$(mktemp -d)"
	trap 'rm -rf "${work}"' EXIT
	mkdir -p "${work}/tmp" "${work}/model"
	records="$(python3 - "${module}" "${trace_file}" "${work}/model/${module}.tla" "${formal_dir}/${module}.tla" <<'PYEOF' || true
import json, sys
module, trace_path, out_tla, src_tla = sys.argv[1:5]
SCHEMAS = {
  "TraceReducerLease": {
    "fields": ["spec","seq","action","worker","row","status","tok","accepted"],
    "actions": {"claim","heartbeat","ack","retry","fail","expire","reopen"},
    "env": {"expire","reopen"},
    "enums": {"worker": {"w1","w2","none"}, "row": {"r1","r2"},
              "status": {"pending","retrying","claimed","succeeded","dead_letter"}},
    "ints": ["tok"], "tla": ["action","worker","row","status","tok","accepted"]},
  "TraceProjectorGeneration": {
    "fields": ["spec","seq","action","worker","gen","status","gstatus","attempt","fence","accepted"],
    "actions": {"ingest","claim","heartbeat","ack","retry","fail","expire","reproject","recovery_replay","retention","supersede"},
    "env": {"ingest","expire","reproject","recovery_replay","retention"},
    "enums": {"worker": {"w1","w2","none"}, "gen": {"g1","g2"},
              "status": {"absent","pending","retrying","claimed","succeeded","dead_letter","superseded","deleted"},
              "gstatus": {"absent","pending","active","superseded","failed","deleted"}},
    "ints": ["attempt","fence"], "tla": ["action","worker","gen","status","gstatus","attempt","fence","accepted"]},
}
def fail(msg):
    print(f"verify-formal-specs: trace conversion failed: {msg}", file=sys.stderr); sys.exit(1)
schema = SCHEMAS.get(module) or fail(f"unsupported trace spec {module!r}")
recs = []
for lineno, line in enumerate(open(trace_path, encoding="utf-8"), 1):
    if not line.strip(): continue
    try: rec = json.loads(line)
    except json.JSONDecodeError as e: fail(f"{trace_path}:{lineno}: invalid JSON: {e}")
    if not isinstance(rec, dict) or sorted(rec) != sorted(schema["fields"]):
        fail(f"{trace_path}:{lineno}: fields must be exactly {schema['fields']}")
    if rec["spec"] != module: fail(f"{trace_path}:{lineno}: spec {rec['spec']!r} != {module!r}")
    if not isinstance(rec["seq"], int) or isinstance(rec["seq"], bool):
        fail(f"{trace_path}:{lineno}: seq must be an integer, got {rec['seq']!r}")
    if rec["seq"] != len(recs) + 1: fail(f"{trace_path}:{lineno}: seq {rec['seq']!r} != {len(recs)+1}")
    if rec["action"] not in schema["actions"]: fail(f"{trace_path}:{lineno}: unknown action {rec['action']!r}")
    for k, allowed in schema["enums"].items():
        if rec[k] not in allowed: fail(f"{trace_path}:{lineno}: {k} {rec[k]!r} not in {sorted(allowed)}")
    for k in schema["ints"]:
        if not isinstance(rec[k], int) or isinstance(rec[k], bool) or rec[k] < 0:
            fail(f"{trace_path}:{lineno}: {k} must be a non-negative integer")
    if not isinstance(rec["accepted"], bool): fail(f"{trace_path}:{lineno}: accepted must be boolean")
    if rec["action"] in schema["env"] and (rec["worker"] != "none" or not rec["accepted"]):
        fail(f"{trace_path}:{lineno}: environment action {rec['action']!r} must carry worker 'none' and accepted true")
    parts = []
    for k in schema["tla"]:
        v = rec[k]
        parts.append(f'{k} |-> {"TRUE" if v else "FALSE"}' if isinstance(v, bool)
                     else f"{k} |-> {v}" if isinstance(v, int) else f'{k} |-> "{v}"')
    recs.append("[" + ", ".join(parts) + "]")
if not recs: fail(f"{trace_path}: no trace records")
lines = open(src_tla, encoding="utf-8").read().splitlines()
out, done = [], False
for ln in lines:
    if ln.startswith("TraceLog =="):
        out.append("TraceLog == <<" + ", ".join(recs) + ">>"); done = True
    else: out.append(ln)
if not done: fail(f"{src_tla}: no TraceLog line")
open(out_tla, "w", encoding="utf-8").write("\n".join(out) + "\n")
print(len(recs))
PYEOF
)"
	[[ "${records}" =~ ^[0-9]+$ ]] || die "trace conversion failed for ${trace_file} (see above)"
	cp "${formal_dir}/${module}.cfg" "${work}/model/${module}.cfg"
	if [[ -n "${ESHU_TLC_JAVA:-}" || -n "${ESHU_TLA2TOOLS:-}" ]]; then
		[[ -x "${ESHU_TLC_JAVA:-}" && -f "${ESHU_TLA2TOOLS:-}" ]] ||
			die "ESHU_TLC_JAVA and ESHU_TLA2TOOLS must both name an existing java binary and jar"
		java_bin="${ESHU_TLC_JAVA}"
		jar="${ESHU_TLA2TOOLS}"
	else
		toolchain="$(bash "${repo_root}/scripts/ci/install-tla-toolchain.sh")" ||
			die "toolchain install failed; refusing to run an unpinned TLC"
		java_bin="$(printf '%s\n' "${toolchain}" | sed -n 's/^JAVA=//p')"
		jar="$(printf '%s\n' "${toolchain}" | sed -n 's/^TLA2TOOLS=//p')"
		[[ -x "${java_bin}" && -f "${jar}" ]] || die "installer returned no usable toolchain"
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
[[ -f "${readme}" ]] || die "README not found: ${readme}"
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
[[ ${#models[@]} -gt 0 ]] || die "no TLC models found under ${formal_dir}"

if [[ -n "${ESHU_TLC_JAVA:-}" || -n "${ESHU_TLA2TOOLS:-}" ]]; then
	[[ -x "${ESHU_TLC_JAVA:-}" && -f "${ESHU_TLA2TOOLS:-}" ]] ||
		die "ESHU_TLC_JAVA and ESHU_TLA2TOOLS must both name an existing java binary and jar"
	java_bin="${ESHU_TLC_JAVA}"
	jar="${ESHU_TLA2TOOLS}"
else
	toolchain="$(bash "${repo_root}/scripts/ci/install-tla-toolchain.sh")" ||
		die "toolchain install failed; refusing to run an unpinned TLC"
	java_bin="$(printf '%s\n' "${toolchain}" | sed -n 's/^JAVA=//p')"
	jar="$(printf '%s\n' "${toolchain}" | sed -n 's/^TLA2TOOLS=//p')"
	[[ -x "${java_bin}" && -f "${jar}" ]] || die "installer returned no usable toolchain"
fi

failed=0
for cfg in "${models[@]}"; do
	[[ -f "${cfg}" ]] || die "model config not found: ${cfg}"
	cfg_abs="$(cd "$(dirname "${cfg}")" && pwd)/$(basename "${cfg}")"
	model_dir="$(dirname "${cfg_abs}")"
	model="$(basename "${cfg_abs}" .cfg)"
	module="${model%%.*}"
	[[ -f "${model_dir}/${module}.tla" ]] || die "no ${module}.tla beside ${cfg_abs}"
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
		fi
	elif [[ "${clean}" == true ]]; then
		printf 'verify-formal-specs: PASS %s (%s, depth %s, %ss)\n' "${model}" "${summary:-? states}" "${depth:-?}" "${secs}"
	else
		failed=$((failed + 1))
		printf 'verify-formal-specs: FAIL %s (TLC exit %s, %ss): %s\n' "${model}" "${status}" "${secs}" \
			"$(tr '\n' ';' <<<"${violated:-no property named; see log}")" >&2
		rg -n '^Error|^State [0-9]+:|is violated|were violated' "${log}" | head -60 >&2 || true
		printf 'verify-formal-specs: full TLC output: %s\n' "${log}" >&2
	fi
	rm -rf "${meta}"
done

if [[ "${failed}" -gt 0 || "${diagram_errors}" -gt 0 ]]; then
	printf 'verify-formal-specs: %s model(s) failed, %s diagram(s) missing\n' "${failed}" "${diagram_errors}" >&2
	exit 1
fi
printf 'verify-formal-specs: all %s model(s) passed; every spec has its state diagram\n' "${#models[@]}"
