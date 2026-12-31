#!/usr/bin/env bash
# shellcheck shell=bash
# shellcheck disable=SC2034,SC2317
# SC2034: every declare -A table below is populated from
# specs/ifa-family-registry.v1.yaml and read through _ifa_family_registry_get's
# `local -n arr="${array_name}"` nameref indirection; shellcheck cannot trace
# the nameref, so it flags the tables as unused.
# SC2317: the idempotency guard's `return 0 2>/dev/null || exit 0` is partially
# unreachable when sourced (the normal path).
#
# Declarative loader and accessor API for specs/ifa-family-registry.v1.yaml
# (#6147, consolidated in #13648). One row per materialized-edge family
# exercised by scripts/verify/ifa-determinism.sh and
# scripts/verify/ifa-fault-injection.sh.
#
# Sourcing contract: source this file directly; it declares no dependency on
# anything sourced before it. Callers still source each family's live lib
# separately before invoking drive/assert callbacks returned by this registry.
# Set IFA_FAMILY_REGISTRY_FILE to override the YAML path (used by hermetic
# seeded-RED tests).

if declare -p IFA_FAMILY_NAMES &>/dev/null && [[ "${#IFA_FAMILY_NAMES[@]}" -gt 0 ]]; then
	return 0 2>/dev/null || exit 0
fi

# -g (global) is mandatory on every declaration so sourcing this file from
# inside a bash function never leaves the data tables function-local while
# accessor functions persist globally.
declare -ga IFA_FAMILY_NAMES=()
declare -gA IFA_FAMILY_BLOCKER_KIND=()
declare -gA IFA_FAMILY_WAIT_STAGE=()
declare -gA IFA_FAMILY_WAIT_KEY=()
declare -gA IFA_FAMILY_SHARED_CELL=()
declare -gA IFA_FAMILY_ANCHOR=()
declare -gA IFA_FAMILY_CELL_KIND=()
declare -gA IFA_FAMILY_DRIVE_FN=()
declare -gA IFA_FAMILY_ASSERT_FN=()
declare -gA IFA_FAMILY_CASSETTE_VAR=()
declare -gA IFA_FAMILY_EXPECTED_VAR=()
declare -gA IFA_FAMILY_SHARED_EXPECTED_VAR=()
declare -gA IFA_FAMILY_RETRY_BASELINE_VAR=()
declare -gA IFA_FAMILY_FAULT_SHARED_DRIVE=()
declare -gA IFA_FAMILY_HANDLER_GO_FILE=()
declare -gA IFA_FAMILY_FAULT_CELLS=()

_ifa_family_registry_lib_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
_ifa_family_registry_repo_root="$(cd "${_ifa_family_registry_lib_dir}/../../.." && pwd)"
_ifa_family_registry_file="${IFA_FAMILY_REGISTRY_FILE:-${_ifa_family_registry_repo_root}/specs/ifa-family-registry.v1.yaml}"

if [[ ! -f "${_ifa_family_registry_file}" ]]; then
	printf 'family-registry.sh: FATAL: declarative registry missing: %s -- refusing to continue with zero registered families\n' \
		"${_ifa_family_registry_file}" >&2
	exit 1
fi

