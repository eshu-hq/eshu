// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mcp

import (
	"crypto/sha256"
	"fmt"
)

// noRealConsumerFound2026Q3 documents the #5474 D2 signal-rebuild backfill's
// auditability standard: round 1 disclosed 25 kinds under one shared,
// unfalsifiable reason. A round-2 review found the detector at that time had
// two blind spots — it only matched `== facts.<Kind>` (never
// `!= facts.<Kind>`, the extremely common "skip-unless-this-kind" idiom) and
// could not see raw-JSON storage/postgres readers or `array.Of`-bound
// `fact_kind = ANY($N)` queries with no locally-declared const — and named 3
// kinds (a 4th, vulnerability.source_snapshot, surfaced during the round-2
// re-verification this comment describes) that were wrongly disclosed
// despite being genuinely, production-wired consumed:
// package_registry.source_hint (consumed by extractPackageSourceHints in
// go/internal/reducer/packages/correlation/source.go),
// azure_identity_observation (go/internal/storage/postgres/cloud_identity_policy_evidence.go:85),
// azure_resource_change (go/internal/storage/postgres/cloud_resource_change_evidence.go:90),
// and vulnerability.source_snapshot
// (go/internal/query/supply/chain/impact/readiness_postgres_query.go,
// vulnerability_source_snapshot_active CTE).
// All four are removed from this ledger (kind_real_consumer_dispatch.go now
// matches token.NEQ; kind_real_consumer_postgres_reader.go and
// kind_real_consumer_query_slice.go are the two round-2 additions that would
// have caught them).
//
// Per the #5475 seed entries' auditability standard, every remaining entry
// below now carries its own falsifiable reason: the exact `rg` command run
// against every real-consumer-signal directory (go/internal/reducer,
// go/internal/projector, go/internal/query, go/internal/storage/postgres,
// go/internal/relationships), searching both the kind's facts.<Kind>FactKind
// identifier and its wire string literal, with the confirmed-empty result.
// A kind here still needs its own real consumer (typed decode seam, reducer
// dispatch, or query read model) or a per-kind owner decision to remove it
// from the registry — these are round-2-verified "no live consumer found",
// not "not yet checked."

