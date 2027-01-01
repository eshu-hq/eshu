// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package payloadusage

// defaultRawPayloadExemptions is the reviewed raw-payload exemption list.
// It lives in this file (not rawpayload.go) to keep both under the
// 500-line file cap; every entry carries its justification inline.
func defaultRawPayloadExemptions() []RawPayloadExemption {
	return []RawPayloadExemption{
		{Path: "go/internal/relationships/argocd_generator_config.go", Accessor: rawPayloadIndexAccessor, Key: "parsed_file_data"},
		{Path: "go/internal/relationships/evidence.go", Accessor: rawPayloadIndexAccessor, Key: "artifact_type"},
		{Path: "go/internal/relationships/evidence.go", Accessor: rawPayloadIndexAccessor, Key: "parsed_file_data"},
		{Path: "go/internal/relationships/evidence.go", Accessor: rawPayloadIndexAccessor, Key: "repo_id"},
		{Path: "go/internal/relationships/evidence_content_index.go", Accessor: rawPayloadIndexAccessor, Key: "content"},
		{Path: "go/internal/relationships/evidence_content_index.go", Accessor: rawPayloadIndexAccessor, Key: "content_body"},
		{Path: "go/internal/relationships/evidence_content_index.go", Accessor: rawPayloadIndexAccessor, Key: "content_path"},
		{Path: "go/internal/relationships/evidence_content_index.go", Accessor: rawPayloadIndexAccessor, Key: "relative_path"},
		{Path: "go/internal/relationships/evidence_canonical.go", Accessor: rawPayloadIndexAccessor, Key: "commit_sha"},
		{Path: "go/internal/storage/postgres/serviceevidence/incident_routing_evidence_loader.go", Accessor: "incidentRoutingPayloadMap", Key: "service"},
		// crossplaneRedriveXRDFields (issue #5476's cross-scope SATISFIED_BY
		// redrive sweep) reads a CrossplaneXRD content_entity fact's
		// entity_metadata to extract the XRD's (group, claim_kind) and
		// (group, kind) join keys (issue #12641).
		// content_entity is parser output: every entity_type's extra fields
		// (Variable, Function, K8sResource, CrossplaneXRD, ...) live under
		// entity_metadata as an untyped bag, and content_entity has no typed
		// factschema struct -- github.com/eshu-hq/eshu-sdk/factschema models only collector-emitted
		// families (AWS, IAM, incident, ...), never parsed code/content
		// entities, so there is no seam to migrate to. The reducer's own
		// pre-existing SATISFIED_BY correlation
		// (internal/reducer/kubernetes/crossplane/satisfied_by_edge_rows.go's
		// crossplaneEntityMetadataString) reads this exact field the exact
		// same raw way; this exemption keeps the sweep's read consistent with
		// that already-established pattern rather than inventing a one-off
		// typed struct ahead of a content_entity family migration this change
		// does not own.
		{Path: "go/internal/storage/postgres/crossplane/sweep.go", Accessor: rawPayloadIndexAccessor, Key: "entity_metadata"},
		// The repository-catalog payload parser moved from the Postgres ingestion
		// path to contract/relationship.RepositoryCatalogEntry (aliased in
		// relationships) so Ifá can derive the same catalog offline (#4394 T2).
		// The reads are unchanged (still pre-typed repository payload keys);
		// the exemption follows the code to its current home.
		{Path: "go/internal/contract/relationship/catalog.go", Accessor: "catalogPayloadString", Key: "graph_id"},
		{Path: "go/internal/contract/relationship/catalog.go", Accessor: "catalogPayloadString", Key: "name"},
		{Path: "go/internal/contract/relationship/catalog.go", Accessor: "catalogPayloadString", Key: "repo_id"},
		{Path: "go/internal/contract/relationship/catalog.go", Accessor: "catalogPayloadString", Key: "repo_name"},
		{Path: "go/internal/contract/relationship/catalog.go", Accessor: "catalogPayloadString", Key: "repo_slug"},
		// remote_url feeds CatalogEntry.RemoteURL, the strict cross-repo URL
		// resolution primitive discoverStructuredFluxEvidence uses (issue #5483
		// C2). Same untyped repository-payload pattern as the sibling reads
		// above; the repository fact kind has no typed struct yet.
		{Path: "go/internal/contract/relationship/catalog.go", Accessor: "catalogPayloadString", Key: "remote_url"},
		{Path: "go/tools/internal/replay/offlinetier/delta.go", Accessor: rawPayloadIndexAccessor, Key: "path"},
		{Path: "go/tools/internal/replay/offlinetier/materialization.go", Accessor: "optionalString", Key: "needs"},
		{Path: "go/tools/internal/replay/offlinetier/materialization.go", Accessor: "requireInt", Key: "depth"},
		{Path: "go/tools/internal/replay/offlinetier/materialization.go", Accessor: "requireString", Key: "dir_path"},
		{Path: "go/tools/internal/replay/offlinetier/materialization.go", Accessor: "requireString", Key: "file_path"},
		{Path: "go/tools/internal/replay/offlinetier/materialization.go", Accessor: "requireString", Key: "language"},
		{Path: "go/tools/internal/replay/offlinetier/materialization.go", Accessor: "requireString", Key: "name"},
		{Path: "go/tools/internal/replay/offlinetier/materialization.go", Accessor: "requireString", Key: "parent_path"},
		{Path: "go/tools/internal/replay/offlinetier/materialization.go", Accessor: "requireString", Key: "path"},
		{Path: "go/tools/internal/replay/offlinetier/materialization.go", Accessor: "requireString", Key: "relative_path"},
		{Path: "go/tools/internal/replay/offlinetier/materialization.go", Accessor: "requireString", Key: "repo_id"},
		{Path: "go/tools/internal/replay/offlinetier/materialization.go", Accessor: "requireString", Key: "uid"},
		// The relationship-reference side table records the source repo_id for
		// candidate content/file/cloud-relationship facts so the deferred
		// backfill can keep exact self-exclusion semantics while avoiding
		// per-candidate regex scans.
		{Path: "go/internal/storage/postgres/facts/keys/relationship_reference.go", Accessor: rawPayloadIndexAccessor, Key: "repo_id"},
		// content_entity manifest and package registry facts have no typed
		// factschema seam. Keep each readiness sidecar input key explicit.
		{Path: "go/internal/storage/postgres/facts/keys/package_manifest_consumption.go", Accessor: "PackageManifestMetadataString", Key: "package_manager"},
		{Path: "go/internal/storage/postgres/facts/keys/package_manifest_consumption.go", Accessor: "PackageManifestPayloadString", Key: "repo_id"},
		{Path: "go/internal/storage/postgres/facts/keys/package_manifest_consumption.go", Accessor: "PackageManifestPayloadString", Key: "entity_type"},
		{Path: "go/internal/storage/postgres/facts/keys/package_manifest_consumption.go", Accessor: "PackageManifestMetadataString", Key: "config_kind"},
		{Path: "go/internal/storage/postgres/facts/keys/package_manifest_consumption.go", Accessor: "PackageManifestPayloadString", Key: "entity_name"},
		{Path: "go/internal/storage/postgres/facts/keys/package_manifest_consumption.go", Accessor: "PackageManifestMetadataString", Key: "lockfile_unsupported_feature"},
		{Path: "go/internal/storage/postgres/facts/keys/package_manifest_consumption.go", Accessor: "packageManifestMetadataBool", Key: "source_ambiguous"},
		// #8824: a central version pin (NuGet PackageVersion) is never package
		// consumption, so the sidecar predicate drops it by this flag.
		{Path: "go/internal/storage/postgres/facts/keys/package_manifest_consumption.go", Accessor: "centralFlagText", Key: "central_version_declaration"},
		// #8961: an sbt row joins the Maven artifact it publishes, which only
		// these two keys name; the sbt parser writes both (go/internal/parser/sbt).
		{Path: "go/internal/storage/postgres/facts/keys/package_manifest_consumption.go", Accessor: "PackageManifestMetadataString", Key: "sbt_cross_version"},
		{Path: "go/internal/storage/postgres/facts/keys/package_manifest_consumption.go", Accessor: "PackageManifestMetadataString", Key: "sbt_binary_artifact"},
		{Path: "go/internal/storage/postgres/facts/keys/package_manifest_consumption.go", Accessor: "PackageManifestMetadataString", Key: "namespace"},
		{Path: "go/internal/storage/postgres/facts/keys/package_manifest_consumption.go", Accessor: rawPayloadIndexAccessor, Key: "entity_metadata"},
		{Path: "go/internal/storage/postgres/facts/keys/package_registry_identity.go", Accessor: "PackageManifestPayloadString", Key: "package_id"},
		{Path: "go/internal/storage/postgres/facts/keys/package_registry_identity.go", Accessor: "PackageManifestPayloadString", Key: "ecosystem"},
		{Path: "go/internal/storage/postgres/facts/keys/package_registry_identity.go", Accessor: "PackageManifestPayloadString", Key: "raw_name"},
		{Path: "go/internal/storage/postgres/facts/keys/package_registry_identity.go", Accessor: "PackageManifestPayloadString", Key: "normalized_name"},
		{Path: "go/internal/storage/postgres/facts/keys/package_registry_identity.go", Accessor: "PackageManifestPayloadString", Key: "namespace"},
		{Path: "go/internal/storage/postgres/serviceevidence/service_vulnerability_advisory_loader.go", Accessor: "payloadString", Key: "advisory_id"},
		{Path: "go/internal/storage/postgres/serviceevidence/service_vulnerability_advisory_loader.go", Accessor: "payloadString", Key: "confidence"},
		{Path: "go/internal/storage/postgres/serviceevidence/service_vulnerability_advisory_loader.go", Accessor: "payloadString", Key: "cve_id"},
		{Path: "go/internal/storage/postgres/serviceevidence/service_vulnerability_advisory_loader.go", Accessor: "payloadString", Key: "ecosystem"},
		{Path: "go/internal/storage/postgres/serviceevidence/service_vulnerability_advisory_loader.go", Accessor: "payloadString", Key: "epss_probability"},
		{Path: "go/internal/storage/postgres/serviceevidence/service_vulnerability_advisory_loader.go", Accessor: "payloadString", Key: "package_name"},
		{Path: "go/internal/storage/postgres/serviceevidence/service_vulnerability_advisory_loader.go", Accessor: "payloadString", Key: "repository_id"},
		{Path: "go/internal/storage/postgres/serviceevidence/service_vulnerability_advisory_loader.go", Accessor: "payloadString", Key: "selected_severity_label"},
		{Path: "go/internal/storage/postgres/serviceevidence/service_vulnerability_advisory_loader.go", Accessor: "payloadBool", Key: "known_exploited"},
		{Path: "go/internal/storage/postgres/serviceevidence/service_vulnerability_advisory_loader.go", Accessor: rawPayloadIndexAccessor, Key: "provenance"},
		{Path: "go/internal/storage/postgres/intents/store.go", Accessor: "sharedIntentPayloadString", Key: "acceptance_unit_id"},
		{Path: "go/internal/storage/postgres/intents/store.go", Accessor: "sharedIntentPayloadString", Key: "scope_id"},
		{Path: "go/internal/storage/postgres/intents/history.go", Accessor: "sharedIntentPayloadString", Key: "intent_type"},
		{Path: "go/internal/storage/postgres/intents/history.go", Accessor: "sharedIntentPayloadString", Key: "repo_id"},
		{Path: "go/internal/storage/postgres/intents/history.go", Accessor: "sharedIntentPayloadStringSlice", Key: "delta_file_paths"},
		// #10204: union-leg narrowing reads file relative_path +
		// parsed_file_data definitions; no SDK seam covers definition
		// package_id. Filter-only reads; unparseable payloads keep rows.
		{Path: "go/internal/storage/postgres/facts/store/active_code_call_symbol_legs.go", Accessor: rawPayloadIndexAccessor, Key: "relative_path"},
		{Path: "go/internal/storage/postgres/facts/store/active_code_call_symbol_legs.go", Accessor: rawPayloadIndexAccessor, Key: "parsed_file_data"},
		// #10875: the relationship lookup-key writer derives its v1 family /
		// marker columns from the fact's own envelope at save time (#10861
		// D2). Each read mirrors one arm of the legacy text-search predicate
		// the keyed reader replaces, so the keyed set equals the legacy set;
		// the content/file/gcp fact kinds have no typed factschema seam for
		// these predicate fields.
		{Path: "go/internal/storage/postgres/facts/keys/relationship_reference.go", Accessor: "RelationshipReferencePayloadText", Key: "artifact_type"},
		{Path: "go/internal/storage/postgres/facts/keys/relationship_reference.go", Accessor: rawPayloadIndexAccessor, Key: "parsed_file_data"},
		// #10875: the security-alert key writer explodes the six legacy
		// filter arms (repository, package, cve scalar+array, advisory
		// scalar+array) into key rows in the same save transaction. Values
		// are stored verbatim so the keyed EXISTS set equals the legacy
		// six-arm set; the security-alert kinds have no typed seam for
		// these id fields.
		{Path: "go/internal/storage/postgres/facts/keys/security_alert_reconciliation.go", Accessor: rawPayloadIndexAccessor, Key: "repository_id"},
		{Path: "go/internal/storage/postgres/facts/keys/security_alert_reconciliation.go", Accessor: rawPayloadIndexAccessor, Key: "package_id"},
		{Path: "go/internal/storage/postgres/facts/keys/security_alert_reconciliation.go", Accessor: rawPayloadIndexAccessor, Key: "cve_ids"},
		{Path: "go/internal/storage/postgres/facts/keys/security_alert_reconciliation.go", Accessor: rawPayloadIndexAccessor, Key: "cve_id"},
		{Path: "go/internal/storage/postgres/facts/keys/security_alert_reconciliation.go", Accessor: rawPayloadIndexAccessor, Key: "ghsa_ids"},
		{Path: "go/internal/storage/postgres/facts/keys/security_alert_reconciliation.go", Accessor: rawPayloadIndexAccessor, Key: "advisory_id"},
		// #11942: the argocd_manifest_scope_index ingestion observer derives
		// per-generation ArgoCD bearing and generator-config flags at save time
		// mirroring the legacy SQL predicates (artifact_type, parsed_file_data,
		// content_path, relative_path) on content/file/gcp_cloud_relationship
		// envelopes, which have no typed factschema seam for these fields.
		{Path: "go/internal/storage/postgres/backfill/argocd_scope_index_observer.go", Accessor: rawPayloadIndexAccessor, Key: "artifact_type"},
		{Path: "go/internal/storage/postgres/backfill/argocd_scope_index_observer.go", Accessor: rawPayloadIndexAccessor, Key: "parsed_file_data"},
		{Path: "go/internal/storage/postgres/backfill/argocd_scope_index_observer.go", Accessor: rawPayloadIndexAccessor, Key: "content_path"},
		{Path: "go/internal/storage/postgres/backfill/argocd_scope_index_observer.go", Accessor: rawPayloadIndexAccessor, Key: "relative_path"},
	}
}
