#!/usr/bin/env bash
# shellcheck shell=bash
# Independent hand-derived pins and structural validator for
# specs/ifa-family-registry.v1.yaml and scripts/lib/ifa/family-registry.sh
# (#6147 PR-0, consolidated from 44 per-family pin files in #13648).
#
# HARD RULE #1: every literal in IFA_FAMILY_DERIVED_PINS below is HAND-TYPED
# from the reducer/Cypher/fault-cell source, never generated from or read back
# out of specs/ifa-family-registry.v1.yaml.
#
# HARD RULE #2: totality is checked in BOTH directions against the literal
# table below, never against a directory glob or self-derived list.

# Format: family|blocker_kind|wait_stage|wait_key|shared_cell|cell_kind|anchor
# shellcheck disable=SC2034
IFA_FAMILY_DERIVED_PINS=(
	"sql_relationships|none|handler|sql_relationship_materialization|1|custom|MERGE (source)-[rel:QUERIES_TABLE]->(target)"
	"code_calls|shared_intent_lock|handler|code_call_materialization|1|generic|MERGE (source)-[rel:CALLS]->(target)"
	"documentation_edges|ack_barrier|handler|documentation_materialization|1|custom|MERGE (section)-[rel:DOCUMENTS]->(target)"
	"rationale_edges|shared_intent_lock|handler|rationale_materialization|1|generic|MERGE (rationale)-[rel:EXPLAINS]->(target)"
	"deployable_unit_edges|table_lock:admission_decisions|handler|deployable_unit_correlation|0|custom|MERGE (source_repo)-[rel:CORRELATES_DEPLOYABLE_UNIT]->(deployment_repo)"
	"codeowners_ownership_edges|table_lock:fact_records|handler|codeowners_ownership|1|custom|MERGE (repo)-[rel:DECLARES_CODEOWNER {pattern: row.pattern, source_path: row.source_path}]->(team)"
	"inheritance_edges|shared_intent_lock|handler|inheritance_materialization|1|generic|MERGE (child)-[rel:INHERITS]->(parent)"
	"repo_dependency|shared_intent_lock|handler|deployment_mapping|0|custom|MERGE (source_repo)-[rel:DEPENDS_ON]->(target_repo)"
	"submodule_pin_edges|table_lock:fact_records|handler|submodule_pin|1|custom|MERGE (parent)-[rel:PINS_SUBMODULE {path: row.submodule_path}]->(target)"
	"shell_exec|shared_intent_lock|handler|shell_exec_materialization|1|generic|MERGE (source)-[rel:EXECUTES_SHELL]->(target)"
	"workload_dependency|table_lock:fact_records|handler|workload_materialization|0|custom|MERGE (source)-[rel:DEPENDS_ON {identity_key: 'canonical'}]->(target)"
	"handles_route|runner_lease_hold|runner|handles_route|1|custom|MERGE (f)-[rel:HANDLES_ROUTE]->(e)"
	"runs_in|runner_lease_hold|runner|runs_in|1|custom|MERGE (func)-[rel:RUNS_IN]->(workload)"
	"invokes_cloud_action|runner_lease_hold|runner|invokes_cloud_action|1|custom|MERGE (func)-[rel:INVOKES_CLOUD_ACTION]->(action)"
	"kubernetes_namespace_environment|table_lock:fact_records|handler|kubernetes_namespace_materialization|1|custom|MERGE (n)-[env_rel:TARGETS_ENVIRONMENT]->(env)"
	"iam_instance_profile_role|table_lock:fact_records|handler|iam_instance_profile_role_materialization|1|custom|MERGE (profile)-[rel:HAS_ROLE]->(role)"
	"iam_can_assume|table_lock:fact_records|handler|iam_can_assume_materialization|1|custom|MERGE (principal)-[rel:CAN_ASSUME]->(role)"
	"iam_can_perform|table_lock:fact_records|handler|iam_can_perform_materialization|1|custom|MERGE (p)-[rel:CAN_PERFORM]->(r)"
	"workload_cloud_relationship|table_lock:fact_records|handler|workload_cloud_relationship_materialization|1|custom|MERGE (instance)-[rel:USES]->(resource)"
	"iam_escalation|table_lock:fact_records|handler|iam_escalation_materialization|1|custom|MERGE (p)-[rel:CAN_ESCALATE_TO]->(t)"
	"ec2_uses_profile|table_lock:fact_records|handler|ec2_uses_profile_materialization|1|custom|MERGE (source)-[rel:USES_PROFILE]->(target)"
	"s3_logs_to|table_lock:fact_records|handler|s3_logs_to_materialization|1|custom|MERGE (source)-[rel:LOGS_TO]->(target)"
	"kubernetes_correlation|table_lock:fact_records|handler|kubernetes_correlation_materialization|1|custom|MERGE (w)-[rel:RUNS_IMAGE]->(img)"
	"authenticates_vault_role|table_lock:fact_records|handler|secrets_iam_graph_projection|1|custom|MERGE (s)-[rel:SECRETS_IAM_AUTHENTICATES_TO_VAULT_ROLE]->(v)"
	"cloud_resource|table_lock:fact_records|handler|aws_relationship_materialization|1|custom|MERGE (source)-[rel:AWS_lambda_function_uses_execution_role]->(target)"
	"semantic_entity_containment|table_lock:fact_records|handler|semantic_entity_materialization|1|custom|MERGE (f)-[rel:CONTAINS]->(n)"
	"uses_vault_policy|statement_hold|statement|secrets_iam_graph_projection|1|custom|MERGE (v)-[rel:SECRETS_IAM_USES_VAULT_POLICY]->(p)"
	"built_from|table_lock:fact_records|handler|container_image_identity|1|custom|MERGE (img)-[rel:BUILT_FROM"
	"grants_secret_read|statement_hold|statement|secrets_iam_graph_projection|1|custom|MERGE (p)-[rel:SECRETS_IAM_GRANTS_SECRET_READ]->(s)"
	"cloud_resource_container_image|table_lock:fact_records|handler|aws_cloud_image_materialization|1|custom|MERGE (source)-[rel:AWS_lambda_function_uses_image]->(target)"
	"crossplane_satisfied_by|table_lock:fact_records|handler|crossplane_satisfied_by_materialization|1|custom|MERGE (claim)-[rel:SATISFIED_BY]->(xrd)"
	"derived_from|statement_hold|statement|container_image_identity|1|custom|MERGE (img)-[rel:DERIVED_FROM"
	"code_interproc_evidence|table_lock:fact_records|handler|code_interproc_evidence|1|custom|MERGE (s)-[rel:TAINT_FLOWS_TO"
	"code_taint_evidence|table_lock:fact_records|handler|code_taint_evidence|1|custom|MERGE (f)-[rel:HAS_TAINT_EVIDENCE]->(ev)"
	"observability_coverage|table_lock:fact_records|handler|observability_coverage_materialization|1|custom|MERGE (obs)-[rel:AWS_COVERS_"
	"incident_routing_evidence|table_lock:fact_records|handler|incident_routing_materialization|1|custom|MERGE (incident)-[rel:HAS_"
	"publishes|table_lock:fact_records|handler|package_source_correlation|1|custom|MERGE (repo)-[rel:PUBLISHES"
	"assumes_iam_role|statement_hold|statement|secrets_iam_graph_projection|1|custom|MERGE (s)-[rel:SECRETS_IAM_ASSUMES_IAM_ROLE]->(c)"
	"runtime_declaration|table_lock:fact_records|handler|runtime_declaration_projection|1|custom|MERGE (repo)-[rel:DECLARES_RUNTIME]->(d)"
	"security_group_rule_endpoint|statement_hold|statement|security_group_reachability_materialization|1|custom|MERGE (rule)-[rel:TO]->(target)"
	"security_group_sg_rule|table_lock:fact_records|handler|security_group_reachability_materialization|1|custom|MERGE (sg)-[rel:ALLOWS_"
	"s3_external_principal_grant|table_lock:fact_records|handler|s3_external_principal_grant_materialization|1|custom|MERGE (source)-[rel:GRANTS_ACCESS_TO]->(principal)"
	"uses_service_account|statement_hold|statement|secrets_iam_graph_projection|1|custom|MERGE (w)-[rel:SECRETS_IAM_USES_SERVICE_ACCOUNT]->(s)"
	"advisory_group|table_lock:fact_records|handler|advisory_group_projection|0|custom|MERGE (r)-[e:AFFECTED_BY {package_id: row.package_id}]->(g)"
)