// grandfatheredUnconsumedKind is the digest-pinned disclosure ledger for
// fact kinds that are in the registry but have no real consumer today. It
// mirrors grandfatheredLanguageParityReadSurfaces in
// read_surface_grandfather.go: a kind here passes the #5474 D2 per-kind
// consumer existence gate (kind_consumer_existence_test.go) without a
// detectably live consumer.
//
// Entry discipline:
//   - Key is the exact fact kind string (e.g. "terraform_state_candidate").
//   - Value is sha256(family + ":" + kind + ":" + disclosureReason).
//     Changing the kind, family, or reason changes the digest and
//     un-grandfathers the entry, forcing a re-evaluation.
//   - Each entry MUST cite the #5475 comment + code anchor that justifies
//     the disclosure, or (for the #5474 signal-rebuild backfill entries)
//     noRealConsumerFound2026Q3.
//   - When a kind gains a real consumer, remove it from this ledger — the
//     gate FAILS if a disclosed kind's real-consumer evidence later becomes
//     true (resolveKindConsumer's contradiction check), so a disclosure and
//     an actual consumer can never silently coexist.
//
// Seed entries (from #5475):
//   - terraform_state_{candidate,provider_binding,warning}: explicitly not
//     consumed — see projector/tfstate_canonical.go:104-106
//   - package_registry.vulnerability_hint: join-key-only — no reducer
//     decode seam, no query read-model consumer
//   - service_catalog.{api_link,dependency,scorecard_definition,
//     scorecard_result,warning}: five kinds with no decode-side consumer
//     today (registry YAML comment ~428-435)
//   - vulnerability.warning: REMOVED in #9299 — the lane's scanner result
//     commit and supply-chain-impact query dispatch gained real reducer-level
//     case consumers (control_scanner_result_commit.go,
//     supply_chain_impact_authorized_targets.go,
//     supply_chain_impact_authorized_loader.go), so the gate's contradiction
//     check fired and the disclosure had to go.
//   - ci.job, ci.pipeline_definition, ci.warning: emitted by collector but
//     no reducer decode call today (Wave 4d intentionally deferred)
//
// Backfill entries (from #5474's real-consumption signal rebuild): originally
// 21 additional kinds the pre-fix D2 gate passed only via the toothless
// PayloadSchema/pipeline-consumer signals, round-2-verified with per-kind
// falsifiable evidence (see noRealConsumerFound2026Q3). Four kinds round 1
// wrongly put here (package_registry.source_hint, azure_identity_observation,
// azure_resource_change, vulnerability.source_snapshot) were removed once
// round 2 found their real consumers; package_registry.package_artifact was
// removed in #5458 once it gained a real consumer, and
// package_registry.registry_event was removed in the same epic's
// registry_event slice once IT gained a real consumer (31 remain). See
// #5474 for the tracked
// backfill plan the remaining kinds still need.
// #nosec G101 -- map values are sha256 source-content digests for the
// consumer-disclosure ledger, not credentials.
var grandfatheredUnconsumedKinds = map[string]string{
	// terraform_state family — projector/tfstate_canonical.go's extractor doc
	// comment. terraform_state_provider_binding gained a real projector
	// consumer in #5446 (terraformStateProviderBindingsByResource) and was
	// removed from this ledger; candidate and warning remain unconsumed.
	"terraform_state_candidate": "5563c81346264cd987969e68c93f4e22eb7862ba80eadea9904cdedcb6afc7e7",
	"terraform_state_warning":   "0ce119d0c368e25ebd19958bedcb460e494c609a01fdaf95be8b5bff8143fed6",

	// package_registry.vulnerability_hint — #5458 formalized KEEP DISCLOSURE
	// decision (join-key-only today, explicit #5462 routing for any future
	// registry-native advisory corroboration)
	"package_registry.vulnerability_hint": "80c30fea81bc974f26fcc5fa145bcc4827f92b056757937cecfe8d029a4b18d1",

	// service_catalog — five unconsumed kinds
	"service_catalog.api_link":             "5ecf78012c63927e9aa5cc801dcb7df8d379813780437634a71a5fa4ea213ab6",
	"service_catalog.dependency":           "5db4a108aa3787de98418f80603364ae729e8737e457710d1aa93dcb692b404d",
	"service_catalog.scorecard_definition": "eccbec4f20a13d00a43437085ea328cdce7a4b2f4781f4a5c7f8b2019a6b2992",
	"service_catalog.scorecard_result":     "6665f2717625493b9b949bf1575170e0bc9313f023ad022192ce49402cb877c4",
	"service_catalog.warning":              "d15f38d83feac67e85d2988ec8af36efcc705199469f9ed9a2f1e26e2ced2b8e",

	// ci_cd_run kinds — emitted by collector, no reducer decode call (Wave 4d deferred)
	"ci.job":                 "9291dd86572475df194a616ec46caa0cd6bf5900d44edc814c69726feae9363c",
	"ci.pipeline_definition": "94e3e6d031de09f8a5f084ca448269cfef2c74cda9e22d64450ff70c8d390618",
	"ci.warning":             "f7ae3d4ea5b7be1a1ac60c0b89b8a5711ed48c4ff6fae3774329ae0242d8d0e5",

	// #5474 signal-rebuild backfill — round-2-verified, each with its own
	// falsifiable rg-command evidence in kindDisclosureEntries below.
	"aws_iam_access_analyzer_finding":                 "8267f1b1f99314ef295973497d36373fad7211b1c60abb140d71801285d5adf0",
	"aws_iam_instance_profile":                        "c8f90b94216debd210a2f1e48dbcbdb4ddef832fe2012dcf075f464db890087d",
	"aws_tag_observation":                             "e149c53f64d163051885dde8bdfc670ef1ebe7c7b9df097ee87746a7b6973dd2",
	"aws_warning":                                     "34b02986c03c2ab526ed7814edc1ee255e2c7ca6c6f86d53d633855a3b515f25",
	"azure_collection_warning":                        "bbcc21157a215477b96e07f980c67f2379822e806a8e569a522d09ccf550144a",
	"gcp_collection_warning":                          "6f195acc2bea8448d03257bdf3f13867ca2f21563f8121a38d718b88173a64db",
	"gcp_iam_policy_observation":                      "f4617527dd25265d8ef3b44e466c56416b0fbdb2160551f7954103a84e6a99c5",
	"incident_routing.applied_alert_route":            "5f5c8e11a7ac1d6b863df90bebd01e31cf8140360cefed0e4ff4078dfbed434a",
	"incident_routing.observed_pagerduty_integration": "af8343c4bae224b45d7e72fa66d00ca5c61e9272315e84c2d33f2e166fd8dfea",
	"k8s_rbac_binding":                                "3c21a5404a9f56d283de9c756fa29d6e956e8e56f708dfde4cc44e619c90206d",
	"k8s_rbac_role":                                   "2573747ed14d6c4278c5f93b07a3e82ec8f73dc74784da47d012586073e29ad0",
	"package_registry.repository_hosting":             "5d1136694b788dbcda34dd37db525cb2db1823c0f73a870ac39781b18f348bc7",
	"vault_auth_mount":                                "fc8cb7c193a71b33969618eac04aeb256ed2ecc84514067159d9dcc6f7368e78",
	"vault_identity_alias":                            "d4764e55b34e45dee4023385fc8609119d44e55a3bfabcab6a48ef2fe8021767",
	"vault_identity_entity":                           "738d59bc2a82269eeba3b28ed698fcd3315addd99d72855a10c1ce3ab497a02c",
	"vault_secret_engine_mount":                       "8f7ca30ced8d2e2d219bc06ddd46d382ee19b58212c2354861f183df2e717ce5",

	// eshu-hq/eshu#5393 Phase 1 contract-only kinds (ref_overlay family).
	// The ref-extraction emitter, the config-divergence emitter, and their
	// read surfaces land in sibling Phase 1 leaves; until they do these
	// kinds have no reducer, projector, query, storage, or relationships
	// consumer. Remove each entry the moment its consumer lands — the gate
	// fails on a disclosed kind with live consumer evidence.
	"ref_overlay.branch_observation": "5b3e77a9de688c4a4fc27153fe26a8602d8d0734881d07f491a816d57e93e987",
	"config_key_divergence":          "03a16ac79f202c0175485ad9e93febec85d6b37f140feaacfcecaec23f1942f3",

	// eshu-hq/eshu#9777 step-1 contract-only kind (vulnerability_intelligence
	// family). The satellite delta-poller emitter and the in-tree
	// intersection/queue consumer land in later steps; until they do this
	// kind has no reducer, projector, query, storage, or relationships
	// consumer. Remove this entry the moment its consumer lands — the gate
	// fails on a disclosed kind with live consumer evidence.
	"vulnerability.changed_name": "cb43920830ed64b686d8a767db9f7de41a99b714fd98e4861e39e24be34eb45c",

	// eshu-hq/eshu#12301 contract-only kinds (cloudflare family). Wave 2
	// reducer materialization lands in eshu-hq/eshu#12303; until it does these
	// kinds have no reducer, projector, query, storage, or relationships
	// consumer. Remove each entry the moment its consumer lands — the gate
	// fails on a disclosed kind with live consumer evidence.
	"cloudflare_access_app":         "1b1deb0a8934dec45cd5d5f1bfd1b6b106426acd10739a8045ecef87248371bd",
	"cloudflare_collection_warning": "5e588913b3a473016efce6fed6a404c08d1115ba1f32c2c432063d830a27fcd7",
	"cloudflare_dns_record":         "c1817958f1619d1b743e3da64217cc9abada91f0ba4ba0338ad808db6b9733d6",
	"cloudflare_edge_rule":          "bfe95fe53cac2bad5ee046e903bab3c2e721a0fda44d4e60cec8153f531db352",
	"cloudflare_logpush_job":        "ab9cd2dabac3b72fc8a557f4fe1589d96730a869059a5c63066df0eac253a257",
	"cloudflare_waf_ruleset":        "6f0dc6b18be72362ca099f058de0c37d45ba2170ff3274f410645594b144ebbb",
	"cloudflare_zero_trust_tunnel":  "1864ed20be630fd4d668fa9e92d73484218bc82b23a92be6b40610e4436f4caf",
	"cloudflare_zone":               "90ae339fb870e8f444fe0bdbd64547e0c7b0b1bb3911967ef80c6c1e6973f624",
}

