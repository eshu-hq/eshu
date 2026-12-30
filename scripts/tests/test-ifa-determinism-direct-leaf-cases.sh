#!/usr/bin/env bash
# shellcheck disable=SC2034,SC2154
# Direct-leaf static structural cases for
# scripts/tests/test-verify-ifa-determinism.sh, split out of
# scripts/tests/test-ifa-determinism-family-cases.sh to keep that file below
# the repository's 500-line cap (mirroring that file's own extraction of
# test-ifa-determinism-maintenance-family-cases.sh). Covers the #6228 slice
# C/D/crossplane/derived_from/code-interproc/code-taint/observability-coverage/incident-routing/publishes/runtime-declaration live leaves -- built_from, cloud_resource_container_image, crossplane_satisfied_by, derived_from, code_interproc_evidence, code_taint_evidence, observability_coverage, incident_routing_evidence, publishes and runtime_declaration -- whose
# drive/assert callbacks live in their own split live libs under the tooling
# line cap. run_ifa_determinism_direct_leaf_cases is called from inside
# run_ifa_determinism_family_cases's body, in the same position this code
# used to occupy inline, so the slice C/D narrative still reads in
# family-lifecycle order between uses_vault_policy and the vault-family
# helper definition immediately after it.
run_ifa_determinism_direct_leaf_cases() {
require_direct_family_lib "built-from assert-edges domain" "-domain built_from"
require_direct_family_lib "built-from drive takes the labeled signature" 'local label="$1" bin_dir="$2" cassette="$3" workers="$4" log_dir="$5"'
require_direct_family_lib "cloud-resource-container-image assert-edges domain" "-domain cloud_resource_container_image"
require_direct_family_lib "crossplane-satisfied-by assert-edges domain" "-domain crossplane_satisfied_by"
require_direct_family_lib "code-interproc-evidence assert-edges domain" "-domain code_interproc_evidence"
require_direct_family_lib "cloud-resource-container-image drive takes the labeled signature" 'local label="$1" bin_dir="$2" cassette="$3" workers="$4" log_dir="$5"'
require_direct_family_lib "crossplane-satisfied-by drive takes the labeled signature" 'local label="$1" bin_dir="$2" cassette="$3" workers="$4" log_dir="$5"'
# The crossplane_satisfied_by fixture the live gate replays must carry the
# direct Composite Resource (#12641) and Composition->XRD IMPLEMENTS (#13461)
# cases the fixtures lib documents: twelve file and twelve content_entity facts
# (seven K8sResource candidates, four XRDs, one CrossplaneComposition), and an
# expected-edge set of two group_claim_kind edges, one group_composite_kind
# edge, and one composition_composite_ref IMPLEMENTS edge. Reading the cassette
# and edge files through the paths ifa_family_fixtures.sh assigns catches a
# fixture edit that drifts from its documented shape, or a lib that stops
# pointing at these files.
crossplane_cassette_rel="testdata/cassettes/crossplanesatisfiedby/ifa-crossplane-satisfied-by-family.json"
crossplane_edges_rel="go/tools/internal/ifa/testdata/crossplanesatisfiedby/ifa-crossplane-satisfied-by-family-expected-edges.json"
[[ "$(_ifa_det_count_code_matches 'crossplanesatisfiedby/ifa-crossplane-satisfied-by-family.json' "${fixtures_lib}")" -ge 1 ]] \
	|| fail "ifa_family_fixtures.sh no longer points crossplane_satisfied_by_cassette at ${crossplane_cassette_rel}"
[[ "$(_ifa_det_count_code_matches 'crossplanesatisfiedby/ifa-crossplane-satisfied-by-family-expected-edges.json' "${fixtures_lib}")" -ge 1 ]] \
	|| fail "ifa_family_fixtures.sh no longer points crossplane_satisfied_by_expected_edges at ${crossplane_edges_rel}"
jq -e '([.. | objects | select(.fact_kind?) | .fact_kind] | {file: (map(select(. == "file")) | length), content_entity: (map(select(. == "content_entity")) | length)}) == {file: 12, content_entity: 12} and ([.. | objects | .payload? | objects | select(.entity_type?) | .entity_type] | {K8sResource: (map(select(. == "K8sResource")) | length), CrossplaneXRD: (map(select(. == "CrossplaneXRD")) | length), CrossplaneComposition: (map(select(. == "CrossplaneComposition")) | length)}) == {K8sResource: 7, CrossplaneXRD: 4, CrossplaneComposition: 1}' "${repo_root}/${crossplane_cassette_rel}" >/dev/null \
	|| fail "crossplane_satisfied_by cassette no longer carries the documented 12 file / 12 content_entity (7 K8sResource, 4 CrossplaneXRD, 1 CrossplaneComposition) facts"
jq -e '([.edges[].properties.resolution_mode] | {group_claim_kind: (map(select(. == "group_claim_kind")) | length), group_composite_kind: (map(select(. == "group_composite_kind")) | length), composition_composite_ref: (map(select(. == "composition_composite_ref")) | length)}) == {group_claim_kind: 2, group_composite_kind: 1, composition_composite_ref: 1} and (.edges | length) == 4' "${repo_root}/${crossplane_edges_rel}" >/dev/null \
	|| fail "crossplane_satisfied_by expected edges no longer carry the 2 group_claim_kind + 1 group_composite_kind + 1 composition_composite_ref edge set"
require_direct_family_lib "derived-from assert-edges domain" "-domain derived_from"
require_direct_family_lib "derived-from drive takes the labeled signature" 'local label="$1" bin_dir="$2" cassette="$3" workers="$4" log_dir="$5"'
require_direct_family_lib "observability-coverage assert-edges domain" "-domain observability_coverage"
require_direct_family_lib "observability-coverage drive takes the labeled signature" 'local label="$1" bin_dir="$2" cassette="$3" workers="$4" log_dir="$5"'
require_direct_family_lib "code-interproc-evidence drive takes the labeled signature" 'local label="$1" bin_dir="$2" cassette="$3" workers="$4" log_dir="$5"'
require_direct_family_lib "code-taint-evidence assert-edges domain" "-domain code_taint_evidence"
require_direct_family_lib "code-taint-evidence drive takes the labeled signature" 'local label="$1" bin_dir="$2" cassette="$3" workers="$4" log_dir="$5"'
require_direct_family_lib "incident-routing-evidence assert-edges domain" "-domain incident_routing_evidence"
require_direct_family_lib "incident-routing-evidence drive takes the labeled signature" 'local label="$1" bin_dir="$2" cassette="$3" workers="$4" log_dir="$5"'
require_direct_family_lib "publishes assert-edges domain" "-domain publishes"
require_direct_family_lib "publishes drive takes the labeled signature" 'local label="$1" bin_dir="$2" cassette="$3" workers="$4" log_dir="$5"'
require_direct_family_lib "runtime-declaration assert-edges domain" "-domain runtime_declaration"
require_direct_family_lib "runtime-declaration drive takes the labeled signature" 'local label="$1" bin_dir="$2" cassette="$3" workers="$4" log_dir="$5"'
require_direct_family_lib "security-group-sg-rule assert-edges domain" "-domain security_group_sg_rule"
require_direct_family_lib "security-group-rule-endpoint assert-edges domain" "-domain security_group_rule_endpoint"
require_direct_family_lib "security-group-reachability drive takes the labeled signature" 'local label="$1" bin_dir="$2" cassette="$3" workers="$4" log_dir="$5"'
require_direct_family_lib "s3-external-principal-grant assert-edges domain" "-domain s3_external_principal_grant"
require_direct_family_lib "s3-external-principal-grant drive takes the labeled signature" 'local label="$1" bin_dir="$2" cassette="$3" workers="$4" log_dir="$5"'
}
