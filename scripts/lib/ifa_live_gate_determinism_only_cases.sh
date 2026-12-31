#!/usr/bin/env bash
# shellcheck shell=bash disable=SC2034
# Determinism-only case data for the real Ifá live-gate registry matcher: paths
# that must retrigger ifa-determinism and must NEVER retrigger
# ifa-fault-injection. Consumed by the loop in
# scripts/tests/test-ifa-determinism-registry-lockstep-cases.sh, and sourced from
# scripts/lib/ifa_live_gate_selector_cases.sh so that loop sees the array
# declared.
#
# Split out of ifa_live_gate_selector_cases.sh at 491 of the blocking 500-line
# cap, the same split ifa_live_gate_negative_cases.sh took at 488 and for the
# same reason. Both halves stay covered by the `scripts/lib/ifa_live_gate_*.sh`
# trigger both live gates carry (#6200), so this file is not dark, and
# ifa_live_gate_selector_cases.sh pins it as a common seam so the matcher
# proves that rather than the sentence asserting it.
#
# This is the mirror image of ifa_live_gate_fault_only_seams: an input landing
# here must not silently broaden the fault registry, which costs a sharded
# Docker matrix (~22 minutes per shard) on every edit it cannot observe.
# Classify by WHERE a file executes, not what its content is about:
# test-ifa-family-registry-derived-pins-cases.sh's subject matter is fault-cell
# blocker semantics, but it only ever runs inside test-verify-ifa-determinism.sh
# (the mirror that sources and calls it), so ifa-determinism is the gate that
# must re-run when it changes.
#
# Scope that honestly: this constrains REGISTRY SELECTION -- what `ci-gates
# select` returns, and therefore what `make pre-pr` runs locally. It does not by
# itself stop CI starting the fault shards; ifa-proofs.yml has one
# workflow-level on.paths and no per-job filter.
ifa_live_gate_determinism_only_seams=(
	'scripts/tests/test-ifa-determinism-*.sh|scripts/tests/test-ifa-determinism-family-cases.sh'
	# Split out of the file immediately above once it crossed the 500-line
	# cap; sourced only by scripts/tests/test-verify-ifa-determinism.sh.
	'scripts/tests/test-ifa-determinism-*.sh|scripts/tests/test-ifa-determinism-maintenance-family-cases.sh'
	'scripts/tests/test-ifa-determinism-*.sh|scripts/tests/test-ifa-determinism-pin-behaviour-cases.sh'
	'scripts/tests/test-ifa-determinism-*.sh|scripts/tests/test-ifa-determinism-registry-lockstep-cases.sh'
	'scripts/tests/test-ifa-determinism-*.sh|scripts/tests/test-ifa-determinism-require-helpers.sh'
	'scripts/tests/test-ifa-determinism-*.sh|scripts/tests/test-ifa-determinism-teeth-cases.sh'
	'scripts/tests/test-ifa-family-registry-*.sh|scripts/tests/test-ifa-family-registry-derived-pins-cases.sh'
	'scripts/lib/ifa_family_registry_pins/**|scripts/lib/ifa_family_registry_pins/code_calls.sh'
	# kubernetes_namespace_environment / iam_instance_profile_role (#6228)
	# carried six determinism-only seams here until #6309 landed the fault
	# cells: the writers, cassettes, and expected-edge sets now select BOTH
	# gates, so they moved to ifa_live_gate_common_seams beside the sibling
	# families. The other seven of the thirteen triggers were already matched
	# on BOTH gates by 'go/tools/internal/ifa/*.go', 'go/internal/reducer/**' and
	# 'scripts/lib/ifa_*_live*.sh' (each with its own seam above).
	# workload_cloud_relationship and kubernetes_correlation
	# (#6228) kept their three each here until the fault trios landed: the
	# cassettes and expected-edge sets moved to ifa_live_gate_common_seams
	# beside the siblings (they are the fault cells' own inputs, so they
	# must retrigger the fault gate too). The Odus stay here: the fault
	# cells drive the committed cassette JSON, never the Odù source, so an
	# Odù-only edit still selects determinism alone -- the same position
	# the iam_can_assume Odù holds.
	# iam_can_assume keeps its Odu seam here with the #6228 fault half: the
	# Odu file selects determinism only (matched by neither fault trigger
	# nor broad fault glob), while its cassette and expected-edge set moved
	# to the common table beside the siblings when the fault cells landed.
	# iam_can_perform's cassette and expected-edge set moved to
	# ifa_live_gate_common_seams when its fault cells landed (#6228 fault
	# half): they are the fault cells' own inputs, so they must retrigger
	# the fault gate too. Its Odù stays here: the fault cells drive the
	# committed cassette JSON, never the Odù source, so an Odù-only edit
	# still selects determinism alone -- the same position the two #6309
	# siblings' Odus hold (matched on determinism by the registry, with no
	# fault trigger naming them).
	# ec2_uses_profile's cassette and expected-edge set moved to
	# ifa_live_gate_common_seams when its fault cells landed (#6228 fault
	# half): they are the fault cells' own inputs, so they must retrigger
	# the fault gate too. Its Odù stays here: the fault cells drive the
	# committed cassette JSON, never the Odù source, so an Odù-only edit
	# still selects determinism alone -- the same position the two #6309
	# siblings' Odus hold (matched on determinism by the registry, with no
	# fault trigger naming them).
	# s3_logs_to's cassette and expected-edge set moved to
	# ifa_live_gate_common_seams when its fault cells landed (#6228 fault
	# half): they are the fault cells' own inputs, so they must retrigger
	# the fault gate too. Its Odù stays here: the fault cells drive the
	# committed cassette JSON, never the Odù source, so an Odù-only edit
	# still selects determinism alone -- the same position the two #6309
	# siblings' Odus hold (matched on determinism by the registry, with no
	# fault trigger naming them).
	# iam_escalation's cassette and expected-edge set moved to
	# ifa_live_gate_common_seams when its fault cells landed (#6228 fault
	# half): they are the fault cells' own inputs, so they must retrigger
	# the fault gate too. Its Odù stays here: the fault cells drive the
	# committed cassette JSON, never the Odù source, so an Odù-only edit
	# still selects determinism alone -- the same position the two #6309
	# siblings' Odus hold (matched on determinism by the registry, with no
	# fault trigger naming them).
	'go/tools/internal/ifa/familyodu/iam_can_assume_family_odu.go|go/tools/internal/ifa/familyodu/iam_can_assume_family_odu.go'
	'go/tools/internal/ifa/familyodu/iam_can_perform_family_odu.go|go/tools/internal/ifa/familyodu/iam_can_perform_family_odu.go'
	'go/tools/internal/ifa/familyodu/workload_cloud_relationship_family_odu.go|go/tools/internal/ifa/familyodu/workload_cloud_relationship_family_odu.go'
	'go/tools/internal/ifa/familyodu/iam_escalation_family_odu.go|go/tools/internal/ifa/familyodu/iam_escalation_family_odu.go'
	'go/tools/internal/ifa/familyodu/authenticates_vault_role_family_odu.go|go/tools/internal/ifa/familyodu/authenticates_vault_role_family_odu.go'
	'go/tools/internal/ifa/familyodu/uses_vault_policy_family_odu.go|go/tools/internal/ifa/familyodu/uses_vault_policy_family_odu.go'
	'go/tools/internal/ifa/familyodu/grants_secret_read_family_odu.go|go/tools/internal/ifa/familyodu/grants_secret_read_family_odu.go'
	'go/tools/internal/ifa/familyodu/built_from_family_odu.go|go/tools/internal/ifa/familyodu/built_from_family_odu.go'
	'go/tools/internal/ifa/familyodu/cloud_resource_container_image_family_odu.go|go/tools/internal/ifa/familyodu/cloud_resource_container_image_family_odu.go'
	'go/tools/internal/ifa/familyodu/crossplane_satisfied_by_family_odu.go|go/tools/internal/ifa/familyodu/crossplane_satisfied_by_family_odu.go'
	'go/tools/internal/ifa/familyodu/derived_from_family_odu.go|go/tools/internal/ifa/familyodu/derived_from_family_odu.go'
	'go/tools/internal/ifa/familyodu/code_interproc_evidence_family_odu.go|go/tools/internal/ifa/familyodu/code_interproc_evidence_family_odu.go'
	'go/tools/internal/ifa/familyodu/code_taint_evidence_family_odu.go|go/tools/internal/ifa/familyodu/code_taint_evidence_family_odu.go'
	'go/tools/internal/ifa/familyodu/observability_coverage_family_odu.go|go/tools/internal/ifa/familyodu/observability_coverage_family_odu.go'
	'go/tools/internal/ifa/familyodu/incident_routing_evidence_family_odu.go|go/tools/internal/ifa/familyodu/incident_routing_evidence_family_odu.go'
	'go/tools/internal/ifa/familyodu/publishes_family_odu.go|go/tools/internal/ifa/familyodu/publishes_family_odu.go'
	'go/tools/internal/ifa/familyodu/runtime_declaration_family_odu.go|go/tools/internal/ifa/familyodu/runtime_declaration_family_odu.go'
	'go/tools/internal/ifa/familyodu/advisory_group_family_odu.go|go/tools/internal/ifa/familyodu/advisory_group_family_odu.go'
	'go/tools/internal/ifa/familyodu/security_group_reachability_family_odu.go|go/tools/internal/ifa/familyodu/security_group_reachability_family_odu.go'
	'go/tools/internal/ifa/familyodu/s3_external_principal_grant_family_odu.go|go/tools/internal/ifa/familyodu/s3_external_principal_grant_family_odu.go'
	'go/tools/internal/ifa/familyodu/ec2_uses_profile_family_odu.go|go/tools/internal/ifa/familyodu/ec2_uses_profile_family_odu.go'
	'go/tools/internal/ifa/familyodu/s3_logs_to_family_odu.go|go/tools/internal/ifa/familyodu/s3_logs_to_family_odu.go'
	'go/tools/internal/ifa/familyodu/kubernetes_correlation_family_odu.go|go/tools/internal/ifa/familyodu/kubernetes_correlation_family_odu.go'
)