// kindDisclosureDigest computes the SHA-256 digest of the disclosure entry
// (family + ":" + kind + ":" + reason). Changing any component changes the
// digest and un-grandfathers the entry.
func kindDisclosureDigest(family, kind, reason string) string {
	sum := sha256.Sum256([]byte(family + ":" + kind + ":" + reason))
	return fmt.Sprintf("%x", sum)
}

// buildKindDisclosureLedger creates the digest-pinned disclosure ledger from
// per-kind entries. Each entry must cite the family, kind, and the reason
// (e.g. a code anchor like "projector/tfstate_canonical.go:104-106").
// The digests are pre-computed; this function is used by tests for validation.
func buildKindDisclosureLedger(entries []kindDisclosureEntry) map[string]string {
	ledger := make(map[string]string, len(entries))
	for _, e := range entries {
		ledger[e.Kind] = kindDisclosureDigest(e.Family, e.Kind, e.Reason)
	}
	return ledger
}

// kindDisclosureEntry is one disclosure entry in the build-time ledger.
type kindDisclosureEntry struct {
	Family string
	Kind   string
	Reason string
}

// disclosedKindsUnchanged checks that the committed disclosure ledger
// (grandfatheredUnconsumedKinds) is EXACTLY the pinned expected set — same
// keys, same digests, both directions. It is not enough to check that every
// expected entry is present with the right digest (the forward direction):
// without also rejecting an extra key, a kind could be added directly to
// grandfatheredUnconsumedKinds — bypassing kindDisclosureEntries' digest-
// pinned, code-anchored discipline entirely — and isKindDisclosed would
// silently start returning true for it, producing a false-green
// consumer-existence gate result (TestEveryRegistryKindHasConsumerOrDisclosure,
// which calls this function) for a kind nobody ever justified. The reverse
// pass below closes that gap.
func disclosedKindsUnchanged(expected []kindDisclosureEntry) error {
	expectedLedger := buildKindDisclosureLedger(expected)

	// Forward: every expected (pinned, code-anchored) entry must be present
	// in the ledger with a matching digest.
	for kind, expectedDigest := range expectedLedger {
		actualDigest, exists := grandfatheredUnconsumedKinds[kind]
		if !exists {
			return fmt.Errorf("kind %q is in the expected disclosure set but missing from grandfatheredUnconsumedKinds", kind)
		}
		if actualDigest != expectedDigest {
			return fmt.Errorf("kind %q disclosure digest mismatch: ledger=%s, expected=%s", kind, actualDigest, expectedDigest)
		}
	}

	// Reverse: the ledger must not contain any key absent from the pinned
	// expected set. Checked per-key first so the error names the exact
	// offending kind; the trailing length check is a defensive fallback that
	// cannot actually fire once both directions of the per-key checks above
	// pass (a map that is a superset AND a subset of another, key-for-key, is
	// that map), but it keeps the invariant explicit and self-documenting.
	for kind := range grandfatheredUnconsumedKinds {
		if _, ok := expectedLedger[kind]; !ok {
			return fmt.Errorf(
				"kind %q is in grandfatheredUnconsumedKinds but has no matching kindDisclosureEntries entry — "+
					"it bypasses the digest-pinned, code-anchored disclosure discipline; add a kindDisclosureEntries "+
					"entry citing real evidence, or remove it from grandfatheredUnconsumedKinds",
				kind,
			)
		}
	}
	if len(grandfatheredUnconsumedKinds) != len(expectedLedger) {
		return fmt.Errorf(
			"grandfatheredUnconsumedKinds has %d entries but kindDisclosureEntries only pins %d — every disclosure key must have a matching digest-pinned kindDisclosureEntries entry",
			len(grandfatheredUnconsumedKinds), len(expectedLedger),
		)
	}
	return nil
}