ifa_family_registry_pins_lookup_families()     { ifa_family_registry_names; }
ifa_family_registry_pins_lookup_blocker_kind() { ifa_family_blocker_kind "$1"; }
ifa_family_registry_pins_lookup_wait_stage()   { ifa_family_wait_stage "$1"; }
ifa_family_registry_pins_lookup_wait_key()     { ifa_family_wait_key "$1"; }
ifa_family_registry_pins_lookup_anchor()       { ifa_family_anchor "$1"; }
ifa_family_registry_pins_lookup_shared_cell()  { ifa_family_shared_cell "$1"; }
ifa_family_registry_pins_lookup_cell_kind()    { ifa_family_cell_kind "$1"; }

run_ifa_family_registry_pins_cases() {
	[[ -n "${registry_family_lib:-}" ]] \
		|| fail "run_ifa_family_registry_pins_cases: caller did not set \${registry_family_lib}"
	[[ -f "${registry_family_lib}" ]] \
		|| fail "\${registry_family_lib} (${registry_family_lib}) does not exist"
	local registry_spec="${repo_root}/specs/ifa-family-registry.v1.yaml"
	[[ -f "${registry_spec}" ]] \
		|| fail "declarative family registry spec missing: ${registry_spec}"

	# Fail-closed loader proofs: missing or empty YAML must exit non-zero in a
	# fresh shell (uncontaminated by an earlier source in this process).
	local scratch_dir
	scratch_dir="$(mktemp -d -t ifa-fam-reg-red.XXXXXX)"
	if bash -c 'IFA_FAMILY_REGISTRY_FILE="$1" source "$2"' _ "${scratch_dir}/missing.yaml" "${registry_family_lib}" >/dev/null 2>&1; then
		rm -rf "${scratch_dir}"
		fail "family-registry.sh did not fail closed on missing YAML file"
	fi
	printf 'version: "1"\nfamilies:\n' >"${scratch_dir}/empty.yaml"
	if bash -c 'IFA_FAMILY_REGISTRY_FILE="$1" source "$2"' _ "${scratch_dir}/empty.yaml" "${registry_family_lib}" >/dev/null 2>&1; then
		rm -rf "${scratch_dir}"
		fail "family-registry.sh did not fail closed on empty families YAML"
	fi
	rm -rf "${scratch_dir}"

	# shellcheck source=/dev/null
	source "${registry_family_lib}"
	local accessor
	for accessor in ifa_family_registry_names ifa_family_blocker_kind ifa_family_wait_stage \
		ifa_family_wait_key ifa_family_anchor ifa_family_shared_cell ifa_family_cell_kind ifa_family_fault_cells; do
		declare -F "${accessor}" >/dev/null \
			|| fail "${registry_family_lib} does not define ${accessor}"
	done

	local row family pin_blocker pin_stage pin_key pin_shared pin_cell_kind pin_anchor value
	declare -A ifa_family_pins_names_set=()

	for row in "${IFA_FAMILY_DERIVED_PINS[@]}"; do
		IFS='|' read -r family pin_blocker pin_stage pin_key pin_shared pin_cell_kind pin_anchor <<<"${row}"
		[[ -n "${family}" && -n "${pin_blocker}" && -n "${pin_anchor}" ]] \
			|| fail "malformed pin entry: ${row}"
		ifa_family_pins_names_set["${family}"]=1

		value="$(ifa_family_registry_pins_lookup_blocker_kind "${family}")" \
			|| fail "family registry totality: pinned family '${family}' is not declared by ${registry_family_lib}"
		[[ "${value}" == "${pin_blocker}" ]] \
			|| fail "family registry blocker_kind mismatch for '${family}': registry declares '${value}', pin is '${pin_blocker}'"

		if [[ -z "${pin_stage}" ]]; then
			if value="$(ifa_family_registry_pins_lookup_wait_stage "${family}" 2>/dev/null)"; then
				fail "family registry wait_stage mismatch for '${family}': expected absent (kill-less), registry declares '${value}'"
			fi
		else
			value="$(ifa_family_registry_pins_lookup_wait_stage "${family}")" \
				|| fail "family registry totality: '${family}' missing wait_stage"
			[[ "${value}" == "${pin_stage}" ]] \
				|| fail "family registry wait_stage mismatch for '${family}': registry declares '${value}', pin is '${pin_stage}'"
		fi

		if [[ -z "${pin_key}" ]]; then
			if value="$(ifa_family_registry_pins_lookup_wait_key "${family}" 2>/dev/null)"; then
				fail "family registry wait_key mismatch for '${family}': expected absent (kill-less), registry declares '${value}'"
			fi
		else
			value="$(ifa_family_registry_pins_lookup_wait_key "${family}")" \
				|| fail "family registry totality: '${family}' missing wait_key"
			[[ "${value}" == "${pin_key}" ]] \
				|| fail "family registry wait_key mismatch for '${family}': registry declares '${value}', pin is '${pin_key}'"
		fi

		value="$(ifa_family_registry_pins_lookup_anchor "${family}")" \
			|| fail "family registry totality: '${family}' missing anchor"
		[[ "${value}" == "${pin_anchor}" ]] \
			|| fail "family registry anchor mismatch for '${family}': registry declares '${value}', pin is '${pin_anchor}'"

		value="$(ifa_family_registry_pins_lookup_shared_cell "${family}")" \
			|| fail "family registry totality: '${family}' missing shared_cell"
		[[ "${value}" == "${pin_shared}" ]] \
			|| fail "family registry shared_cell mismatch for '${family}': registry declares '${value}', pin is '${pin_shared}'"

		value="$(ifa_family_registry_pins_lookup_cell_kind "${family}")" \
			|| fail "family registry totality: '${family}' missing cell_kind"
		[[ "${value}" == "${pin_cell_kind}" ]] \
			|| fail "family registry cell_kind mismatch for '${family}': registry declares '${value}', pin is '${pin_cell_kind}'"
	done

	declare -A ifa_family_pins_seen_in_registry_enum=()
	while IFS= read -r family; do
		[[ -n "${family}" ]] || continue
		ifa_family_pins_seen_in_registry_enum["${family}"]=1
		[[ -n "${ifa_family_pins_names_set[${family}]+set}" ]] \
			|| fail "family registry totality: ${registry_spec} declares '${family}' which has no entry in IFA_FAMILY_DERIVED_PINS"
	done < <(ifa_family_registry_pins_lookup_families)

	for family in "${!ifa_family_pins_names_set[@]}"; do
		[[ -n "${ifa_family_pins_seen_in_registry_enum[${family}]+set}" ]] \
			|| fail "family registry totality: pin '${family}' is no longer declared by ${registry_spec}"
	done

	# Verify every repo path listed under citations: in specs/ifa-family-registry.v1.yaml
	# exists on disk, and preserve key wiring/citation checks formerly split across
	# test_wiring_refs.py and per-family row/pin comments.
	python3 -c '
import sys
from pathlib import Path

root = Path(sys.argv[1])
spec = Path(sys.argv[2])
text = spec.read_text(encoding="utf-8")

cur = None
in_citations = False
citations_by_family = {}
for raw in text.splitlines():
    if raw.startswith("  - name:"):
        cur = raw.split(":", 1)[1].strip()
        citations_by_family[cur] = []
        in_citations = False
    elif raw == "    citations:":
        in_citations = True
    elif raw.startswith("      - ") and in_citations and cur:
        citations_by_family[cur].append(raw[8:].strip().strip("\""))
    elif raw.startswith("    ") and not raw.startswith("      "):
        in_citations = False

missing = []
for fam, cites in citations_by_family.items():
    if not cites:
        missing.append(f"{fam}: empty citations list")
    for rel in cites:
        if not (root / rel).is_file():
            missing.append(f"{fam}: cited path does not exist: {rel}")

secrets_iam_wiring = "go/internal/app/reducer/handlers/secrets_iam_graph_wiring.go"
retired_secrets_iam_wiring = "go/cmd/reducer/secrets_iam_graph_wiring.go"
fault_wiring = "go/internal/app/reducer/ifa/fault_wiring.go"
for p in (secrets_iam_wiring, fault_wiring):
    if not (root / p).is_file():
        missing.append(f"required wiring file missing: {p}")
if retired_secrets_iam_wiring in text:
    missing.append(f"registry still references retired path {retired_secrets_iam_wiring}")
for fam in ("authenticates_vault_role", "uses_vault_policy", "grants_secret_read", "assumes_iam_role", "uses_service_account"):
    if secrets_iam_wiring not in citations_by_family.get(fam, []):
        missing.append(f"{fam}: missing citation {secrets_iam_wiring}")

if "go/internal/storage/postgres/supply/winners/advisory_group_reader.go" not in citations_by_family.get("advisory_group", []):
    missing.append("advisory_group: missing supply/winners/advisory_group_reader.go citation")
if not any(c.startswith("go/internal/projector/container/") for c in citations_by_family.get("built_from", [])):
    missing.append("built_from: missing go/internal/projector/container/ citation")
if "go/internal/storage/cypher/edge/writer/kubernetes/correlation/writer.go" not in citations_by_family.get("kubernetes_correlation", []):
    missing.append("kubernetes_correlation: missing edge/writer/kubernetes/correlation/writer.go citation")
if "go/internal/storage/postgres/code/valueflow/interproc_evidence_loader.go" not in citations_by_family.get("code_interproc_evidence", []):
    missing.append("code_interproc_evidence: missing code/valueflow/interproc_evidence_loader.go citation")
if "go/internal/storage/postgres/code/valueflow/taint_evidence_loader.go" not in citations_by_family.get("code_taint_evidence", []):
    missing.append("code_taint_evidence: missing code/valueflow/taint_evidence_loader.go citation")

if missing:
    for item in missing:
        print(item, file=sys.stderr)
    sys.exit(1)
' "${repo_root}" "${registry_spec}" || fail "declarative family registry citation/wiring check failed"

	# Verify fault_cells declared in specs/ifa-family-registry.v1.yaml align with
	# IFA_FAULT_FAMILY_CELLS in scripts/lib/ifa/fault-path-rules.sh.
	# shellcheck source=scripts/lib/ifa/fault-path-rules.sh
	source "${repo_root}/scripts/lib/ifa/fault-path-rules.sh"
	local cells expected_cells
	for family in "${!ifa_family_pins_names_set[@]}"; do
		cells="$(ifa_family_fault_cells "${family}")" \
			|| fail "fault_cells missing for '${family}'"
		[[ -n "${cells}" ]] || fail "fault_cells empty for '${family}'"
		case "${family}" in
		handles_route | runs_in | invokes_cloud_action)
			expected_cells="${IFA_FAULT_FAMILY_CELLS[symbol_runtime]}"
			local cell
			for cell in ${cells}; do
				[[ " ${expected_cells} " == *" ${cell} "* ]] \
					|| fail "fault_cells for '${family}' names '${cell}', not in IFA_FAULT_FAMILY_CELLS[symbol_runtime]"
			done
			;;
		*)
			expected_cells="${IFA_FAULT_FAMILY_CELLS[${family}]:-}"
			[[ "${cells}" == "${expected_cells}" ]] \
				|| fail "fault_cells mismatch for '${family}': registry='${cells}', fault-path-rules='${expected_cells}'"
			;;
		esac
	done

	printf 'family registry pins: %d families checked (blocker_kind, wait_stage, wait_key, anchor, shared_cell, cell_kind, fault_cells, citations) against %s, totality confirmed both directions\n' \
		"${#IFA_FAMILY_DERIVED_PINS[@]}" "${registry_spec}"
}