_ifa_family_registry_load_yaml() {
	local registry_path="$1"
	python3 -c '
import json
import sys
from pathlib import Path

path = Path(sys.argv[1])
text = path.read_text(encoding="utf-8")

SCALAR_KEYS = {
    "blocker_kind": "BLOCKER_KIND",
    "wait_stage": "WAIT_STAGE",
    "wait_key": "WAIT_KEY",
    "shared_cell": "SHARED_CELL",
    "anchor": "ANCHOR",
    "cell_kind": "CELL_KIND",
    "drive_fn": "DRIVE_FN",
    "assert_fn": "ASSERT_FN",
    "cassette_var": "CASSETTE_VAR",
    "expected_var": "EXPECTED_VAR",
    "shared_expected_var": "SHARED_EXPECTED_VAR",
    "retry_baseline_var": "RETRY_BASELINE_VAR",
    "fault_shared_drive": "FAULT_SHARED_DRIVE",
    "handler_go_file": "HANDLER_GO_FILE",
}
REQUIRED_KEYS = (
    "blocker_kind",
    "shared_cell",
    "anchor",
    "cell_kind",
    "cassette_var",
    "expected_var",
    "fault_shared_drive",
)
LIST_KEYS = {"fault_cells", "citations"}

def parse_scalar(raw: str, lineno: int) -> str:
    raw = raw.strip()
    if raw.startswith("\""):
        try:
            val = json.loads(raw)
        except json.JSONDecodeError as exc:
            raise ValueError(f"{path}:{lineno}: invalid quoted string: {exc}") from exc
        if not isinstance(val, str):
            raise ValueError(f"{path}:{lineno}: expected string scalar")
        return val
    return raw

version = None
in_families = False
families = []
cur = None
cur_list_key = None

for lineno, raw_line in enumerate(text.splitlines(), 1):
    stripped = raw_line.strip()
    if not stripped or stripped.startswith("#"):
        continue
    if raw_line.startswith("version:"):
        version = parse_scalar(raw_line.split(":", 1)[1], lineno)
        continue
    if raw_line == "families:":
        in_families = True
        continue
    if not in_families:
        raise ValueError(f"{path}:{lineno}: unexpected top-level line: {raw_line}")
    if raw_line.startswith("  - name:"):
        if cur is not None:
            families.append(cur)
        name = parse_scalar(raw_line.split(":", 1)[1], lineno)
        if not name:
            raise ValueError(f"{path}:{lineno}: empty family name")
        cur = {"name": name, "scalars": {}, "fault_cells": [], "citations": []}
        cur_list_key = None
        continue
    if cur is None:
        raise ValueError(f"{path}:{lineno}: field before first family entry: {raw_line}")
    if raw_line.startswith("      - "):
        if cur_list_key is None:
            raise ValueError(f"{path}:{lineno}: list item outside list key")
        cur[cur_list_key].append(parse_scalar(raw_line[8:], lineno))
        continue
    if raw_line.startswith("    ") and not raw_line.startswith("     "):
        key, sep, rest = raw_line[4:].partition(":")
        if not sep:
            raise ValueError(f"{path}:{lineno}: malformed mapping line: {raw_line}")
        key = key.strip()
        rest = rest.strip()
        if key in LIST_KEYS:
            if rest == "[]":
                cur[key] = []
                cur_list_key = None
            elif rest == "":
                cur_list_key = key
            else:
                raise ValueError(f"{path}:{lineno}: unexpected inline list value for {key}")
            continue
        if key not in SCALAR_KEYS:
            raise ValueError(f"{path}:{lineno}: unknown family field: {key}")
        if key in cur["scalars"]:
            cur_name = cur["name"]
            raise ValueError(f"{path}:{lineno}: duplicate field {key} on {cur_name}")
        cur["scalars"][key] = parse_scalar(rest, lineno)
        cur_list_key = None
        continue
    raise ValueError(f"{path}:{lineno}: unsupported indentation or syntax: {raw_line}")

if cur is not None:
    families.append(cur)

if version != "1":
    raise ValueError(f"{path}: expected version \"1\", got {version!r}")
if not families:
    raise ValueError(f"{path}: families list is empty")

seen = set()
out = sys.stdout.buffer
for entry in families:
    name = entry["name"]
    if name in seen:
        raise ValueError(f"{path}: duplicate family {name!r}")
    seen.add(name)
    for req in REQUIRED_KEYS:
        if req not in entry["scalars"]:
            raise ValueError(f"{path}: family {name!r} missing required field {req!r}")
    out.write(f"NAME\x00{name}\x00\x00".encode("utf-8"))
    for yaml_key, table_suffix in SCALAR_KEYS.items():
        if yaml_key in entry["scalars"]:
            val = entry["scalars"][yaml_key]
            out.write(f"{table_suffix}\x00{name}\x00{val}\x00".encode("utf-8"))
    cells = " ".join(entry["fault_cells"])
    out.write(f"FAULT_CELLS\x00{name}\x00{cells}\x00".encode("utf-8"))
' "${registry_path}"
}

_ifa_family_registry_stream="$(mktemp)"
if ! _ifa_family_registry_load_yaml "${_ifa_family_registry_file}" >"${_ifa_family_registry_stream}"; then
	rm -f "${_ifa_family_registry_stream}"
	printf 'family-registry.sh: FATAL: failed to parse %s -- refusing to continue\n' \
		"${_ifa_family_registry_file}" >&2
	exit 1