// kindDisclosureEntries is the build-time source of truth for which kinds
// are intentionally unconsumed. Tests compute the expected ledger from this
// and assert it matches grandfatheredUnconsumedKinds.
var kindDisclosureEntries = []kindDisclosureEntry{
	{Family: "terraform_state", Kind: "terraform_state_candidate", Reason: "projector/tfstate_canonical.go's extractTerraformStateRows doc comment"},
	{Family: "terraform_state", Kind: "terraform_state_warning", Reason: "projector/tfstate_canonical.go's extractTerraformStateRows doc comment"},
	{Family: "package_registry", Kind: "package_registry.vulnerability_hint", Reason: "#5458 KEEP DISCLOSURE (deliberate): join-key-only -- facts_active_supply_chain_impact.go:46 filters fact_kind but never decodes the payload; projector (package_registry_canonical.go:120-123) intentionally does not consume it. Corroboration belongs to the dedicated vulnerability_intelligence family and epic #5462's supply-chain-impact reconciliation, not here -- building it in this reducer would duplicate that pipeline. Revisit only if #5462 explicitly delegates registry-native advisory corroboration back to package_registry."},
	{Family: "service_catalog", Kind: "service_catalog.api_link", Reason: "no decode-side consumer (registry YAML ~428-435)"},
	{Family: "service_catalog", Kind: "service_catalog.dependency", Reason: "no decode-side consumer (registry YAML ~428-435)"},
	{Family: "service_catalog", Kind: "service_catalog.scorecard_definition", Reason: "no decode-side consumer (registry YAML ~428-435)"},
	{Family: "service_catalog", Kind: "service_catalog.scorecard_result", Reason: "no decode-side consumer (registry YAML ~428-435)"},
	{Family: "service_catalog", Kind: "service_catalog.warning", Reason: "no decode-side consumer (registry YAML ~428-435)"},
	{Family: "ci_cd_run", Kind: "ci.job", Reason: "emitted by collector, no reducer decode (Wave 4d deferred)"},
	{Family: "ci_cd_run", Kind: "ci.pipeline_definition", Reason: "emitted by collector, no reducer decode (Wave 4d deferred)"},
	{Family: "ci_cd_run", Kind: "ci.warning", Reason: "emitted by collector, no reducer decode (Wave 4d deferred)"},

	// #5474 signal-rebuild backfill, round-2-verified. Each Reason is the
	// exact `rg` commands run against every real-consumer-signal directory
	// (go/internal/reducer, go/internal/projector, go/internal/query,
	// go/internal/storage/postgres, go/internal/relationships) for both the
	// kind's facts.<Kind>FactKind identifier and its wire-string literal,
	// with the confirmed-empty result — independently falsifiable per kind,
	// per noRealConsumerFound2026Q3's auditability standard.
	{Family: "secrets_iam_trust_chain", Kind: "aws_iam_access_analyzer_finding", Reason: "round-2 re-verify (2026-07-21): `rg -n \"AWSIAMAccessAnalyzerFindingFactKind\" go/internal/reducer go/internal/projector go/internal/query go/internal/storage/postgres go/internal/relationships -g '*.go'` (excluding _test.go) -> 0 matches; `rg -n \"\\\"aws_iam_access_analyzer_finding\\\"\"` same dirs -> 0 matches (outside registry/collector/this ledger)"},
	{Family: "secrets_iam_trust_chain", Kind: "aws_iam_instance_profile", Reason: "round-2 re-verify (2026-07-21): `rg -n \"AWSIAMInstanceProfileFactKind\" go/internal/reducer go/internal/projector go/internal/query go/internal/storage/postgres go/internal/relationships -g '*.go'` (excluding _test.go) -> 0 matches; `rg -n \"\\\"aws_iam_instance_profile\\\"\"` same dirs -> 0 matches (outside registry/collector/this ledger); the ONE wire-string hit outside those dirs — iamInstanceProfileRoleResourceTypeInstanceProfile in go/internal/reducer/iam_instance_profile_role_edge_rows.go and go/internal/projector/cloud/aws/iam/instance/profile/materialization_intents.go — compares a decoded aws_resource struct's ResourceType FIELD against this literal, not the envelope FactKind; it does not consume the aws_iam_instance_profile fact kind"},
	{Family: "aws_cloud_runtime_drift", Kind: "aws_tag_observation", Reason: "round-2 re-verify (2026-07-21): `rg -n \"AWSTagObservationFactKind\" go/internal/reducer go/internal/projector go/internal/query go/internal/storage/postgres go/internal/relationships -g '*.go'` (excluding _test.go) -> 0 matches; `rg -n \"\\\"aws_tag_observation\\\"\"` same dirs -> 0 matches (outside registry/collector/this ledger)"},
	{Family: "aws_cloud_runtime_drift", Kind: "aws_warning", Reason: "round-2 re-verify (2026-07-21): `rg -n \"AWSWarningFactKind\" go/internal/reducer go/internal/projector go/internal/query go/internal/storage/postgres go/internal/relationships -g '*.go'` (excluding _test.go) -> 0 matches; `rg -n \"\\\"aws_warning\\\"\"` same dirs -> 0 matches (outside registry/collector/this ledger)"},
	{Family: "azure_resource_materialization", Kind: "azure_collection_warning", Reason: "round-2 re-verify (2026-07-21): `rg -n \"AzureCollectionWarningFactKind\" go/internal/reducer go/internal/projector go/internal/query go/internal/storage/postgres go/internal/relationships -g '*.go'` (excluding _test.go) -> 0 matches; `rg -n \"\\\"azure_collection_warning\\\"\"` same dirs -> 0 matches (outside registry/collector/this ledger)"},
	{Family: "gcp_resource_materialization", Kind: "gcp_collection_warning", Reason: "round-2 re-verify (2026-07-21): `rg -n \"GCPCollectionWarningFactKind\" go/internal/reducer go/internal/projector go/internal/query go/internal/storage/postgres go/internal/relationships -g '*.go'` (excluding _test.go) -> 0 matches; `rg -n \"\\\"gcp_collection_warning\\\"\"` same dirs -> 0 matches (outside registry/collector/this ledger)"},
	{Family: "gcp_resource_materialization", Kind: "gcp_iam_policy_observation", Reason: "round-2 re-verify (2026-07-21): `rg -n \"GCPIAMPolicyObservationFactKind\" go/internal/reducer go/internal/projector go/internal/query go/internal/storage/postgres go/internal/relationships -g '*.go'` (excluding _test.go) -> 0 matches; `rg -n \"\\\"gcp_iam_policy_observation\\\"\"` same dirs -> 0 matches (outside registry/collector/this ledger)"},
	{Family: "incident_routing_materialization", Kind: "incident_routing.applied_alert_route", Reason: "round-2 re-verify (2026-07-21): `rg -n \"IncidentRoutingAppliedAlertRouteFactKind\" go/internal/reducer go/internal/projector go/internal/query go/internal/storage/postgres go/internal/relationships -g '*.go'` (excluding _test.go) -> 0 matches; `rg -n \"\\\"incident_routing.applied_alert_route\\\"\"` same dirs -> 0 matches (outside registry/collector/this ledger)"},
	{Family: "incident_routing_materialization", Kind: "incident_routing.observed_pagerduty_integration", Reason: "round-2 re-verify (2026-07-21): `rg -n \"IncidentRoutingObservedPagerDutyIntegrationFactKind\" go/internal/reducer go/internal/projector go/internal/query go/internal/storage/postgres go/internal/relationships -g '*.go'` (excluding _test.go) -> 0 matches; `rg -n \"\\\"incident_routing.observed_pagerduty_integration\\\"\"` same dirs -> 0 matches (outside registry/collector/this ledger)"},
	{Family: "secrets_iam_trust_chain", Kind: "k8s_rbac_binding", Reason: "round-2 re-verify (2026-07-21): `rg -n \"KubernetesRBACBindingFactKind\" go/internal/reducer go/internal/projector go/internal/query go/internal/storage/postgres go/internal/relationships -g '*.go'` (excluding _test.go) -> 0 matches; `rg -n \"\\\"k8s_rbac_binding\\\"\"` same dirs -> 0 matches (outside registry/collector/this ledger)"},
	{Family: "secrets_iam_trust_chain", Kind: "k8s_rbac_role", Reason: "round-2 re-verify (2026-07-21): `rg -n \"KubernetesRBACRoleFactKind\" go/internal/reducer go/internal/projector go/internal/query go/internal/storage/postgres go/internal/relationships -g '*.go'` (excluding _test.go) -> 0 matches; `rg -n \"\\\"k8s_rbac_role\\\"\"` same dirs -> 0 matches (outside registry/collector/this ledger)"},
	{Family: "package_source_correlation", Kind: "package_registry.repository_hosting", Reason: "#5458 KEEP DISCLOSURE (deliberate): payload is Artifactory/registry feed topology (provider/registry/repository/upstream_url) describing WHERE a package is hosted, not a package-to-source-commit binding -- it does not advance the provenance backbone epic #5455 is building, and no graph consumer exists or is planned. Revisit only if a future read surface needs registry-hosting feed topology rather than package-to-source binding. (round-2 re-verify 2026-07-21 confirmed zero real-consumer signal: `rg -n \"PackageRegistryRepositoryHostingFactKind\" go/internal/reducer go/internal/projector go/internal/query go/internal/storage/postgres go/internal/relationships -g '*.go'` excluding _test.go -> 0 matches; `rg -n \"\\\"package_registry.repository_hosting\\\"\"` same dirs -> 0 matches outside registry/collector/this ledger)"},
	{Family: "secrets_iam_trust_chain", Kind: "vault_auth_mount", Reason: "round-2 re-verify (2026-07-21): `rg -n \"VaultAuthMountFactKind\" go/internal/reducer go/internal/projector go/internal/query go/internal/storage/postgres go/internal/relationships -g '*.go'` (excluding _test.go) -> 0 matches; `rg -n \"\\\"vault_auth_mount\\\"\"` same dirs -> 0 matches (outside registry/collector/this ledger)"},
	{Family: "secrets_iam_trust_chain", Kind: "vault_identity_alias", Reason: "round-2 re-verify (2026-07-21): `rg -n \"VaultIdentityAliasFactKind\" go/internal/reducer go/internal/projector go/internal/query go/internal/storage/postgres go/internal/relationships -g '*.go'` (excluding _test.go) -> 0 matches; `rg -n \"\\\"vault_identity_alias\\\"\"` same dirs -> 0 matches (outside registry/collector/this ledger)"},
	{Family: "secrets_iam_trust_chain", Kind: "vault_identity_entity", Reason: "round-2 re-verify (2026-07-21): `rg -n \"VaultIdentityEntityFactKind\" go/internal/reducer go/internal/projector go/internal/query go/internal/storage/postgres go/internal/relationships -g '*.go'` (excluding _test.go) -> 0 matches; `rg -n \"\\\"vault_identity_entity\\\"\"` same dirs -> 0 matches (outside registry/collector/this ledger)"},
	{Family: "secrets_iam_trust_chain", Kind: "vault_secret_engine_mount", Reason: "round-2 re-verify (2026-07-21): `rg -n \"VaultSecretEngineMountFactKind\" go/internal/reducer go/internal/projector go/internal/query go/internal/storage/postgres go/internal/relationships -g '*.go'` (excluding _test.go) -> 0 matches; `rg -n \"\\\"vault_secret_engine_mount\\\"\"` same dirs -> 0 matches (outside registry/collector/this ledger)"},

	// eshu-hq/eshu#5393 Phase 1 contract-only kinds (ref_overlay family).
	// Each Reason carries the exact `rg` commands run against every
	// real-consumer-signal directory for both the kind's
	// facts.<Kind>FactKind identifier and its wire-string literal, with the
	// confirmed-empty result — independently falsifiable per kind, per
	// noRealConsumerFound2026Q3's auditability standard. The emission and
	// read-surface consumers land in sibling Phase 1 leaves, which must
	// remove these entries when they do.
	{Family: "ref_overlay_isolation", Kind: "ref_overlay.branch_observation", Reason: "eshu-hq/eshu#5393 Phase 1 contract-only kind (ref-extraction emitter and ref-scoped read surface land in sibling leaves): `rg -n \"RefOverlayBranchObservationFactKind\" go/internal/reducer go/internal/projector go/internal/query go/internal/storage/postgres go/internal/relationships -g '*.go'` (excluding _test.go) -> 0 matches; `rg -n \"\\\"ref_overlay.branch_observation\\\"\"` same dirs -> 0 matches (outside registry/collector/this ledger)"},
	{Family: "ref_overlay_isolation", Kind: "config_key_divergence", Reason: "eshu-hq/eshu#5393 Phase 1 contract-only kind (config-divergence emitter and dedicated divergence surface land in sibling leaves): `rg -n \"ConfigKeyDivergenceFactKind\" go/internal/reducer go/internal/projector go/internal/query go/internal/storage/postgres go/internal/relationships -g '*.go'` (excluding _test.go) -> 0 matches; `rg -n \"\\\"config_key_divergence\\\"\"` same dirs -> 0 matches (outside registry/collector/this ledger)"},

	// eshu-hq/eshu#9777 step-1 contract-only kind (vulnerability_intelligence
	// family). The satellite delta-poller emitter and the in-tree
	// intersection/queue consumer land in later steps, which must remove
	// this entry when they do.
	{Family: "vulnerability_intelligence", Kind: "vulnerability.changed_name", Reason: "eshu-hq/eshu#9777 step-1 contract-only kind (satellite delta-poller emitter and in-tree intersection/queue consumer land in later steps): `rg -n \"VulnerabilityChangedNameFactKind\" go/internal/reducer go/internal/projector go/internal/query go/internal/storage/postgres go/internal/relationships -g '*.go'` (excluding _test.go) -> 0 matches; `rg -n \"\\\"vulnerability.changed_name\\\"\"` same dirs -> 0 matches (outside registry/collector/this ledger)"},

	// eshu-hq/eshu#12301 contract-only kinds (cloudflare family). Wave 2
	// reducer materialization lands in eshu-hq/eshu#12303, which must remove
	// these entries when it does.
	{Family: "cloudflare_resource_materialization", Kind: "cloudflare_access_app", Reason: "eshu-hq/eshu#12301 contract-only kind (Wave 2 reducer materialization lands in eshu-hq/eshu#12303): `rg -n \"CloudflareAccessAppFactKind\" go/internal/reducer go/internal/projector go/internal/query go/internal/storage/postgres go/internal/relationships -g '*.go'` (excluding _test.go) -> 0 matches; `rg -n \"\\\"cloudflare_access_app\\\"\"` same dirs -> 0 matches (outside registry/collector/this ledger)"},
	{Family: "cloudflare_resource_materialization", Kind: "cloudflare_collection_warning", Reason: "eshu-hq/eshu#12301 contract-only kind (Wave 2 reducer materialization lands in eshu-hq/eshu#12303): `rg -n \"CloudflareCollectionWarningFactKind\" go/internal/reducer go/internal/projector go/internal/query go/internal/storage/postgres go/internal/relationships -g '*.go'` (excluding _test.go) -> 0 matches; `rg -n \"\\\"cloudflare_collection_warning\\\"\"` same dirs -> 0 matches (outside registry/collector/this ledger)"},
	{Family: "cloudflare_resource_materialization", Kind: "cloudflare_dns_record", Reason: "eshu-hq/eshu#12301 contract-only kind (Wave 2 reducer materialization lands in eshu-hq/eshu#12303): `rg -n \"CloudflareDNSRecordFactKind\" go/internal/reducer go/internal/projector go/internal/query go/internal/storage/postgres go/internal/relationships -g '*.go'` (excluding _test.go) -> 0 matches; `rg -n \"\\\"cloudflare_dns_record\\\"\"` same dirs -> 0 matches (outside registry/collector/this ledger)"},
	{Family: "cloudflare_resource_materialization", Kind: "cloudflare_edge_rule", Reason: "eshu-hq/eshu#12301 contract-only kind (Wave 2 reducer materialization lands in eshu-hq/eshu#12303): `rg -n \"CloudflareEdgeRuleFactKind\" go/internal/reducer go/internal/projector go/internal/query go/internal/storage/postgres go/internal/relationships -g '*.go'` (excluding _test.go) -> 0 matches; `rg -n \"\\\"cloudflare_edge_rule\\\"\"` same dirs -> 0 matches (outside registry/collector/this ledger)"},
	{Family: "cloudflare_resource_materialization", Kind: "cloudflare_logpush_job", Reason: "eshu-hq/eshu#12301 contract-only kind (Wave 2 reducer materialization lands in eshu-hq/eshu#12303): `rg -n \"CloudflareLogpushJobFactKind\" go/internal/reducer go/internal/projector go/internal/query go/internal/storage/postgres go/internal/relationships -g '*.go'` (excluding _test.go) -> 0 matches; `rg -n \"\\\"cloudflare_logpush_job\\\"\"` same dirs -> 0 matches (outside registry/collector/this ledger)"},
	{Family: "cloudflare_resource_materialization", Kind: "cloudflare_waf_ruleset", Reason: "eshu-hq/eshu#12301 contract-only kind (Wave 2 reducer materialization lands in eshu-hq/eshu#12303): `rg -n \"CloudflareWAFRulesetFactKind\" go/internal/reducer go/internal/projector go/internal/query go/internal/storage/postgres go/internal/relationships -g '*.go'` (excluding _test.go) -> 0 matches; `rg -n \"\\\"cloudflare_waf_ruleset\\\"\"` same dirs -> 0 matches (outside registry/collector/this ledger)"},
	{Family: "cloudflare_resource_materialization", Kind: "cloudflare_zero_trust_tunnel", Reason: "eshu-hq/eshu#12301 contract-only kind (Wave 2 reducer materialization lands in eshu-hq/eshu#12303): `rg -n \"CloudflareZeroTrustTunnelFactKind\" go/internal/reducer go/internal/projector go/internal/query go/internal/storage/postgres go/internal/relationships -g '*.go'` (excluding _test.go) -> 0 matches; `rg -n \"\\\"cloudflare_zero_trust_tunnel\\\"\"` same dirs -> 0 matches (outside registry/collector/this ledger)"},
	{Family: "cloudflare_resource_materialization", Kind: "cloudflare_zone", Reason: "eshu-hq/eshu#12301 contract-only kind (Wave 2 reducer materialization lands in eshu-hq/eshu#12303): `rg -n \"CloudflareZoneFactKind\" go/internal/reducer go/internal/projector go/internal/query go/internal/storage/postgres go/internal/relationships -g '*.go'` (excluding _test.go) -> 0 matches; `rg -n \"\\\"cloudflare_zone\\\"\"` same dirs -> 0 matches (outside registry/collector/this ledger)"},
}

