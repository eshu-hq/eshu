#!/usr/bin/env bash
# shellcheck shell=bash disable=SC2034
# Slice C/D live-leaf common seams (#6228), split out of
# scripts/lib/ifa/live-gate-selector-cases.sh when that file reached 507 of
# the blocking 500-line cap. Fourth split, same mechanism as the
# negative/determinism-only/fault-only splits above it: variable-path source
# plus an rg pin in the parent, because go/tools/internal/cigates/scripttrigger.go's
# sourced-to-triggered drift walk cannot resolve the path, so nothing else
# would notice the source line being deleted. Unlike those three splits this
# module APPENDS to the parent's ifa_live_gate_common_seams array instead of
# declaring its own: the entries are common (both live gates) by the same
# per-path-type division that put them in the common table, and a second
# array would need a second consumer loop for no additional precision. A
# deleted source leaves the registry lockstep loop iterating without these
# eight seams, which is exactly what the parent's rg pin fails closed on.

# built_from (#6228 slice C live leaf): writer, cassette, expected-edge set,
# and cells are new common seams beside the siblings; the Odù stays in the
# determinism-only table (the fault cells drive the committed cassette JSON,
# never the Odù source).
ifa_live_gate_common_seams+=(
	'go/internal/storage/cypher/edge/writer/provenance/writer.go|go/internal/storage/cypher/edge/writer/provenance/writer.go'
	'testdata/cassettes/builtfrom/**|testdata/cassettes/builtfrom/ifa-built-from-family.json'
	'go/tools/internal/ifa/testdata/builtfrom/**|go/tools/internal/ifa/testdata/builtfrom/ifa-built-from-family-expected-edges.json'
	'scripts/lib/ifa/fault-injection-built-from-cells.sh|scripts/lib/ifa/fault-injection-built-from-cells.sh'
)
# cloud_resource_container_image (#6228 slice D live leaf): writer,
# cassette, expected-edge set, and cells are new common seams beside the
# siblings; the Odù stays in the determinism-only table (the fault cells
# drive the committed cassette JSON, never the Odù source).
ifa_live_gate_common_seams+=(
	'go/internal/storage/cypher/cloud/aws/image/container_edge_writer.go|go/internal/storage/cypher/cloud/aws/image/container_edge_writer.go'
	'testdata/cassettes/cloudresourcecontainerimage/**|testdata/cassettes/cloudresourcecontainerimage/ifa-cloud-resource-container-image-family.json'
	'go/tools/internal/ifa/testdata/cloudresourcecontainerimage/**|go/tools/internal/ifa/testdata/cloudresourcecontainerimage/ifa-cloud-resource-container-image-family-expected-edges.json'
	'scripts/lib/ifa/fault-injection-cloud-resource-container-image-cells.sh|scripts/lib/ifa/fault-injection-cloud-resource-container-image-cells.sh'
)
# crossplane_satisfied_by (#6228 crossplane live leaf): writer,
# cassette, expected-edge set, and cells are new common seams beside the
# siblings; the Odù stays in the determinism-only table (the fault cells
# drive the committed cassette JSON, never the Odù source).
ifa_live_gate_common_seams+=(
	'go/internal/storage/cypher/canonical/crossplane/edges.go|go/internal/storage/cypher/canonical/crossplane/edges.go'
	'testdata/cassettes/crossplanesatisfiedby/**|testdata/cassettes/crossplanesatisfiedby/ifa-crossplane-satisfied-by-family.json'
	'go/tools/internal/ifa/testdata/crossplanesatisfiedby/**|go/tools/internal/ifa/testdata/crossplanesatisfiedby/ifa-crossplane-satisfied-by-family-expected-edges.json'
	'scripts/lib/ifa/fault-injection-crossplane-satisfied-by-cells.sh|scripts/lib/ifa/fault-injection-crossplane-satisfied-by-cells.sh'
)
# derived_from + code_interproc_evidence + code_taint_evidence (#6228
# derived_from, code_interproc_evidence, and code_taint_evidence live
# leaves): writer,
# cassette, expected-edge set, and cells are new common seams beside the
# siblings; the Odù stays in the determinism-only table (the fault cells
# drive the committed cassette JSON, never the Odù source).
ifa_live_gate_common_seams+=(
	'go/internal/storage/cypher/edge/writer/provenance/derived_from.go|go/internal/storage/cypher/edge/writer/provenance/derived_from.go'
	'testdata/cassettes/derivedfrom/**|testdata/cassettes/derivedfrom/ifa-derived-from-family.json'
	'go/tools/internal/ifa/testdata/derivedfrom/**|go/tools/internal/ifa/testdata/derivedfrom/ifa-derived-from-family-expected-edges.json'
	'scripts/lib/ifa/fault-injection-derived-from-cells.sh|scripts/lib/ifa/fault-injection-derived-from-cells.sh'
)
# observability_coverage (#6228 observability_coverage live leaf): writer,
# cassette, expected-edge set, and cells are new common seams beside the
# siblings; the Odù stays in the determinism-only table (the fault cells
# drive the committed cassette JSON, never the Odù source).
ifa_live_gate_common_seams+=(
	'go/internal/storage/cypher/edge/writer/observability/coverage.go|go/internal/storage/cypher/edge/writer/observability/coverage.go'
	'testdata/cassettes/obscoverage/**|testdata/cassettes/obscoverage/ifa-observability-coverage-family.json'
	'go/tools/internal/ifa/testdata/obscoverage/**|go/tools/internal/ifa/testdata/obscoverage/ifa-observability-coverage-family-expected-edges.json'
	'scripts/lib/ifa/fault-injection-observability-coverage-cells.sh|scripts/lib/ifa/fault-injection-observability-coverage-cells.sh'
)
ifa_live_gate_common_seams+=(
	'go/internal/storage/cypher/edge/writer/code/evidence/interproc.go|go/internal/storage/cypher/edge/writer/code/evidence/interproc.go'
	'testdata/cassettes/codeinterproc/**|testdata/cassettes/codeinterproc/ifa-code-interproc-evidence-family.json'
	'go/tools/internal/ifa/testdata/codeinterproc/**|go/tools/internal/ifa/testdata/codeinterproc/ifa-code-interproc-evidence-family-expected-edges.json'
	'scripts/lib/ifa/fault-injection-code-interproc-evidence-cells.sh|scripts/lib/ifa/fault-injection-code-interproc-evidence-cells.sh'
)
ifa_live_gate_common_seams+=(
	'go/internal/storage/cypher/edge/writer/code/evidence/taint.go|go/internal/storage/cypher/edge/writer/code/evidence/taint.go'
	'testdata/cassettes/codetaint/**|testdata/cassettes/codetaint/ifa-code-taint-evidence-family.json'
	'go/tools/internal/ifa/testdata/codetaint/**|go/tools/internal/ifa/testdata/codetaint/ifa-code-taint-evidence-family-expected-edges.json'
	'scripts/lib/ifa/fault-injection-code-taint-evidence-cells.sh|scripts/lib/ifa/fault-injection-code-taint-evidence-cells.sh'
)
# incident_routing_evidence (#6228 incident_routing_evidence live leaf):
# writer, cassette, expected-edge set, and cells are new common seams
# beside the siblings; the Odù stays in the determinism-only table (the
# fault cells drive the committed cassette JSON, never the Odù source).
ifa_live_gate_common_seams+=(
	'go/internal/storage/cypher/edge/writer/incident/routing.go|go/internal/storage/cypher/edge/writer/incident/routing.go'
	'testdata/cassettes/incidentrouting/**|testdata/cassettes/incidentrouting/ifa-incident-routing-evidence-family.json'
	'go/tools/internal/ifa/testdata/incidentroutingevidence/**|go/tools/internal/ifa/testdata/incidentroutingevidence/ifa-incident-routing-evidence-family-expected-edges.json'
	'scripts/lib/ifa/fault-injection-incident-routing-evidence-cells.sh|scripts/lib/ifa/fault-injection-incident-routing-evidence-cells.sh'
# publishes (#6228 publishes live leaf): cassette, expected-edge set, and
# cells are new common seams beside the siblings; the Odù stays in the
# determinism-only table (the fault cells drive the committed cassette JSON,
# never the Odù source). No writer seam: the provenance.go templates this
# family writes through are already a common seam under built_from above
# (same file), mirroring the uses_vault_policy precedent in the parent.
	'testdata/cassettes/publishes/**|testdata/cassettes/publishes/ifa-publishes-family.json'
	'go/tools/internal/ifa/testdata/publishes/**|go/tools/internal/ifa/testdata/publishes/ifa-publishes-family-expected-edges.json'
	'scripts/lib/ifa/fault-injection-publishes-cells.sh|scripts/lib/ifa/fault-injection-publishes-cells.sh'
)
# runtime_declaration (#6228 runtime_declaration live leaf): writer,
# cassette, expected-edge set, and cells are new common seams beside the
# siblings; the Odù stays in the determinism-only table (the fault cells
# drive the committed cassette JSON, never the Odù source).
ifa_live_gate_common_seams+=(
	'go/internal/storage/cypher/edge/writer/runtime/declaration/writer.go|go/internal/storage/cypher/edge/writer/runtime/declaration/writer.go'
	'testdata/cassettes/runtimedeclaration/**|testdata/cassettes/runtimedeclaration/ifa-runtime-declaration-family.json'
	'go/tools/internal/ifa/testdata/runtimedeclaration/**|go/tools/internal/ifa/testdata/runtimedeclaration/ifa-runtime-declaration-family-expected-edges.json'
	'scripts/lib/ifa/fault-injection-runtime-declaration-cells.sh|scripts/lib/ifa/fault-injection-runtime-declaration-cells.sh'
)
# advisory_group (#10466): writer, cassette, expected-edge set, and cells
# are new common seams beside the siblings; the Odù stays in the
# determinism-only table (the fault cells drive the committed cassette
# JSON, never the Odù source).
ifa_live_gate_common_seams+=(
	'go/internal/storage/cypher/edge/writer/advisory/group.go|go/internal/storage/cypher/edge/writer/advisory/group.go'
	'testdata/cassettes/advisorygroup/**|testdata/cassettes/advisorygroup/ifa-advisory-group-family.json'
	'go/tools/internal/ifa/testdata/advisorygroup/**|go/tools/internal/ifa/testdata/advisorygroup/ifa-advisory-group-family-expected-edges.json'
	'scripts/lib/ifa/fault-injection-advisory-group-cells.sh|scripts/lib/ifa/fault-injection-advisory-group-cells.sh'
)
# security_group_sg_rule + security_group_rule_endpoint (#6228 secgroup-pair
# live leaf): writer, ONE shared cassette, TWO expected-edge sets, and TWO
# cell files are new common seams beside the siblings; the Odù stays in the
# determinism-only table (the fault cells drive the committed cassette JSON,
# never the Odù source).
ifa_live_gate_common_seams+=(
	'go/internal/storage/cypher/cloud/aws/security/group/security_reachability_edge_writer.go|go/internal/storage/cypher/cloud/aws/security/group/security_reachability_edge_writer.go'
	'testdata/cassettes/securitygroup/**|testdata/cassettes/securitygroup/ifa-security-group-reachability-family.json'
	'go/tools/internal/ifa/testdata/securitygroup/**|go/tools/internal/ifa/testdata/securitygroup/ifa-security-group-sg-rule-family-expected-edges.json'
	'go/tools/internal/ifa/testdata/securitygroup/**|go/tools/internal/ifa/testdata/securitygroup/ifa-security-group-rule-endpoint-family-expected-edges.json'
	'scripts/lib/ifa/fault-injection-security-group-sg-rule-cells.sh|scripts/lib/ifa/fault-injection-security-group-sg-rule-cells.sh'
	'scripts/lib/ifa/fault-injection-security-group-rule-endpoint-cells.sh|scripts/lib/ifa/fault-injection-security-group-rule-endpoint-cells.sh'
)
# s3_external_principal_grant (#6228 s3-grant live leaf): writer, cassette,
# expected-edge set, and cells are new common seams beside the siblings;
# the Odù stays in the determinism-only table (the fault cells drive the
# committed cassette JSON, never the Odù source).
ifa_live_gate_common_seams+=(
	'go/internal/storage/cypher/cloud/aws/s3/external_principal_grant_writer.go|go/internal/storage/cypher/cloud/aws/s3/external_principal_grant_writer.go'
	'testdata/cassettes/s3grant/**|testdata/cassettes/s3grant/ifa-s3-external-principal-grant-family.json'
	'go/tools/internal/ifa/testdata/s3grant/**|go/tools/internal/ifa/testdata/s3grant/ifa-s3-external-principal-grant-family-expected-edges.json'
	'scripts/lib/ifa/fault-injection-s3-external-principal-grant-cells.sh|scripts/lib/ifa/fault-injection-s3-external-principal-grant-cells.sh'
)
# kubernetes_correlation (#6228 fault trio): writer, cassette, expected-edge
# set, and cells are new common seams beside the siblings; the Odù stays in
# the determinism-only table (the fault cells drive the committed cassette
# JSON, never the Odù source).
ifa_live_gate_common_seams+=(
	'go/internal/storage/cypher/edge/writer/kubernetes/correlation/writer.go|go/internal/storage/cypher/edge/writer/kubernetes/correlation/writer.go'
	'testdata/cassettes/kubernetescorrelation/**|testdata/cassettes/kubernetescorrelation/ifa-kubernetes-correlation-family.json'
	'go/tools/internal/ifa/testdata/kubernetescorrelation/**|go/tools/internal/ifa/testdata/kubernetescorrelation/ifa-kubernetes-correlation-family-expected-edges.json'
	'scripts/lib/ifa/fault-injection-kubernetes-correlation-cells.sh|scripts/lib/ifa/fault-injection-kubernetes-correlation-cells.sh'
)
# workload_cloud_relationship (#6228 fault trio): writer, cassette,
# expected-edge set, and cells are new common seams beside the siblings; the
# Odù stays in the determinism-only table (the fault cells drive the
# committed cassette JSON, never the Odù source).
ifa_live_gate_common_seams+=(
	'go/internal/storage/cypher/cloud/aws/relationship/workload_cloud_writer.go|go/internal/storage/cypher/cloud/aws/relationship/workload_cloud_writer.go'
	'testdata/cassettes/workloadcloudrelationship/**|testdata/cassettes/workloadcloudrelationship/ifa-workload-cloud-relationship-family.json'
	'go/tools/internal/ifa/testdata/workloadcloudrelationship/**|go/tools/internal/ifa/testdata/workloadcloudrelationship/ifa-workload-cloud-relationship-family-expected-edges.json'
	'scripts/lib/ifa/fault-injection-workload-cloud-relationship-cells.sh|scripts/lib/ifa/fault-injection-workload-cloud-relationship-cells.sh'
)