fi

while IFS= read -r -d '' _ifa_rec_kind && IFS= read -r -d '' _ifa_rec_fam && IFS= read -r -d '' _ifa_rec_val; do
	case "${_ifa_rec_kind}" in
	NAME) IFA_FAMILY_NAMES+=("${_ifa_rec_fam}") ;;
	BLOCKER_KIND) IFA_FAMILY_BLOCKER_KIND["${_ifa_rec_fam}"]="${_ifa_rec_val}" ;;
	WAIT_STAGE) IFA_FAMILY_WAIT_STAGE["${_ifa_rec_fam}"]="${_ifa_rec_val}" ;;
	WAIT_KEY) IFA_FAMILY_WAIT_KEY["${_ifa_rec_fam}"]="${_ifa_rec_val}" ;;
	SHARED_CELL) IFA_FAMILY_SHARED_CELL["${_ifa_rec_fam}"]="${_ifa_rec_val}" ;;
	ANCHOR) IFA_FAMILY_ANCHOR["${_ifa_rec_fam}"]="${_ifa_rec_val}" ;;
	CELL_KIND) IFA_FAMILY_CELL_KIND["${_ifa_rec_fam}"]="${_ifa_rec_val}" ;;
	DRIVE_FN) IFA_FAMILY_DRIVE_FN["${_ifa_rec_fam}"]="${_ifa_rec_val}" ;;
	ASSERT_FN) IFA_FAMILY_ASSERT_FN["${_ifa_rec_fam}"]="${_ifa_rec_val}" ;;
	CASSETTE_VAR) IFA_FAMILY_CASSETTE_VAR["${_ifa_rec_fam}"]="${_ifa_rec_val}" ;;
	EXPECTED_VAR) IFA_FAMILY_EXPECTED_VAR["${_ifa_rec_fam}"]="${_ifa_rec_val}" ;;
	SHARED_EXPECTED_VAR) IFA_FAMILY_SHARED_EXPECTED_VAR["${_ifa_rec_fam}"]="${_ifa_rec_val}" ;;
	RETRY_BASELINE_VAR) IFA_FAMILY_RETRY_BASELINE_VAR["${_ifa_rec_fam}"]="${_ifa_rec_val}" ;;
	FAULT_SHARED_DRIVE) IFA_FAMILY_FAULT_SHARED_DRIVE["${_ifa_rec_fam}"]="${_ifa_rec_val}" ;;
	HANDLER_GO_FILE) IFA_FAMILY_HANDLER_GO_FILE["${_ifa_rec_fam}"]="${_ifa_rec_val}" ;;
	FAULT_CELLS) IFA_FAMILY_FAULT_CELLS["${_ifa_rec_fam}"]="${_ifa_rec_val}" ;;
	*)
		rm -f "${_ifa_family_registry_stream}"
		printf 'family-registry.sh: FATAL: unknown record kind %q from %s\n' "${_ifa_rec_kind}" "${_ifa_family_registry_file}" >&2
		exit 1
		;;
	esac
done <"${_ifa_family_registry_stream}"
rm -f "${_ifa_family_registry_stream}"
unset _ifa_rec_kind _ifa_rec_fam _ifa_rec_val _ifa_family_registry_stream \
	_ifa_family_registry_lib_dir _ifa_family_registry_repo_root _ifa_family_registry_file

if [[ "${#IFA_FAMILY_NAMES[@]}" -eq 0 ]]; then
	printf 'family-registry.sh: FATAL: parsed %s but IFA_FAMILY_NAMES is empty -- refusing to continue with zero registered families\n' \
		"${IFA_FAMILY_REGISTRY_FILE:-specs/ifa-family-registry.v1.yaml}" >&2
	exit 1
fi

ifa_family_registry_names() {
	printf '%s\n' "${IFA_FAMILY_NAMES[@]}"
}

_ifa_family_registry_get() {
	local array_name="$1" family="$2" label="$3"
	local -n arr="${array_name}"
	if [[ -z "${arr[${family}]+x}" ]]; then
		printf '%s: unknown family %q (not a row in specs/ifa-family-registry.v1.yaml)\n' "${label}" "${family}" >&2
		return 1
	fi
	printf '%s' "${arr[${family}]}"
}

