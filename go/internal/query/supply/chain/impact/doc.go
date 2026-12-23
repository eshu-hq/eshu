// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package impact implements the supply-chain impact query read models: the
// reducer-owned vulnerability impact findings (PostgresFindingStore,
// bounded list/explain reads over active impact-finding facts), the impact
// aggregates (PostgresAggregateStore, counts and inventory
// rollups), the GroupedInventoryStore port for the service, workload, and
// environment grouped inventory (#9873), the evidence-readiness snapshots
// (PostgresReadinessStore, per-family counts and freshness),
// the read-time runtime-context and runtime-environment evidence joins
// (including #12160 digest-scoped Kubernetes live namespace environment
// attribution, #5434 token-gated, fail-closed on cluster+repo grants, and
// #12341 digest-scoped ECS deployment-account environment attribution,
// ECS service_kind only, fail-closed on the scope-id grant), the
// scanner-filter and suppression-mutation Postgres adapters, and the
// remediation, path, priority, version-resolution, and source-state read
// models the findings handlers assemble into responses.
//
// It moved out of root package query (#6060 lane A) so this family can be
// read, tested, and changed without pulling in the rest of the query surface.
// It depends only on dependency-neutral leaves -- querycontract (row-value
// decoders, HTTP param/error writers), decode (classified fact-decode
// failures), sdk/go/factschema (the typed source-fact decode seams),
// array, postgres (the suppression-mutation storage adapter),
// storage/postgres/facts/payload (exact-int64 fact payload decoding), and
// truth --
// never on root package query itself, which would create an import cycle:
// root's compat_supply_chain.go imports this package for the
// compatibility aliases cmd/api, cmd/mcp-server, internal/serviceintelhttp,
// and internal/cli still use.
//
// Three contracts callers must hold. A findings-list caller must scope the
// filter (HasScope): an unscoped read over the whole impact-finding corpus is
// rejected before any SQL runs, and the page limit is bounded by
// supplyChainImpactFindingMaxLimit. A readiness caller must anchor the query
// (CVE, package, repository, subject digest, or image reference); derived
// scanner filters alone do not open a source-fact scan. For image-reference-only
// scan-tier reads with zero container_image_identity_current_supports rows, the
// package-keyed advisory arms also open on non-empty $14 so resolved OS packages
// count active advisories via partial indexes while empty target_advisory_packages
// executes zero fact_records scans (#13144). Pure image readiness queries
// (subject_digest or image_ref without cve_id, package_id, or repository_id)
// skip both the consumption-key readiness check and the target-key ownership
// check because they read neither package_manifest_consumption_keys nor
// package_registry_identity_keys (#13145). PostgresReadinessStore disables
// PostgreSQL JIT transaction-locally via set_config('jit', 'off', true) inside
// its REPEATABLE READ, READ ONLY snapshot on both guarded-reader and BeginTx
// paths (never on the no-transaction fallback), scopes transaction-local
// set_config('join_collapse_limit', '5', true) to protected scanner-bearing
// snapshots, executes decomposed per-group
// readiness statements compiled from the shared CTE constants with raw-anchor
// gating (source_health first for fail-closed malformed-before-overflow
// precedence, then advisory_exploitability, package_consumption_registry,
// image_scan_tier, unsupported_repo_package, unsupported_image, and
// govulncheck_source_state; non-transactional ReadinessQueryer doubles keep
// the monolithic fallback, #13165), and keeps combined image_ref +
// subject_digest readiness plans bounded under custom and generic plans (#13146).
// Enabled vulnerability_intelligence
// instances carrying schema_version eshu.component.instance.v1 unwrap
// component_config in readiness SQL (replacing, never merging, top-level keys;
// absent or null reads as empty, and non-object component_config fails closed
// as source_targets_malformed; legacy instances keep top-level reads). A caller reading a
// decoded row must treat a dropped contribution as a dead-lettered malformed
// fact (input_invalid), not as missing data: facts that fail typed-decode
// validation never contribute zero-valued rows; the raw-payload path stays
// only for reducer-derived kinds with no typed struct yet (see the #4784 ADR
// note in decode_helpers.go).
//
// Capability registration stays in root package query
// (contract_supply_chain.go), which owns the router and always links into
// the production binary. The handler, probe, and scope files stay in root
// until the hub PR3, so most impact tests stay there too and reach this
// package as impact.X; the pure read-model unit tests moved here (see
// README.md for which tests live where and why).
package impact
