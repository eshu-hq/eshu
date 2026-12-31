#!/usr/bin/env bash
# test-verify-formal-specs.sh - seeded RED/GREEN mirror for
# scripts/verify/formal-specs.sh (#12040).
#
#   GREEN  the committed ProjectorRefinalize model passes at its own budgets,
#          and the real README carries every spec's Mermaid stateDiagram-v2.
#   RED    every seeded mutant under specs/formal/mutants/ fails, and TLC
#          names the property its cfg's "EXPECT:" line promises. Asserting
#          the name (not only a nonzero exit) keeps a parse error or a TLC
#          crash from passing as a caught violation.
#   RED    a model with a syntax error fails; a README without a spec's
#          diagram fails; a toolchain override that names no java fails; a
#          cached tla2tools.jar with the wrong sha256 is rejected and
#          deleted; an expected-fail model fails the gate when it passes,
#          names another property, runs another trace, or cites no issue.
#
#   RED    a clean cfg that drops or comments out a required INVARIANT or
#          PROPERTY, or that adds a CONSTRAINT or "<-" override, is rejected.
#          The required list lives here, not in the cfg, so a cfg edit cannot
#          remove its own requirement. This runs first and needs no TLC.
#
# The toolchain comes from ESHU_TLC_JAVA/ESHU_TLA2TOOLS when both are set,
# otherwise from scripts/ci/install-tla-toolchain.sh (pinned, sha256-checked).
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
gate="${repo_root}/scripts/verify/formal-specs.sh"
installer="${repo_root}/scripts/ci/install-tla-toolchain.sh"
formal_dir="${repo_root}/specs/formal"
work="$(mktemp -d)"
trap 'rm -rf "${work}"' EXIT

fail() {
	printf 'test-verify-formal-specs: FAIL: %s\n' "$*" >&2
	exit 1
}

# --- required properties of every clean cfg ----------------------------------
# One line per clean (not expected-fail) cfg: name | invariants | properties.
required_properties='
ReducerLease|TypeOK NoDoubleClaim StaleWriteNeverAccepted NoLostReopenSafety|TokenMonotonic NoLostReopenLiveness
ProjectorGeneration|TypeOK NoDoubleClaim StaleWriteNeverAccepted NoOrphanActivation NoLostReopenSafety|ScopeFenceMonotonic SupersededIsTerminal NoLostReopenLiveness
ProjectorRefinalize|TypeOK NoDoubleClaim StaleWriteNeverAccepted|AttemptNeverLowered
ReducerBatch|TypeOK NoDoubleClaim RankOnceEquivalence BatchFairnessOrder|BatchAtomicity NoBatchStarvation
NonCountingDeferral|TypeOK NoDoubleClaim StaleWriteNeverAccepted AccountingSound|AttemptNeverLowered NonCountingRefundPreserved
ProjectorDuplicateEnqueue|TypeOK AtMostOneRowPerKey NoEnqueueError NoDoubleClaim|ExistingRowPreserved RequestedKeysEventuallyLand
ReducerFailBatch|TypeOK NoFatal54000 ParkedWaitUnderBtreeLimit WideWaitParksCut UnrepresentableClean StaleWriteNeverAccepted|NoStrandedItem
TraceReducerLease|TypeOK NoDoubleClaim StaleWriteNeverAccepted NoLostReopenSafety TraceTypeOK|TokenMonotonic
TraceProjectorGeneration|TypeOK NoDoubleClaim StaleWriteNeverAccepted NoOrphanActivation NoLostReopenSafety TraceTypeOK|ScopeFenceMonotonic SupersededIsTerminal
'

# cfg_checks prints "invariant <Name>" and "property <Name>" for what TLC
# reads from a cfg, and "forbidden <token>" for what can weaken a check.
cfg_checks() {
	awk '
		index($0, "(*") { print "forbidden (*" }
		{ sub(/\\\*.*/, "") }
		index($0, "<-") { print "forbidden <-" }
		{
			for (i = 1; i <= NF; i++) {
				if ($i ~ /^(SPECIFICATION|CONSTANTS?|INIT|NEXT|CHECK_DEADLOCK|SYMMETRY|VIEW|ALIAS|POSTCONDITION)$/) kind = ""
				else if ($i ~ /^(CONSTRAINTS?|ACTION_CONSTRAINTS?)$/) { print "forbidden " $i; kind = "" }
				else if ($i ~ /^INVARIANTS?$/) kind = "invariant"
				else if ($i ~ /^(PROPERTY|PROPERTIES)$/) kind = "property"
				else if (kind != "") print kind " " $i
			}
		}
	' "$1"
}