ifa_family_blocker_kind()          { _ifa_family_registry_get IFA_FAMILY_BLOCKER_KIND          "$1" ifa_family_blocker_kind; }
ifa_family_wait_stage()            { _ifa_family_registry_get IFA_FAMILY_WAIT_STAGE            "$1" ifa_family_wait_stage; }
ifa_family_wait_key()              { _ifa_family_registry_get IFA_FAMILY_WAIT_KEY              "$1" ifa_family_wait_key; }
ifa_family_shared_cell()           { _ifa_family_registry_get IFA_FAMILY_SHARED_CELL           "$1" ifa_family_shared_cell; }
ifa_family_anchor()                { _ifa_family_registry_get IFA_FAMILY_ANCHOR                "$1" ifa_family_anchor; }
ifa_family_cell_kind()             { _ifa_family_registry_get IFA_FAMILY_CELL_KIND             "$1" ifa_family_cell_kind; }
ifa_family_drive_fn()              { _ifa_family_registry_get IFA_FAMILY_DRIVE_FN              "$1" ifa_family_drive_fn; }
ifa_family_assert_fn()             { _ifa_family_registry_get IFA_FAMILY_ASSERT_FN             "$1" ifa_family_assert_fn; }
ifa_family_cassette_var()          { _ifa_family_registry_get IFA_FAMILY_CASSETTE_VAR          "$1" ifa_family_cassette_var; }
ifa_family_expected_var()          { _ifa_family_registry_get IFA_FAMILY_EXPECTED_VAR          "$1" ifa_family_expected_var; }
ifa_family_shared_expected_var()   { _ifa_family_registry_get IFA_FAMILY_SHARED_EXPECTED_VAR   "$1" ifa_family_shared_expected_var; }
ifa_family_handler_go_file()       { _ifa_family_registry_get IFA_FAMILY_HANDLER_GO_FILE       "$1" ifa_family_handler_go_file; }
ifa_family_retry_baseline_var()    { _ifa_family_registry_get IFA_FAMILY_RETRY_BASELINE_VAR    "$1" ifa_family_retry_baseline_var; }
ifa_family_fault_shared_drive()    { _ifa_family_registry_get IFA_FAMILY_FAULT_SHARED_DRIVE    "$1" ifa_family_fault_shared_drive; }
ifa_family_fault_cells()           { _ifa_family_registry_get IFA_FAMILY_FAULT_CELLS           "$1" ifa_family_fault_cells; }

ifa_family_registry_drive() {
	local family="$1" n="$2" bin_dir="$3" log_dir="$4"
	local drive_fn cassette_var cassette
	drive_fn="$(ifa_family_drive_fn "${family}")" || return 1
	cassette_var="$(ifa_family_cassette_var "${family}")" || return 1
	if [[ -z "${drive_fn}" || -z "${cassette_var}" ]]; then
		printf 'ifa_family_registry_drive: %s has no drive_fn/cassette_var registered (not a determinism-loop family)\n' "${family}" >&2
		return 1
	fi
	cassette="${!cassette_var}"
	if [[ "${family}" == "sql_relationships" ]]; then
		"${drive_fn}" "${n}" "${bin_dir}" "${cassette}" "${log_dir}"
	else
		"${drive_fn}" "n${n}" "${bin_dir}" "${cassette}" "${n}" "${log_dir}"
	fi
}

ifa_family_registry_assert() {
	local family="$1" n="$2" bin_dir="$3"
	local assert_fn expected_var shared_var expected
	assert_fn="$(ifa_family_assert_fn "${family}")" || return 1
	expected_var="$(ifa_family_expected_var "${family}")" || return 1
	if [[ -z "${assert_fn}" || -z "${expected_var}" ]]; then
		printf 'ifa_family_registry_assert: %s has no assert_fn/expected_var registered (not a determinism-loop family)\n' "${family}" >&2
		return 1
	fi
	shared_var="$(ifa_family_shared_expected_var "${family}" 2>/dev/null)" || shared_var=""
	if [[ -n "${shared_var}" ]]; then
		expected_var="${shared_var}"
	fi
	expected="${!expected_var}"
	if [[ "${family}" == "sql_relationships" ]]; then
		"${assert_fn}" "${n}" "${bin_dir}" "${expected}"
	else
		"${assert_fn}" "N=${n}" "${bin_dir}" "${expected}"
	fi
}