// isKindDisclosed returns true if kind is pinned in the disclosure ledger at
// its current digest (computed from the expected entries). A disclosed kind
// passes the consumer existence gate without a live consumer.
func isKindDisclosed(kind string) bool {
	_, pinned := grandfatheredUnconsumedKinds[kind]
	return pinned
}

// factKindRegistryConsumerEvidence holds the fields the consumer existence
// gate reads from each FactKindRegistryEntry.
type factKindRegistryConsumerEvidence struct {
	Kind            string
	ReducerDomain   string
	PayloadSchema   string
	AdmissionExempt bool
	ProjectionHook  string
	AdmissionHook   string
}

// kindHasConsumer reports whether a fact kind has a detectable REAL
// consumer, evidenced by real source-code call sites rather than registry
// metadata. For v1, consumer detection uses:
//   - AdmissionExempt → legacy code kinds (file, repository) are
//     deliberately outside the versioned-admission regime but still consumed
//     via the code-graph projection path.
//   - real.hasRealConsumer(entry.Kind) → the kind has an actual decode<Kind>
//     seam call site, a literal fact_kind SQL predicate or facts.<Kind>
//     identifier reference in the query (read-surface) layer, or a
//     case/equality dispatch on the raw envelope kind in the reducer — see
//     loadRealConsumerEvidence and kind_real_consumer.go.
//
// This intentionally does NOT check entry.PayloadSchema (a checked-in JSON
// Schema file path, populated for every kind with a typed struct whether or
// not any code decodes it) or a pipeline-consumer signal derived from
// ReducerDomain/ProjectionHook/AdmissionHook all being non-empty (equally
// registry metadata: terraform_state_candidate carries a full
// ReducerDomain/ProjectionHook/AdmissionHook triple despite having no decode
// call site — go/internal/projector/canonical/terraform_state.go's terraformStateSnapshot documents
// it as intentionally unhandled). Both were the #5474 P0 false-green: they
// are populated identically for consumed and unconsumed kinds alike, so
// neither is evidence of consumption.
func kindHasConsumer(entry factKindRegistryConsumerEvidence, real realConsumerEvidence) bool {
	if entry.AdmissionExempt {
		return true
	}
	return real.hasRealConsumer(entry.Kind)
}