run_ifa_family_registry_fixture_wiring_cases() {
	[[ -n "${registry_family_lib:-}" ]] \
		|| fail "run_ifa_family_registry_fixture_wiring_cases: caller did not set \${registry_family_lib}"
	[[ -n "${fixtures_lib:-}" ]] \
		|| fail "run_ifa_family_registry_fixture_wiring_cases: caller did not set \${fixtures_lib}"
	[[ -f "${fixtures_lib}" ]] \
		|| fail "\${fixtures_lib} (${fixtures_lib}) does not exist"
	# shellcheck source=/dev/null
	source "${registry_family_lib}"
	# shellcheck source=/dev/null
	source "${fixtures_lib}"

	local family cassette_var expected_var shared_var handler_go_file checked=0
	while IFS= read -r family; do
		[[ -n "${family}" ]] || continue
		checked=$((checked + 1))

		cassette_var="$(ifa_family_cassette_var "${family}")" \
			|| fail "fixture wiring: '${family}' has no CASSETTE_VAR declared"
		[[ -n "${cassette_var}" && -n "${!cassette_var+set}" && -n "${!cassette_var}" ]] \
			|| fail "fixture wiring: '${family}' CASSETTE_VAR '${cassette_var}' unset or empty in ${fixtures_lib}"
		[[ -f "${!cassette_var}" ]] \
			|| fail "fixture wiring: '${family}' cassette missing on disk: ${!cassette_var}"

		expected_var="$(ifa_family_expected_var "${family}")" \
			|| fail "fixture wiring: '${family}' has no EXPECTED_VAR declared"
		[[ -n "${expected_var}" && -n "${!expected_var+set}" && -n "${!expected_var}" ]] \
			|| fail "fixture wiring: '${family}' EXPECTED_VAR '${expected_var}' unset or empty in ${fixtures_lib}"
		[[ -f "${!expected_var}" ]] \
			|| fail "fixture wiring: '${family}' expected-edge set missing on disk: ${!expected_var}"
		[[ "${!expected_var}" == */go/tools/internal/ifa/* ]] \
			|| fail "fixture wiring: '${family}' expected-edge set must live under go/tools/internal/ifa/: ${!expected_var}"

		if shared_var="$(ifa_family_shared_expected_var "${family}" 2>/dev/null)"; then
			[[ -n "${shared_var}" && -n "${!shared_var+set}" && -n "${!shared_var}" ]] \
				|| fail "fixture wiring: '${family}' SHARED_EXPECTED_VAR '${shared_var}' unset or empty"
			[[ -f "${!shared_var}" ]] \
				|| fail "fixture wiring: '${family}' shared expected-edge set missing on disk: ${!shared_var}"
		fi

		if handler_go_file="$(ifa_family_handler_go_file "${family}" 2>/dev/null)"; then
			[[ -n "${handler_go_file}" ]] \
				|| fail "fixture wiring: '${family}' declares an empty handler_go_file"
			[[ -f "${repo_root}/${handler_go_file}" ]] \
				|| fail "fixture wiring: '${family}' handler_go_file missing on disk: ${handler_go_file}"
		fi
	done < <(ifa_family_registry_names)

	[[ "${checked}" -ge 5 ]] \
		|| fail "fixture wiring: checked only ${checked} family/ies; ifa_family_registry_names discovery has collapsed"

	printf 'fixture wiring: %d family/ies confirmed CASSETTE_VAR/EXPECTED_VAR/handler_go_file resolve on disk\n' "${checked}"
}