# check_required <formal dir> reports every clean cfg that is missing, has no
# required list, lacks a required property, or can weaken one.
check_required() {
	local dir="$1" bad=0 name invariants properties checks want cfg
	while IFS='|' read -r name invariants properties; do
		[[ -n "${name}" ]] || continue
		cfg="${dir}/${name}.cfg"
		if [[ ! -f "${cfg}" ]] || rg -q '^\\\* EXPECTED-VIOLATION:' "${cfg}"; then
			echo "${name}: clean cfg is missing or became expected-fail"
			bad=1
			continue
		fi
		checks="$(cfg_checks "${cfg}")"
		for want in ${invariants}; do
			rg -qx "invariant ${want}" <<<"${checks}" || { echo "${name}: missing invariant ${want}"; bad=1; }
		done
		for want in ${properties}; do
			rg -qx "property ${want}" <<<"${checks}" || { echo "${name}: missing property ${want}"; bad=1; }
		done
		if rg -q '^forbidden ' <<<"${checks}"; then
			echo "${name}: $(rg '^forbidden ' <<<"${checks}" | tr '\n' ' ')"
			bad=1
		fi
	done <<<"${required_properties}"
	for cfg in "${dir}"/*.cfg; do
		name="$(basename "${cfg}" .cfg)"
		rg -q '^\\\* EXPECTED-VIOLATION:' "${cfg}" && continue
		rg -q "^${name//./\\.}\\|" <<<"${required_properties}" ||
			{ echo "${name}: clean cfg has no required-property list"; bad=1; }
	done
	return "${bad}"
}

# --- hermetic converter unit test (no TLC needed) ------------------------------
# scripts/tests/test-tla-trace-convert.sh covers scripts/lib/tla_trace_convert.py
# fail-closed without running TLC; it runs first so a converter regression
# fails here instead of deep inside the trace-validation section.
bash "${repo_root}/scripts/tests/test-tla-trace-convert.sh" ||
	fail "tla_trace_convert hermetic unit test failed"

check_required "${formal_dir}" >"${work}/required.log" ||
	{ cat "${work}/required.log" >&2; fail "a clean cfg does not check its required properties"; }

# Seeded mutants on copies: each must be rejected with the named reason.
seed_required() { # cfg-name sed-script expected-message
	local dir="${work}/required"
	rm -rf "${dir}"
	mkdir -p "${dir}"
	cp "${formal_dir}"/*.cfg "${dir}/"
	sed "$2" "${formal_dir}/$1.cfg" >"${dir}/$1.cfg"
	if check_required "${dir}" >"${work}/seed.log"; then
		fail "seeded $1 mutant ($2) was accepted"
	fi
	rg -qF -- "$3" "${work}/seed.log" || { cat "${work}/seed.log" >&2; fail "seeded $1 mutant did not report '$3'"; }
}
seeded=0
while IFS='|' read -r name invariants properties; do
	[[ -n "${name}" ]] || continue
	for want in ${invariants}; do
		seed_required "${name}" "/^    ${want}\$/d" "${name}: missing invariant ${want}"
		seeded=$((seeded + 1))
	done
	for want in ${properties}; do
		seed_required "${name}" "/^    ${want}\$/d" "${name}: missing property ${want}"
		seeded=$((seeded + 1))
	done
done <<<"${required_properties}"
seed_required ProjectorRefinalize 's/^    NoDoubleClaim$/    \\* NoDoubleClaim/' 'missing invariant NoDoubleClaim'
seed_required ProjectorRefinalize 's/^PROPERTIES$/CONSTRAINT Bound\nPROPERTIES/' 'forbidden CONSTRAINT'
seed_required ProjectorRefinalize 's/^CHECK_DEADLOCK FALSE$/CONSTANT NoDoubleClaim <- TypeOK\n&/' 'forbidden <-'
printf 'extra\n' >"${work}/required/Unlisted.cfg"
cp "${formal_dir}/ProjectorRefinalize.cfg" "${work}/required/ProjectorRefinalize.cfg"
if check_required "${work}/required" >"${work}/seed.log" ||
	! rg -qF 'Unlisted: clean cfg has no required-property list' "${work}/seed.log"; then
	fail "a clean cfg without a required-property list was accepted"
fi

if [[ -z "${ESHU_TLC_JAVA:-}" || -z "${ESHU_TLA2TOOLS:-}" ]]; then
	toolchain="$(bash "${installer}")" || fail "toolchain install failed"
	ESHU_TLC_JAVA="$(printf '%s\n' "${toolchain}" | sed -n 's/^JAVA=//p')"
	ESHU_TLA2TOOLS="$(printf '%s\n' "${toolchain}" | sed -n 's/^TLA2TOOLS=//p')"
fi
export ESHU_TLC_JAVA ESHU_TLA2TOOLS

# --- GREEN -------------------------------------------------------------------
# Committed clean models, unmodified: budgets are never lowered to go green.
green_cfg="${formal_dir}/ProjectorRefinalize.cfg"
for clean_name in ProjectorRefinalize NonCountingDeferral ProjectorDuplicateEnqueue ReducerFailBatch ReducerBatch TraceReducerLease TraceProjectorGeneration; do
	clean_cfg="${formal_dir}/${clean_name}.cfg"
	status=0
	bash "${gate}" "${clean_cfg}" >"${work}/green-${clean_name}.log" 2>&1 || status=$?
	if [[ "${status}" -ne 0 ]] || ! rg -q "PASS ${clean_name} " "${work}/green-${clean_name}.log"; then
		cat "${work}/green-${clean_name}.log" >&2
		fail "clean ${clean_name} model did not pass (exit ${status})"
	fi
done

# --- GREEN: the CI matrix list ------------------------------------------------
# CI runs one job per --list line, so a model missing from it is never checked.
bash "${gate}" --list >"${work}/list.log"
listed="$(rg -c '^specs/formal/[A-Za-z0-9_.-]+\.cfg$' "${work}/list.log" || true)"
committed="$(rg --files --max-depth 1 -g '*.cfg' "${formal_dir}" | wc -l)"
[[ "${listed:-0}" -eq "${committed}" ]] || fail "--list printed ${listed:-0} models, specs/formal holds ${committed}"
for want in ReducerLease ProjectorGeneration ProjectorRefinalize ReducerBatch NonCountingDeferral ProjectorDuplicateEnqueue ReducerFailBatch TraceReducerLease TraceProjectorGeneration; do
	rg -qx "specs/formal/${want}\.cfg" "${work}/list.log" || fail "--list omits ${want}.cfg"
done

# --- trace validation (#12387): GREEN valid traces, RED drift traces ---------
trace_dir="${work}/traces"
mkdir -p "${trace_dir}"
printf '%s\n' \
	'{"spec":"TraceReducerLease","seq":1,"action":"claim","worker":"w1","row":"r1","status":"claimed","tok":1,"accepted":true}' \
	'{"spec":"TraceReducerLease","seq":2,"action":"heartbeat","worker":"w1","row":"r1","status":"claimed","tok":1,"accepted":true}' \
	'{"spec":"TraceReducerLease","seq":3,"action":"expire","worker":"none","row":"r1","status":"claimed","tok":1,"accepted":true}' \
	'{"spec":"TraceReducerLease","seq":4,"action":"claim","worker":"w2","row":"r1","status":"claimed","tok":2,"accepted":true}' \
	'{"spec":"TraceReducerLease","seq":5,"action":"heartbeat","worker":"w1","row":"r1","status":"claimed","tok":2,"accepted":false}' \
	'{"spec":"TraceReducerLease","seq":6,"action":"ack","worker":"w2","row":"r1","status":"succeeded","tok":2,"accepted":true}' \
	>"${trace_dir}/valid-reducer.ndjson"
printf '%s\n' \
	'{"spec":"TraceProjectorGeneration","seq":1,"action":"claim","worker":"w1","gen":"g1","status":"claimed","gstatus":"pending","attempt":1,"fence":1,"accepted":true}' \
	'{"spec":"TraceProjectorGeneration","seq":2,"action":"ack","worker":"w1","gen":"g1","status":"succeeded","gstatus":"active","attempt":1,"fence":1,"accepted":true}' \
	'{"spec":"TraceProjectorGeneration","seq":3,"action":"reproject","worker":"none","gen":"g1","status":"pending","gstatus":"active","attempt":1,"fence":1,"accepted":true}' \
	'{"spec":"TraceProjectorGeneration","seq":4,"action":"claim","worker":"w2","gen":"g1","status":"claimed","gstatus":"active","attempt":2,"fence":2,"accepted":true}' \
	'{"spec":"TraceProjectorGeneration","seq":5,"action":"fail","worker":"w2","gen":"g1","status":"dead_letter","gstatus":"active","attempt":2,"fence":2,"accepted":true}' \
	'{"spec":"TraceProjectorGeneration","seq":6,"action":"recovery_replay","worker":"none","gen":"g1","status":"pending","gstatus":"active","attempt":2,"fence":2,"accepted":true}' \
	>"${trace_dir}/valid-projector.ndjson"
for pair in "TraceReducerLease ${trace_dir}/valid-reducer.ndjson" "TraceProjectorGeneration ${trace_dir}/valid-projector.ndjson"; do
	set -- ${pair}
	status=0
	bash "${gate}" --trace-validate "$1" "$2" >"${work}/trace-valid-$1.log" 2>&1 || status=$?
	if [[ "${status}" -ne 0 ]] || ! rg -q "PASS trace-validate $1 " "${work}/trace-valid-$1.log"; then
		cat "${work}/trace-valid-$1.log" >&2
		fail "valid $1 trace did not pass trace validation (exit ${status})"
	fi
done
for pair in "TraceReducerLease ${formal_dir}/mutants/MutantTraceSQLDriftReducer.ndjson" "TraceProjectorGeneration ${formal_dir}/mutants/MutantTraceSQLDriftProjector.ndjson"; do
	set -- ${pair}
	status=0
	bash "${gate}" --trace-validate "$1" "$2" >"${work}/trace-drift-$1.log" 2>&1 || status=$?
	if ! { [[ "${status}" -eq 1 ]] && rg -q "FAIL trace-validate $1 " "${work}/trace-drift-$1.log" && rg -qF 'trace rejected at record 4' "${work}/trace-drift-$1.log"; }; then
		cat "${work}/trace-drift-$1.log" >&2
		fail "seeded SQL-drift trace for $1 was not rejected at record 4 (exit ${status})"
	fi
done
printf '%s\n' '{"spec":"TraceReducerLease","seq":2,"action":"claim","worker":"w1","row":"r1","status":"claimed","tok":1,"accepted":true}' >"${trace_dir}/bad-seq.ndjson"
status=0
bash "${gate}" --trace-validate TraceReducerLease "${trace_dir}/bad-seq.ndjson" >"${work}/trace-badseq.log" 2>&1 || status=$?
if ! { [[ "${status}" -eq 1 ]] && rg -q 'trace conversion failed' "${work}/trace-badseq.log"; }; then
	cat "${work}/trace-badseq.log" >&2
	fail "a trace with non-contiguous seq was not refused by the converter (exit ${status})"
fi
# Python equality treats true and 1.0 as 1, so bool/float seq must be refused
# by an explicit integer check, and an environment action must carry worker
# "none" with accepted true (the TLA TExpire/TReopen/TEnvironment pins).
printf '%s\n' '{"spec":"TraceReducerLease","seq":true,"action":"claim","worker":"w1","row":"r1","status":"claimed","tok":1,"accepted":true}' >"${trace_dir}/bool-seq.ndjson"
printf '%s\n' '{"spec":"TraceReducerLease","seq":1.0,"action":"claim","worker":"w1","row":"r1","status":"claimed","tok":1,"accepted":true}' >"${trace_dir}/float-seq.ndjson"
printf '%s\n' \
	'{"spec":"TraceReducerLease","seq":1,"action":"claim","worker":"w1","row":"r1","status":"claimed","tok":1,"accepted":true}' \
	'{"spec":"TraceReducerLease","seq":2,"action":"expire","worker":"w1","row":"r1","status":"claimed","tok":1,"accepted":false}' \
	>"${trace_dir}/env-worker.ndjson"
for bad_trace in bool-seq float-seq env-worker; do
	status=0
	bash "${gate}" --trace-validate TraceReducerLease "${trace_dir}/${bad_trace}.ndjson" >"${work}/trace-${bad_trace}.log" 2>&1 || status=$?
	if ! { [[ "${status}" -eq 1 ]] && rg -q 'trace conversion failed' "${work}/trace-${bad_trace}.log"; }; then
		cat "${work}/trace-${bad_trace}.log" >&2
		fail "the ${bad_trace} trace was not refused by the converter (exit ${status})"
	fi
done

# --- RED: seeded mutants -----------------------------------------------------
mutants=0
for cfg in "${formal_dir}"/mutants/*.cfg; do
	[[ -e "${cfg}" ]] || continue
	name="$(basename "${cfg}" .cfg)"
	expect="$(sed -n 's/^\\\* EXPECT: //p' "${cfg}")"
	[[ -n "${expect}" ]] || fail "${name}.cfg has no '\\* EXPECT:' line"
	status=0
	bash "${gate}" "${cfg}" >"${work}/${name}.log" 2>&1 || status=$?
	[[ "${status}" -eq 1 ]] || { cat "${work}/${name}.log" >&2; fail "mutant ${name} exited ${status}, want 1"; }
	if ! rg -qF "${expect}" "${work}/${name}.log"; then
		cat "${work}/${name}.log" >&2
		fail "mutant ${name} failed without TLC reporting '${expect}'"
	fi
	mutants=$((mutants + 1))
done
[[ "${mutants}" -ge 40 ]] || fail "expected at least 40 seeded mutants, found ${mutants}"

# --- RED: a parse error fails closed -----------------------------------------
broken="${work}/broken"
mkdir -p "${broken}"
printf -- '---- MODULE Broken ----\nEXTENDS ReducerLease\nOops == (\n====\n' >"${broken}/Broken.tla"
cp "${formal_dir}/ReducerLease.cfg" "${broken}/Broken.cfg"
status=0
bash "${gate}" "${broken}/Broken.cfg" >"${work}/broken.log" 2>&1 || status=$?
[[ "${status}" -eq 1 ]] || fail "a model with a syntax error exited ${status}, want 1"
rg -q 'FAIL Broken' "${work}/broken.log" || fail "the parse-error run did not report FAIL Broken"

# --- RED: a missing state diagram fails ---------------------------------------
readme="${work}/README.md"
awk '$0 == "<!-- state-diagram: ReducerLease -->" {next} {print}' "${formal_dir}/README.md" >"${readme}"
status=0
ESHU_FORMAL_README="${readme}" bash "${gate}" "${green_cfg}" >"${work}/diagram.log" 2>&1 || status=$?
[[ "${status}" -eq 1 ]] || fail "README without the ReducerLease diagram exited ${status}, want 1"
rg -q 'ReducerLease has no Mermaid stateDiagram-v2' "${work}/diagram.log" ||
	fail "missing-diagram run did not name ReducerLease"

# --- expected-fail verdicts on a synthetic module ----------------------------
toy="${work}/toy"
mkdir -p "${toy}"
printf -- '%s\n' '---- MODULE Toy ----' 'VARIABLE x' 'Init == x = 0' \
	'RecoveryReplay == x = 0 /\ x'"'"' = 1' 'Retention == x = 1 /\ x'"'"' = 2' \
	'Spec == Init /\ [][RecoveryReplay \/ Retention]_x' \
	'Lost == x # 2' 'Other == x # 1' 'Fine == TRUE' '====' >"${toy}/Toy.tla"
toy_cfg() { # name violation trace issue invariant
	{
		printf '\\* EXPECTED-VIOLATION: %s\n\\* EXPECTED-TRACE: %s\n' "$2" "$3"
		[[ -z "$4" ]] || printf '\\* KNOWN-ISSUE: %s\n' "$4"
		printf 'SPECIFICATION Spec\nINVARIANTS\n    %s\nCHECK_DEADLOCK FALSE\n' "$5"
	} >"${toy}/Toy.$1.cfg"
}
toy_cfg xfail 'Invariant Lost is violated' 'RecoveryReplay Retention' 'eshu-hq/eshu#1' Lost
toy_cfg passes 'Invariant Lost is violated' 'RecoveryReplay Retention' 'eshu-hq/eshu#1' Fine
toy_cfg other 'Invariant Lost is violated' 'RecoveryReplay Retention' 'eshu-hq/eshu#1' Other
toy_cfg order 'Invariant Lost is violated' 'Retention RecoveryReplay' 'eshu-hq/eshu#1' Lost
toy_cfg noissue 'Invariant Lost is violated' 'RecoveryReplay Retention' '' Lost
status=0
bash "${gate}" "${toy}/Toy.xfail.cfg" >"${work}/toy-xfail.log" 2>&1 || status=$?
if ! { [[ "${status}" -eq 0 ]] && rg -q 'XFAIL Toy.xfail' "${work}/toy-xfail.log"; }; then
	cat "${work}/toy-xfail.log" >&2
	fail "a matching expected-fail model did not XFAIL (exit ${status})"
fi
for case_name in passes:'the model passed' other:'TLC reported: Invariant Other' order:'on a trace without' noissue:'no KNOWN-ISSUE'; do
	name="${case_name%%:*}"
	status=0
	bash "${gate}" "${toy}/Toy.${name}.cfg" >"${work}/toy-${name}.log" 2>&1 || status=$?
	if ! { [[ "${status}" -eq 1 ]] && rg -qF "${case_name#*:}" "${work}/toy-${name}.log"; }; then
		cat "${work}/toy-${name}.log" >&2
		fail "expected-fail case ${name} did not fail the gate as required (exit ${status})"
	fi
done

# --- RED: toolchain guards ------------------------------------------------------
status=0
ESHU_TLC_JAVA="${work}/no-such-java" bash "${gate}" "${green_cfg}" >"${work}/nojava.log" 2>&1 || status=$?
[[ "${status}" -eq 1 ]] || fail "a missing java override exited ${status}, want 1"

cache="${work}/cache"
mkdir -p "${cache}"
printf 'not the pinned jar\n' >"${cache}/tla2tools-v1.7.4.jar"
status=0
ESHU_TLA_TOOLS_DIR="${cache}" bash "${installer}" >"${work}/sha.log" 2>&1 || status=$?
[[ "${status}" -eq 1 ]] || fail "a tampered cached jar exited ${status}, want 1"
rg -q 'sha256 mismatch' "${work}/sha.log" || fail "the tampered-jar run did not report a sha256 mismatch"
[[ ! -e "${cache}/tla2tools-v1.7.4.jar" ]] || fail "the tampered jar was left in the cache"

# --- RED: every failure class names its specific fix (#12390) -------------------
# AC #2: scripts/verify/formal-specs.sh must emit a failure-specific FIX: hint
# on every failure path, not a generic summary line that masks missing hints.
# All logs below already exist from the runs above (zero extra TLC invocations).
assert_fix_hint() { # log-basename regex
	rg -q "$2" "${work}/$1" || {
		cat "${work}/$1" >&2
		fail "$1 did not print expected FIX: hint matching '$2'"
	}
}
assert_fix_hint "diagram.log" '^FIX:.*state-diagram: ReducerLease'
assert_fix_hint "broken.log" '^FIX:.*Broken\.cfg.*Broken\.tla'
assert_fix_hint "MutantReducerTokenNotAdvanced.log" '^FIX:.*MutantReducerTokenNotAdvanced\.cfg.*MutantReducerTokenNotAdvanced\.tla'
for xfail_case in passes other order noissue; do
	assert_fix_hint "toy-${xfail_case}.log" '^FIX:.*EXPECTED-VIOLATION'
done
assert_fix_hint "trace-drift-TraceReducerLease.log" '^FIX:.*--trace-validate TraceReducerLease'
assert_fix_hint "trace-drift-TraceProjectorGeneration.log" '^FIX:.*--trace-validate TraceProjectorGeneration'
assert_fix_hint "trace-badseq.log" '^FIX:.*--trace-validate TraceReducerLease'
assert_fix_hint "nojava.log" '^FIX:.*ESHU_TLC_JAVA.*install-tla-toolchain\.sh'

printf 'test-verify-formal-specs: PASS (clean model green, %s seeded mutants red by name, expected-fail verdicts, parse error, diagram, and toolchain guards red, %s dropped-property cfg mutants rejected, valid traces green and SQL-drift traces red)\n' "${mutants}" "${seeded}"