// resolveKindConsumer reports whether a fact kind has a real consumer or an
// explicit disclosure. This is the #5474 D2 per-kind consumer existence
// gate's resolution function.
//
// Disclosures are load-bearing: if a kind is BOTH disclosed in
// grandfatheredUnconsumedKinds AND real now reports a real consumer for it,
// that is a contradiction — the disclosure is stale and must be removed —
// and this function FAILS rather than silently letting the (now correct)
// consumer signal paper over it. Without this check, disclosure entries do
// not affect the gate's outcome either way (the #5474 P0 finding: a kind
// gaining a real consumer would keep passing via the disclosure, so the gate
// result never depended on whether the disclosure entries were accurate).
func resolveKindConsumer(entry factKindRegistryConsumerEvidence, real realConsumerEvidence) (ok bool, reason string) {
	return classifyKindConsumer(
		entry.Kind,
		entry.ReducerDomain,
		kindHasConsumer(entry, real),
		isKindDisclosed(entry.Kind),
		entry.AdmissionExempt,
	)
}

// classifyKindConsumer is resolveKindConsumer's pure decision function: it
// takes the already-resolved hasConsumer/disclosed/admissionExempt booleans
// instead of reading grandfatheredUnconsumedKinds or calling
// loadRealConsumerEvidence itself, so tests can drive every combination
// directly against a real, production fact-kind/family pair without
// mutating package-level state.
func classifyKindConsumer(kind, family string, hasConsumer, disclosed, admissionExempt bool) (ok bool, reason string) {
	if disclosed && hasConsumer && !admissionExempt {
		return false, fmt.Sprintf(
			"fact kind %q (family=%q) is disclosed as unconsumed in grandfatheredUnconsumedKinds, "+
				"but a real consumer was detected — the disclosure is stale and must be removed from "+
				"kind_disclosure_ledger.go (grandfatheredUnconsumedKinds and kindDisclosureEntries)",
			kind, family,
		)
	}
	if hasConsumer {
		return true, ""
	}
	if disclosed {
		return true, ""
	}
	return false, fmt.Sprintf(
		"fact kind %q (family=%q) has no detectable consumer and is not disclosed — "+
			"three legal exits: (1) add a consumer (typed decode seam, reducer handler, or query read model), "+
			"(2) add the kind to grandfatheredUnconsumedKinds in kind_disclosure_ledger.go with code-anchor evidence, "+
			"(3) remove the kind from specs/fact-kind-registry.v1.yaml",
		kind, family,
	)
}
