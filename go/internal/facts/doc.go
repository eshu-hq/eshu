// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package facts defines the durable fact models and queue contracts that Eshu
// writes before graph projection.
//
// Facts are the contract between collection, parsing, queueing, projection,
// and reducer-owned materialization. Types in this package describe source
// truth in a form that survives retries, repair, and replay; consumers must
// treat fact identifiers and shapes as stable on-disk records. New fields
// must be additive and back-compatible, and convenience fields that only
// help one caller belong elsewhere.
//
// # The fact-kind registry and schema-version dispatch
//
// FactKindRegistry, FactKindRegistryEntryFor, CoreFactKinds, IsCoreFactKind,
// and SchemaVersion are backed by the registry generated from the typed
// fact-family contract declarations in this tree (contract.Declare; see
// internal/facts/contract), so schema version, lifecycle owner,
// reducer domain, projection hook, admission hook, read surface, truth
// profile, semantic policy gate, and no-provider posture cannot drift from
// the accepted contracts. SchemaVersion, SupportedSchemaVersions,
// ClassifySchemaVersion, and ValidateSchemaVersion expose the central
// fact-schema-version registry: one dispatch over every per-family schema
// version so reducers, projectors, the component activation path, and
// API/MCP/CLI diagnostics classify a collector's fact version the same way.
// The Compatibility classes (supported, unsupported_major,
// unsupported_minor, unknown_kind) implement the documented compatibility
// contract: a major change is rejected with no silent fallback, a minor or
// patch ahead of the supported version is not yet authoritative, and
// out-of-tree component kinds are unknown to core compatibility.
//
// Every versioned core family is listed in schemaVersionFamilies, which
// flattens each family's <Family>FactKinds and <Family>SchemaVersion pair
// into one registry. Two families claiming one kind is a programming error,
// so the flattening panics rather than picking a winner;
// ValidateFactKindRegistry is what triggers it, and every registry test
// calls that.
//
// # Fact domain families
//
// DomainFamily and DomainFamilyForFactKind map every registered core fact
// kind, extracted satellite kind (collector-aws-cloud.*), and documented legacy
// fact kind deterministically to one of eight immutable storage partition
// families (code, documentation, cloud_infra, identity_secrets,
// kubernetes_runtime, supply_chain, operations, reducer_derived) for ADR
// #11944. Blank and unmapped kinds fail closed with ErrUnknownFactDomainFamily;
// there is no default family. The trim is ASCII-only to match SQL migration
// 506's btrim set, and AllFactKindDomainFamilies returns an isolated copy of
// the closed map for dynamic parity checks and writer binding. Changing an
// existing kind's assigned DomainFamily after release is forbidden without an
// explicit data migration.
//
// # Delta-union overlay
//
// ParseDeltaScope reads a delta repository fact into DeltaScope, including
// DeltaScope.DeltaIncremental (from delta_incremental: true) to distinguish
// incremental activeCommit..newRef deltas from legacy cumulative deltas.
// OverlayDeltaBase merges one delta layer over a base fact slice, and
// OverlayDeltaChain folds a chronological chain [D1, ..., Dk] over a base full
// generation F, failing closed if any layer lacks a delta_generation repository
// fact and shallow-cloning the final delta repository fact with synthesized
// net delta_relative_paths and delta_deleted_relative_paths on multi-link
// chains without mutating caller payloads.
//
// # Nested fact families
//
// Issue #6776 nested four fact-family groups into their own packages so this
// directory drops back under the 40-non-test-file cap the dirgate linter
// enforces. Each nested package's doc.go owns its family's contract,
// including its private-data boundary:
//
//   - go/internal/facts/cloud — AWS, Azure, GCP, Kubernetes live-cluster,
//     and Terraform state evidence, plus the derived EC2 instance, RDS
//     instance, S3 bucket, and S3 external-principal-grant posture facts.
//   - go/internal/facts/code — parser-emitted code-intelligence evidence:
//     dataflow scan markers and per-function records, function taint sources
//     and summaries, and resolved intraprocedural and interprocedural taint
//     findings.
//   - go/internal/facts/docs — the documentation fact family: sources,
//     documents, sections, links, entity mentions, non-authoritative claim
//     candidates, findings, evidence packets, and the bounded source-ACL
//     vocabulary. It is named docs, not documentation, because go/build
//     excludes every .go file in a package named documentation.
//   - go/internal/facts/supply/chain — OCI registry, language package
//     registry, SBOM and attestation, vulnerability intelligence, and
//     vulnerability suppression evidence.
//
// Shared payload substrate — StableID and the pointer/JSON-shape helpers a
// family's encoders use — lives in go/internal/facts/encode, because this
// package imports the nested families and a nested family therefore cannot
// import it back.
//
// Those moves kept a transitional compatibility surface in this package
// (compat_cloud.go, compat_supply_chain.go, compat_code.go,
// compat_cloud_posture.go, compat_docs.go): each entry was an alias or a
// thin forwarder with no behavior change. Issue #6950 moved every caller
// onto the nested packages and deleted each emptied entry, so no compat
// surface remains.
//
// # Families that remain here
//
// Secrets/IAM posture fact kind constants and schema-version helpers live
// in go/internal/facts/identity for source facts reported by the secrets_iam_posture family: IAM
// principals, trust policy statements, permission policy statements, policy
// attachments, permissions boundaries, instance profiles, optional Access
// Analyzer findings, Kubernetes ServiceAccount and RBAC metadata, workload
// identity usage, token posture, IRSA annotation evidence, EKS Pod Identity
// association metadata, Vault auth mounts and roles, Vault ACL policy
// summaries, Vault identity aliases and entities, Vault KV metadata, Vault
// secret-engine mounts, and coverage warnings. These facts preserve
// provider-native identity while omitting raw policy JSON, condition values,
// credentials, session tokens, raw Kubernetes subject names, Secret names,
// projected tokens, Vault tokens, AppRole secret IDs, raw Vault paths, key
// names, policy bodies, custom metadata values, and private URLs; reducers
// own all trust-chain, effective RBAC, Vault policy interpretation, and
// graph promotion decisions.
//
// CI/CD run fact kind constants and schema-version helpers live here for
// pipeline definition, run, job, step, artifact, trigger, environment, and
// warning evidence reported by providers. Provider security alert fact kind
// constants and schema-version helpers live here for repository-scoped
// provider alert evidence; reducers reconcile those alerts with owned
// dependency and impact facts.
//
// Incident-context fact kind constants and schema-version helpers live in
// go/internal/facts/incident for incident, lifecycle-event, and
// change-event source evidence reported by incident systems.
// Incident-routing fact kind constants and schema-version helpers live in
// go/internal/facts/incident for applied PagerDuty and alert-route
// evidence observed from Terraform state and optional live PagerDuty
// service/integration observations; reducers compare that evidence with
// declared source and applied/live provider facts before presenting routing
// truth.
//
// Jira work-item fact kind constants and schema-version helpers live here
// for issue, transition, external-link, project metadata, issue-type
// metadata, status metadata, workflow metadata, field metadata, and
// metadata-warning source evidence. Metadata facts keep raw names,
// descriptions, private URLs, custom-field IDs, and user identifiers out of
// the payload while preserving fingerprints and bounded categories for
// reader context.
//
// Observability fact kind constants and schema-version helpers live here for
// declared, applied, and observed Grafana-stack evidence, including folders,
// metric scrape config, metric rules, metric routes, log routes, trace
// routes, and coverage warnings; reducers compare those facts before
// presenting coverage or drift truth.
//
// Semantic evidence fact kind constants and schema-version helpers live in
// go/internal/facts/semantic for optional LLM-assisted documentation
// observations and code hints. They
// preserve source, chunk, provider-profile, prompt-version, redaction,
// policy, confidence, freshness, and replay metadata while keeping model
// output provenance-only until reducer or query consumers admit it. Semantic
// facts never carry raw provider keys, prompt payloads, private provider
// responses, bearer tokens, or secret values, and they do not directly
// promote service, deployment, runtime, vulnerability, or infrastructure
// truth. ValidateSemanticDocumentationObservationPayload and
// ValidateSemanticCodeHintPayload fail closed when semantic output lacks
// replay provenance or asks for direct canonical promotion. The semantic
// payloads reuse the documentation family's ACLSummary and EvidenceRef
// shapes through go/internal/facts/docs.
//
// Service catalog fact kind constants and schema-version helpers live here
// for provider-native entity, ownership, repository link, dependency, API,
// operational link, scorecard, and warning evidence. Scanner-worker fact
// kind constants and schema-version helpers live here for source facts
// produced by isolated security analyzers, including coverage and
// unsupported analyzer evidence; reducers remain responsible for admitting
// any user-facing findings from that evidence. CODEOWNERS, submodule, and
// reducer-derived fact kind constants and schema-version helpers live here
// for repository ownership declarations, submodule pointers, isolated
// branch/config overlay observations (ref_overlay, issue #5393), and the
// facts the reducer itself emits.
//
// Supply-chain impact snapshot DTOs live here in impact_snapshot.go and
// impact_snapshot_fold.go: AuthorizedStaticSupplyChainImpactLoad,
// AuthorizedStaticSupplyChainImpactExpansion, AuthorizedScanImpactEvidence,
// AuthorizedSupplyChainImpactLoad, ManifestDependencyView,
// ManifestDependencyGeneration, ManifestDependencyReader, FileFoldAdder,
// FoldAdd, and PayloadBudgetSpent. These are the envelope-bearing views the
// Postgres storage layer produces and the supply-chain reducer consumes. The
// views carry Envelope slices, which Layer 0 (go/internal/contract/**) must
// not name, so the structs live in this leaf instead of beside either side:
// storage constructs them without importing an upper package and the reducer
// names them, via historic type aliases, without a storage import. The
// reducer keeps its historic spellings as aliases, so handler, evidence, and
// fan-out code is unchanged: the structs moved, the spellings did not.
//
// Every DTO is plain data: fact envelopes plus scalar keys, tokens, and
// status fields. Loads assemble their own copies (see the clone helpers in
// the storage layer), so a DTO never aliases storage-internal row buffers,
// and consumers treat the envelope slices as read-only snapshots of one
// read-only transaction. This is a declarations surface: struct and func
// types only. It performs no I/O, holds no SQL, and admits nothing. The
// snapshot SQL lives in go/internal/storage/postgres; the expansion,
// classification, and marker logic that reads these views lives in
// go/internal/reducer/supplychain.
package facts
