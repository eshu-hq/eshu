// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package securityalert owns the security-alert reconciliation family:
// comparing provider-reported repository security alerts (GitHub Dependabot
// and equivalent collectors, decoded through the typed
// security_alert.repository_alert seam) against Eshu-owned dependency
// consumption and supply-chain-impact evidence, and publishing a durable
// per-alert comparison verdict without itself promoting an alert into impact
// truth.
//
// It covers the reconciliation decision builders (BuildSecurityAlertReconciliations,
// BuildSecurityAlertReconciliationsWithQuarantine), the reducer handler
// (SecurityAlertReconciliationHandler), the domain definition
// (SecurityAlertReconciliationDomainDefinition), and the Postgres writer
// (PostgresSecurityAlertReconciliationWriter, which optionally mirrors rows
// into security_alert_reconciliations_current through
// ReconciliationReadModelWriter). SecurityAlertReconciliationDecision
// is the family's canonical output row, and SecurityAlertReconciliationStatus
// names the possible comparison outcomes (matched, unmatched, stale,
// dismissed, fixed, provider_only, unsupported, ambiguous).
//
// The decoded evidence shapes the matching logic joins are
// ProviderSecurityAlert, SecurityAlertConsumption and SecurityAlertImpact.
// ExtractProviderSecurityAlerts and
// ExtractProviderSecurityAlertsWithQuarantine decode provider alerts off the
// typed seam, ExtractSecurityAlertConsumptions and
// SecurityAlertPackageNameCandidates assemble the consumption side, and
// SecurityAlertRepositoryScopeMatches and SecurityAlertIDMatches are the
// SecurityAlertIDMatches decide which recorded consumption an alert
// reconciles against. ExactSecurityAlertConsumptions and
// SelectSecurityAlertConsumption (#11121) expose the same candidate set and
// pick rule so supply_chain_impact can classify each installed version of the
// alerted package once, while reconciliation keeps its single pick.
//
// Those eleven names -- ProviderSecurityAlert, SecurityAlertConsumption,
// SecurityAlertImpact, ExtractProviderSecurityAlerts,
// ExtractProviderSecurityAlertsWithQuarantine,
// ExtractSecurityAlertConsumptions, SecurityAlertPackageNameCandidates,
// SecurityAlertReconciliationDomainDefinition, ExactSecurityAlertConsumptions,
// SecurityAlertRepositoryScopeMatches and SecurityAlertIDMatches -- were all
// unexported inside the reducer root before the #6061 move. Each is exported
// here because a caller now sits outside this package: the reducer root's
// remaining supply_chain_impact family, its domain registration, or this
// package's root-side tests. SecurityAlertImpact is the exception worth
// naming: it has no consumer outside this package today, and is exported for
// symmetry with the two evidence shapes beside it rather than out of
// necessity.
//
// # The manifest-consumption injection seam
//
// One piece of the family's behavior does not live here: reconciling a
// provider alert against repository manifest/lockfile dependency evidence.
// That logic (ExtractSecurityAlertManifestConsumptions,
// packages/correlation/security_alert_manifest_dependency_match.go, moved out
// of the reducer root with the package correlation family in issue #6061 and
// exported) depends on ExtractPackageManifestDependencies and
// PackageConsumptionKeys -- package-identity decode and normalization logic
// owned by that family. A family subpackage may never import the reducer
// root, and this package never imports a sibling family directly, so this
// package exposes ManifestConsumptionExtractor, a function type both
// BuildSecurityAlertReconciliations/WithQuarantine and
// SecurityAlertReconciliationHandler (its ExtractManifestConsumptions field)
// accept as an injected dependency. The handler has exactly one production
// construction site, defaults_additive_domains_supply_chain.go, where the
// reducer root wires correlation.ExtractSecurityAlertManifestConsumptions in;
// security_alert.go calls that same bridge directly rather
// than through a builder, so it is not a construction site. The reducer root's own test
// files exercise the real manifest-matching behavior end to end
// (security_alert_reconciliation_lockfile_test.go,
// security_alert_scoped_npm_test.go) because this package cannot build a
// working extractor on its own. Passing a nil extractor to the exported
// builders is valid and simply skips the manifest-consumption half of the
// evidence set, which is how this package's own tests build. The handler's
// Handle is deliberately stricter: it rejects a nil
// ExtractManifestConsumptions, because on the reducer intent path a missing
// bridge is a forgotten wire, not an evidence gap, and it would silently
// commit every lockfile-only alert as provider_only.
//
// The package never imports the parent reducer package. Everything else it
// needs from the reducer's shared vocabulary comes from leaf packages
// instead: contract for the domain, intent, and result types; factload for
// fact loading; factdecode for quarantine handling and its
// QuarantinedFact/InputInvalidSubSignals/RecordQuarantinedFacts; factwrite for
// the batched fact-row writer; payloadcore for payload accessors and string
// helpers; and schemadecode for the sdk/go/factschema
// security_alert.repository_alert decode seam. activeRepositoryFactLoader and
// activePackageManifestDependencyFactLoader are declared locally rather than
// imported (reconciliation_handler.go): the concrete loader
// root wires into every family's handler is the one shared factload.FactLoader,
// and Go interfaces are satisfied structurally, so it also satisfies these
// local declarations without duplicating any logic -- the same pattern
// internal/reducer/code/taint's graph_ports.go established. A handful of
// small, pure helpers this package's own logic touches
// (package-name-from-purl/package-ID parsing, the dependency-scope and
// exact-version-match fallbacks, the evidence-kind default, the
// package-source-repository envelope-kind scan) are declared
// locally rather than imported for the same reason. Some are still shared
// with a root family and are copies; the two the move left with no other
// caller (the root's former payloadBoolPointer and supplyChainDependencyScope)
// are deleted from root in the same change and live only here. Each names its
// root source and history in a doc comment at its definition.
//
// The manifest-consumption bridge lives in the package correlation family
// (packages/correlation/security_alert_manifest_dependency_match.go) and this
// package re-exports nothing else:
// every other reducer-root or module caller now names this package's
// exported symbols directly: cmd/reducer names
// PostgresSecurityAlertReconciliationWriter, internal/storage/postgres names
// SecurityAlertReconciliationFactFilter, and internal/replay/costcounting's
// cost test names SecurityAlertReconciliationDecision along with Matched,
// Write, and the writer. Nothing under internal/query imports this package.
// So the import direction stays one-way -- root and its remaining
// supply_chain_impact family depend on securityalert, never the reverse.
// The scoped supports drain's Go key predicate,
// SecurityAlertSupportsKeyMatches, is named here too:
// internal/storage/postgres calls it to keep the support rows the downstream
// admission predicate (via SecurityAlertIDMatches) can accept satisfies it,
// can accept, canonicalizing package IDs via packageidentity and folding
// combined CVE/GHSA IDs against cve_id, advisory_id, and
// provenance.advisory_sources. Before calling loadActiveEvidence on
// alert-triggered intents, SecurityAlertReconciliationHandler.Handle loads
// active repository facts and expands filter.RepositoryIDs with matching
// canonical repository IDs so the repository-arm-only supports drain reaches
// canonical impact findings (#12420).
//
// Telemetry: the handler records quarantined
// security_alert.repository_alert facts (a payload missing its required
// repository_id) through factdecode.RecordQuarantinedFacts, which feeds the
// shared eshu_dp_reducer_input_invalid_facts_total counter, and reports
// SubSignals["input_invalid_facts"] on its Result. Its writes are covered by the same
// eshu_dp_reducer_executions_total / eshu_dp_reducer_run_duration_seconds /
// eshu_dp_reducer_handler_duration_seconds / eshu_dp_reducer_queue_wait_seconds
// signals every reducer handler execution emits; each pass also emits a
// structured INFO progress log ("security alert reconciliation pass completed")
// and populates Result.SubDurations (load/match/write) and Result.SubSignals
// (alerts_loaded/alerts_admitted/decisions_written/batches and partition
// metadata when partitioned; #12475). The one family-specific instrument is
// eshu_dp_security_alert_reconciliation_impact_wait_total (#8827).
//
// For org-wide multi-repository generations (#12475), the handler honors
// partition_repository_ids payloads emitted by the projector, chunks large
// unpartitioned scopes into bounded repository/alert batches, indexes active
// repositories, consumptions, and impacts in O(N), and persists already-final
// ready decisions (matched, dismissed, fixed, stale, provider_only,
// unsupported, ambiguous) before deferring on remaining waiting alerts so
// reducer_readback flips available instead of starving at zero facts.
// A partition that excludes unscoped alerts loads its trigger alerts through
// the loader's optional ListSecurityAlertPartitionFacts indexed read instead
// of the whole generation's trigger kinds (#12962; partition_load.go), then
// still applies the in-memory partition filter. Partition 0, unpartitioned
// intents, and loaders without the read keep the kind-filtered generation
// read; the pass log names the path as trigger_load. Similarly, on
// alert-triggered passes when the loader offers
// ListActivePackageManifestDependencyFactsByScopes, the active repository
// catalog carries scopes, and every alert in a batch resolves to at least one
// active repository scope, the handler reads manifest dependencies only for
// those matched scopes (caching them across batches of the same pass) instead
// of scanning the fleet-wide package-manifest index, and reports the path as
// manifest_load. Alerts whose repository is absent from the active catalog,
// unscoped alerts, and package-registry triggers fall back to the fleet-wide
// package read (#12989).
//
// While the supply_chain_impact work of the same scope generation is in flight,
// a reconciliation waiting on impact evidence defers with the non-counting
// ImpactNotReadyFailureClass instead of spending an attempt, bounded by elapsed
// time (#8827). On a re-wake whose prior failure is ImpactNotReadyFailureClass,
// if the pre-load probe still sees in-flight impact work inside that same
// ProducerReadinessMaxWait bound, Handle defers before loading triggers, active
// evidence, supports, or manifests; first attempts, other failure classes,
// settled probes, and bound-exceeded probes still run the full pass (#13034).
// When every impact work item of the generation succeeded the
// answer is already final, so the handler writes its genuine no-match on the
// first run instead of spending its counting defers: the producer_settled
// outcome at INFO and no impact_wait_outcome on the rows (#9053). At the
// handler's own attempt cap it writes unmatched decisions and says so: a
// counter outcome, a WARN log, a sub signal, and (#8956) the closed
// impact_wait_outcome on each waiting row.
//
// An optional ScanningAlertProjector hook projects the generation's code and
// secret scanning alert facts into security_scanning_alerts_current before
// evaluation, on an unpartitioned intent or partition 0 only (#12257). Its
// error fails the intent, and its quarantined facts merge into the handler's
// list through factdecode.DedupeQuarantined. When any scanning alert or
// tombstone names a non-canonical repository_id, the hook hands the
// projector the graph's fail-closed repository resolver below, so rows are
// keyed by the canonical repository id the read-model queries and scoped
// repository grants filter on (#12784); both projections share one active
// repository catalog read per pass. On an unpartitioned scope-retirement intent
// (reducercontract.IsScopeRetirement, #9071), the hook instead runs the fenced
// PurgeRetiredScopeScanningAlerts call so retired scopes clear both
// security_scanning_alerts_current and security_scanning_alert_coverage_current
// without purging a newer re-activated non-retirement generation.
//
// An optional SecurityAlertGraphProjector hook (GraphProjector) runs right
// after it under the same once-per-generation gate, loads all three alert
// kinds, and projects metadata-only SecurityAlert nodes into the Neo4j
// supply-chain graph (#12258). Its error fails the intent. It resolves each
// alert's provider-scoped repository_id to the canonical repository id over
// the active repository catalog (#12260), failing closed on no match or more
// than one, so FLAGS_REPOSITORY and SecurityAlert.repository_id carry the
// same repository:r_<hex> id the Repository node and the retirement cascade
// use.
package securityalert
