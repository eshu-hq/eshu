// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package coreserve is the versioned shared auth serving library
// (eshu-hq/eshu#11618): the serving seam of package query
// (CoreServeDeps, CoreAuthWiring, NewCoreServeMux) re-exported under
// module github.com/eshu-hq/eshu/go/coreserve so exactly one binary
// computes a given auth family while eshu-api and core-api converge on
// the same pinned implementation during the transition.
//
// Every exported name is a type alias (identity-preserving, no conversion
// layer, no copied query tree), a constant re-declared from core, a
// one-line forwarder (except the thin delegation wrappers in ask.go,
// service_intelligence.go, report_bundle.go, and answer_quality.go), or, for
// ErrAdminMutationSchemaProbeInput, core's own
// sentinel error value re-declared by identity:
// fixture Store implementations written against this package satisfy the
// underlying query interfaces directly. NewCoreServeMux delegates to
// query.NewCoreServeMux; ask.go's BuildAsk is the only wrapper that builds
// a dedicated mux for core's ask.Handler and installs the posture; no other
// middleware, route, or runtime path is added. The thirteen admin mutation mounts
// (MountAdminWorkflowRetireUnclaimed, MountAdminCollectorFailuresAcknowledge,
// MountAdminReplay, MountAdminReopen, MountAdminRefinalize,
// MountAdminRecoverGenerations, MountAdminBackfill, MountAdminDeadLetter,
// MountAdminSkip, MountAdminReindex, MountAdminRepositoryRetirements,
// MountAdminScopeRetirements, and MountAdminNVDBaselineTripClose) register core's routes.
//
// Code-read surface (v0.8.0): the remaining merged mount
// seams over go/internal/query/codequery and go/internal/query/language,
// one route per mount, each a type alias plus an identity forwarder with
// no logic of its own. code_cypher.go carries CodeCypherDeps,
// MountCodeCypher, and MountCodeVisualize; code_dead_code.go carries
// CodeDeadCodeDeps, MountCodeDeadCode, MountCodeDeadCodeCrossRepo, and
// MountCodeDeadCodeInvestigate; code_divergence.go carries
// CodeDivergenceDeps, MountCodeDivergenceFindings,
// MountCodeDivergenceInvestigate, and MountCodeDivergenceReport;
// code_graph.go carries CodeGraphDeps, MountCodeCallChain,
// MountCodeCallChainCompare, MountCodeCallGraphMetrics, and
// MountCodeRouteCallers; code_graph.go also carries the lazy shared graph
// handle (CodeGraph plus the OpenCodeGraph one-line forwarder) and the
// GraphBackendNeo4j/GraphBackendNornicDB backend constants; code_content.go
// carries CodeContentReadGrants, the content-reader role's eighteen-row manifest (schema USAGE, fifteen table SELECT rows, two function EXECUTE rows); security_findings_coverage.go carries SecurityFindingsCoverageReadGrants (#12851);
// code_graph_scan.go carries CodeGraphScanDeps, MountCodeBundles, MountCodeComplexity, MountCodeQualityInspect, and MountCodeImportsInvestigate; code_secrets.go carries
// CodeHardcodedSecretsDeps and MountCodeHardcodedSecrets;
// code_investigation.go carries CodeInvestigationDeps,
// MountCodeStructureInventory, and MountCodeTopicInvestigation;
// code_relationships.go carries CodeRelationshipsDeps,
// MountCodeRelationships, MountCodeRelationshipStory, and
// NewCodeContentRelationshipBuilder (core's fallback builder, always
// present); code_search.go carries CodeSearchDeps, MountCodeSearch, and
// MountCodeSymbolSearch; code_language.go carries LanguageQueryDeps and
// MountLanguageQuery (hosted in the language package upstream because
// that package already imports codequery); code_content.go carries
// NewCodeContentReader (core's content store over a guarded read-only
// port; a nil pool gives a literal nil); and code_rank.go carries
// NewCodeHybridRankerFromEnv (nil when the embedder config is disabled or
// invalid, core's shipped local ranker when enabled). v0.8.0 adds 44 names
// (133 in the v0.7.0 tag, 177 here) and changes no earlier name or
// signature: 37 in part 1 plus CodeGraph, OpenCodeGraph,
// GraphBackendNeo4j, GraphBackendNornicDB, CodeContentReadGrants,
// AdminMutationPrivilegeExecute, and AdminMutationObjectFunction in part 2.
//
// The surface splits across twenty-nine source files: coreserve.go carries the serving
// seam (CoreServeDeps, CoreAuthWiring, NewCoreServeMux), ask.go (v0.9.0)
// carries the Ask serving seam (AskDeps, AskResult, BuildAsk), cli_support.go
// (v0.9.0) carries MountServiceReportCompose over go/internal/cli/support,
// report_bundle.go (v0.9.2) carries MountReportBundleCapture and
// MountReportBundleValidate over go/internal/cli/support,
// answer_quality.go (v0.9.4) carries MountAnswerQualityScore over
// go/internal/cli/support,
// service_intelligence.go (v0.9.2) carries ServiceIntelligenceReportDeps and
// MountServiceIntelligenceReport over go/internal/serviceintelhttp,
// packet_render.go (v0.9.0) carries MountInvestigationPacketRender over
// go/internal/cli/support/packet/render, metrics.go (v0.9.0) carries
// MetricPoint, MetricsRangeQuery, PrometheusMetricsTimeSeriesConfig,
// NewPrometheusMetricsTimeSeriesSource,
// ResolvePrometheusMetricsTimeSeriesConfigFromEnv,
// NewPrometheusMetricsTimeSeriesSourceFromEnv, and
// NewPrometheusMetricsTimeSeriesSourceFromEnvWithClient over
// go/internal/query/metrics and go/internal/metrics/env,
// code.go (v0.6.0;
// trio mounts v0.7.0) carries the code-flow read surface over
// codequery (CodeFlowCfgSummaryDeps, CodeFlowDeps, MountCodeFlowCfgSummary,
// MountCodeFlowPdgSummary, MountCodeFlowReachingDef, MountCodeFlowTaintPath,
// NewCodeFlowReader, CodeFlowReadGrants),
// types.go carries
// the provider, field, and value-type aliases an external binary needs to
// populate the seam without importing package query (v0.2.0 adds AuthMode
// and its constants for AuthContext.Mode), handlers.go carries
// the auth-family handler aliases naming every CoreAuthWiring field,
// cookie.go (v0.2.0) carries the cookie-secure constants and
// ValidateCookieSecureMode, and auth.go (v0.2.0) carries the builders that let an external binary mount
// the authed routes without forking handlers: BuildAuthWiring,
// BuildScopedTokenAuth, NewBrowserSessionResolver, NewOIDCRateLimiter,
// LoadAuthBootstrapMode, NewGovernanceAuditStore,
// NewGovernanceAuditAppender, NewInstruments, and GovernanceStatusConfigFromEnv. The builders forward to
// go/internal/core/auth, the one implementation core-api also runs.
// postgres.go (v0.3.0) carries NewBoundedConnector, a one-line forwarder
// over core's bounded Postgres connector (internal/storage/postgres/boundederr),
// the same wrapper core's writer pool uses: inner must yield pgx stdlib
// connections, a nil logger uses slog.Default, and the driver error stays
// behind Unwrap while the caller sees one fixed text per failure class.
// The caller owns DSN parsing and pool sizing.
//
// Admin mutation surface (v0.3.0, tagged go/coreserve/v0.3.0): mutation.go carries the
// per-operation mount inputs and manifests over
// go/internal/core/admin/mutation (AdminMutationDeps, AdminMutationGrant,
// AdminMutationPrivilege, AdminMutationObjectKind, AdminMutationOperation,
// AdminMutationOperationID and their constants, AdminMutationOperations,
// GovernanceAuditAppendGrants) and the four operations in registry order:
// AdminMutationWorkflowRetireUnclaimed with
// MountAdminWorkflowRetireUnclaimed (eshu-hq/eshu-api#336),
// AdminMutationCollectorFailuresAcknowledge with
// MountAdminCollectorFailuresAcknowledge (#320), AdminMutationReplay with
// MountAdminReplay (#331), and AdminMutationReopen with MountAdminReopen
// (#330). reader.go carries NewCollectorFailureReader, the read-only store
// behind the two collector-failure reads (#321, #322), and
// CollectorFailureReadGrants, its role's manifest; the store carries core's
// bounded failure-class vocabulary, so a host keeps no copy of it. probe.go
// carries the read-only schema probe (ProbeAdminMutationSchema,
// AdminMutationSchemaProbeGrants, AdminMutationSchemaReport,
// AdminMutationSchemaFinding, AdminMutationSchemaVerdict,
// AdminMutationSchemaFindingKind and their constants, and
// ErrAdminMutationSchemaProbeInput). auth.go adds
// ContextWithSharedAuthContext and AuthContextFromContext. A host builds
// AdminMutationDeps from this package alone: DB through NewBoundedConnector,
// Audit through NewGovernanceAuditAppender over NewGovernanceAuditStore,
// and Instruments through NewInstruments.
//
// Admin mutation widening (v0.4.0, tagged go/coreserve/v0.4.0): mutation.go adds six more
// operations in registry order, each an ID constant with its mount:
// AdminMutationRefinalize with MountAdminRefinalize (#328),
// AdminMutationRecoverGenerations with MountAdminRecoverGenerations (#327),
// AdminMutationBackfill with MountAdminBackfill (#318),
// AdminMutationDeadLetter with MountAdminDeadLetter (#323),
// AdminMutationSkip with MountAdminSkip (#334), and AdminMutationReindex with
// MountAdminReindex (#329), plus AdminMutationPrivilegeDelete, the one
// table-level privilege: a DELETE row names no columns and Statement renders
// it as GRANT DELETE ON TABLE. Only the refinalize and recover_generations
// manifests carry DELETE rows. AdminMutationOperations lists ten rows, and
// every row but refinalize audits. A host renders every manifest row through
// Statement and does not assume a table row has columns. The naming rule is
// one rule: core X is AdminMutation<X>, and core Mount<X> is MountAdmin<X>.
// The same pin carries AuthWiringDeps.ProbeHTTPClient through the auth.go
// alias: the host client is used only for provider connection-test probes
// (OIDC discovery/JWKS document fetch, SAML metadata_url fetch, and the
// GitHub API-root GET), never by login connectors, and the host owns its
// timeout, redirect policy, TLS (TLS >= 1.2), and dial/SSRF policy. A nil
// client disables test-connection/enable with the existing audited 503; core
// never falls back to http.DefaultClient. It is a struct field, not a new
// top-level name, so the pinned surface stays 122.
//
// Admin mutation widening (v0.5.0, tagged go/coreserve/v0.5.0):
// mutation.go adds the
// operator repository retirement purge (eshu-hq/eshu-api#333), one operation
// in registry order, an ID constant with its mount:
// AdminMutationRepositoryRetirements with MountAdminRepositoryRetirements,
// plus AdminMutationObjectSequence, the one sequence object kind: a sequence
// row carries the sequence name in the grant table field, grants only USAGE,
// and names no columns. AdminMutationOperations lists eleven rows, and every
// row but refinalize audits. The retirement manifest holds no
// admin_replay_requests row: the tombstone is its own idempotency record,
// and a re-POST with the same idempotency_key resumes the open tombstone.
// Only the retirement manifest carries a sequence row, the fence trigger's
// reset row, and Statement renders it as a GRANT USAGE ON SEQUENCE. Only the
// refinalize, recover_generations and repository_retirements manifests carry
// DELETE rows. The naming rule is one rule: core X is AdminMutation<X>, and
// core Mount<X> is MountAdmin<X>.
//
// Code-flow read surface (v0.6.0; trio mounts v0.7.0): code.go
// carries the cfg-summary read over go/internal/query/codequery
// (eshu-hq/eshu-api#383): CodeFlowCfgSummaryDeps, MountCodeFlowCfgSummary
// (the POST /api/v0/code/flow/cfg-summary route only), NewCodeFlowReader
// (core's admission over a guarded read-only port; a nil pool gives a
// literal nil), and CodeFlowReadGrants, the reader role's four-row
// SELECT-only manifest over ingestion_scopes, scope_generations, and
// fact_records. v0.7.0 adds the three remaining code-flow mounts
// over the same admission (eshu-hq/eshu-api#384, #385, #386; core seams
// in #11972): CodeFlowDeps plus MountCodeFlowPdgSummary,
// MountCodeFlowReachingDef, and MountCodeFlowTaintPath, each registering
// only its own POST /api/v0/code/flow/* route. Tagged
// v0.5.0 adds three names (122 in the v0.4.x tags, 125 there); v0.6.0 adds
// the cfg-summary four names (129 there); v0.7.0 adds these four
// names (133 here) and changes no earlier name or signature.
// v0.6.0 is the first tagged release carrying the code-flow surface, which
// landed on main after v0.5.0 was tagged. The manifest literal lives in
// code.go, not in codequery or codemodel: both sit under the query root
// the admin mutation package imports, so a grant-typed manifest there
// would import-cycle, and this module compiles only against its pinned
// parent.
//
// Login seam (v0.6.0): the same pin carries
// AuthWiringDeps.LoginHTTPClient through the auth.go alias. The host client
// is used only for OIDC and GitHub login egress (OIDC discovery, JWKS
// fetches during ID-token verification, and the token exchange, plus the
// GitHub token exchange and its user, emails, org-membership, and teams
// calls), never by connection-test probes, and the host owns its timeout,
// redirect policy, TLS (TLS >= 1.2), and dial/SSRF policy. A nil client
// disables OIDC and GitHub login, which then fail closed (503) while every
// other route keeps working, with one Warn per enabled family
// (auth.oidc.login_client_missing and auth.github.login_client_missing);
// core never falls back to http.DefaultClient. It is a struct field, not a
// new top-level name, and it changes no v0.5.0 name or signature.
//
// Parent re-pin (v0.6.1): adds no names (129, same as v0.6.0) and changes no v0.5.0
// name or signature. Moves parent pin to daa8cadef078 (migrations 382-390, 415 ledger
// rows vs 406 at v0.6.0, adds-only); DBs behind daa8cadef078 probe incompatible.
//
// Parent re-pin (v0.6.2): adds no names (129) and changes no v0.5.0 name or signature.
// Moves parent pin to 8b87ff529ab3, carrying the GitHub login state adapter fix for
// eshu#11968 (CreateState maps provider-key, issuer, and client-id hashes so DB-backed
// GitHub login start succeeds instead of 503) plus adds-only migration 404 (416 ledger
// rows vs 415 at v0.6.1); DBs behind 8b87ff529ab3 probe incompatible.
//
// Parent re-pin (v0.8.1, tagged go/coreserve/v0.8.1): v0.8.1 adds no names
// (177 here, same as v0.8.0) and changes no v0.8.0 name or signature: parent
// re-pin only, but the new pin changes behavior. The parent pin moves to
// 6c4ebd579a0a, which adds migrations 405 through 416 and embeds 439
// migration ledger rows (427 at the v0.8.0 pin). The
// repository-retirements manifest grows from 104 to 106 rows:
// column SELECT on asset_scope_id and table-level DELETE on
// supply_chain_impact_asset_dirty_triggers. The pin deliberately lags
// main and follows the migration ledger of the database the consumer boots
// against: a database behind the pin probes incompatible and one with a
// newer migration probes unknown. Reader on a zero CodeGraph{} panics at
// this pin (at v0.8.0 it did not); an unconfigured host passes a nil
// *CodeGraph, whose methods stay safe, although POST /api/v0/code/cypher
// panics on a valid request with a nil reader at both versions. Code search
// ranking changes: CodeRankerIdentity moves from v1 to v2, BM25 drops
// stopwords from documents and queries and keeps at most MaxBodyTerms (128)
// distinct body-only terms per document, so result order can differ and a
// hybrid-order rank walk that crosses the two versions answers 409. Scoped
// supply-chain impact reads match owner_scope_id; only where the owner is
// empty do they fall back to the earlier scope column (winner_scope_id on
// the winners table, scope_id on the supports table), so a scoped host's
// results can change in either direction.
// Refinalize and recover-generations now send pg_notify through
// internal/storage/postgres/wake inside their transaction, fail if it
// fails, and need PostgreSQL's default PUBLIC EXECUTE on it.
//
// Parent re-pin (v0.8.2, tagged go/coreserve/v0.8.2): v0.8.2 adds no names
// (177 here, same as v0.8.1) and changes no v0.8.1 name or signature: parent
// re-pin only, but the new pin changes grants and behavior. The parent pin
// moves to 96d23482bb2d; the move adds migrations 417 through 423, for 446
// migration ledger rows (439 at the v0.8.1 pin). Refinalize and
// recover-generations keep attempt_count, the projector claim fence, and
// set replay_attempt_baseline to the kept count, so their manifests keep 18
// and 21 rows but move attempt_count on fact_work_items from the UPDATE row
// to the SELECT row; a role provisioned for v0.8.1 probes incompatible with
// privilege_missing until it holds SELECT on that column. The
// postgres.store.error record from NewBoundedConnector withholds driver
// text that can echo a bound value. Instruments gains 11 exported fields
// and 6 methods, and NewInstruments registers 11 more instruments that no
// coreserve mount records. NewCoreServeMux serves core's bounded POST
// /api/v0/iac/dead (400 over 1 MiB or past 10 repository selectors, 422 past
// a 128 MiB content fallback) and its stricter terraform-import-plan scope
// parsing.
//
// CLI-support, Ask, and metrics surfaces (v0.9.0, tagged go/coreserve/v0.9.0): cli_support.go
// adds MountServiceReportCompose (+1 name), a one-line identity forwarder over
// go/internal/cli/support.MountServiceReportCompose that registers ONLY POST
// /api/v0/service/report/compose on mux and leaves the other CLI-support
// endpoints and core's query routes unmounted. ask.go adds AskDeps, AskResult,
// and BuildAsk (+3 names; eshu-hq/eshu-api#338), delegating to
// go/internal/askwiring, installing the derived narration posture via
// SetPosture internally, and mounting core's ask.Handler on a dedicated
// http.ServeMux (POST /api/v0/ask exact-path; AskResult.NarrationPosture()
// assigns directly to CoreServeDeps.NarrationPosture). packet_render.go adds
// MountInvestigationPacketRender (+1 name), a one-line identity forwarder over
// go/internal/cli/support/packet/render.Mount that registers ONLY POST
// /api/v0/investigation/packet/render on mux as a pure function of the request
// body (strict single-object JSON decode requiring packet.packet_id, >1 MiB ->
// 413, raw JSON/Markdown/HTML output, nil mux error, duplicate mount panic).
// metrics.go adds MetricPoint, MetricsRangeQuery,
// PrometheusMetricsTimeSeriesConfig, NewPrometheusMetricsTimeSeriesSource,
// ResolvePrometheusMetricsTimeSeriesConfigFromEnv,
// NewPrometheusMetricsTimeSeriesSourceFromEnv, and
// NewPrometheusMetricsTimeSeriesSourceFromEnvWithClient (+7 names) over
// go/internal/query/metrics and go/internal/metrics/env so a host can build
// CoreServeDeps.Metrics with its own HTTP client/TLS/SSRF policy without
// duplicating collector-inventory selection. v0.9.0 adds 12 names (177 in the
// v0.8.2 tag, 189 here) and changes no earlier name or signature. The parent
// pin moves from 96d23482bb2d to main commit 2a7f38a1b7d7
// (v0.0.0-20261205165236-2a7f38a1b7d7), which adds migration 424 for 447
// migration ledger rows (446 at v0.8.2), adding zero third-party modules and
// excluding go/internal/ask/sandbox.
//
// Parent re-pin (v0.9.1, tagged go/coreserve/v0.9.1 on acee2affaf, #12191):
// adds no names (189 unchanged from v0.9.0) and changes no earlier signature;
// module closure holds at 1145/1147 packages. The parent pin moves from
// 2a7f38a1b7d7 to main commit 4670f146b535
// (v0.0.0-20261205232949-4670f146b535), adding migrations 425 and 426 for 449
// migration ledger rows (admin mutation and reader grant manifests unchanged)
// and carrying the content search budget/logger wiring (#12171: NewCoreServeMux
// parses ESHU_CONTENT_SEARCH_BUDGET_MS from CoreServeDeps.Getenv, failing
// closed on invalid values, threads CoreServeDeps.Logger into unscoped and
// scoped-deadline warnings, and redacts snippet span errors), dead-IaC batched
// reads, cancellation, and fail-closed HTTP 422 past 10,000 files per
// repository (#12175, #12182), 3-part regional AWS scope support (#12180), and
// cmd/core-api primary pool bounding plus Postgres background fixes (#12169,
// #12172, #12183, #12186, #12189).
//
// Service intelligence and report bundle seams (v0.9.2, tagged
// go/coreserve/v0.9.2 on 8be9c8f69c, #12193): adds 4
// names over v0.9.1 (189 in v0.9.1, 193 here) against the existing
// 4670f146b535 parent pin without re-pinning core and changes no earlier
// signature; module closure grows from 1145/1147 to 1146/1148 packages
// (adding go/internal/serviceintelhttp, 0 new third-party modules).
// service_intelligence.go exports ServiceIntelligenceReportDeps and
// MountServiceIntelligenceReport (+2 names; eshu-hq/eshu-api#280), registering
// ONLY GET /api/v0/services/{service_name}/intelligence-report over
// serviceintelhttp.ReportHandler and entity.Handler 1:1 with core-api. Nil
// mux, nil deps.Graph, or invalid ESHU_CONTENT_SEARCH_BUDGET_MS returns an
// error and registers nothing; duplicate mount panics. It adds no auth
// middleware: callers MUST authenticate first and attach an AuthContext
// (ContextWithSharedAuthContext or a resolved principal), because entity.Handler
// treats an absent AuthContext as unscoped (AllScopes). report_bundle.go adds
// MountReportBundleCapture and MountReportBundleValidate (+2 names;
// eshu-hq/eshu-api#438, #439; 0 packages added to the module closure). Each
// mount delegates to core's (&support.Handlers{}).Mount on a private inner
// http.ServeMux and registers ONLY its own exact POST route on mux (POST
// /api/v0/report/bundle/capture with an 8 MiB body cap and 422
// credential/gate refusal; POST /api/v0/report/bundle/validate with a 1 MiB
// body cap and 200 {valid, message} verdict), leaving sibling CLI-support and
// query routes 404 and non-POST methods 405. Both are pure functions of the
// request body (zero SQL, graph, auth, or telemetry additions); a nil mux
// returns a non-nil error and registers nothing, and duplicate mount panics in
// http.ServeMux.
//
// Parent re-pin (v0.9.3, tagged go/coreserve/v0.9.3 on 24e44226c9, #12200):
// adds no names (193 unchanged from
// v0.9.2) and changes no earlier signature; module closure holds at 1146/1148
// packages with 0 new third-party modules. The parent pin moves from
// 4670f146b535 to main commit 17d640193f8d
// (v0.0.0-20261206054943-17d640193f8d), keeping 449 migration ledger rows
// (zero migrations added or modified; admin mutation and reader grant
// manifests unchanged) and carrying streaming dead-IaC reachability
// (iacreachability.StreamAnalyzer) plus index-only ListPathsStatement and
// 2-column GetFileBodiesStatement (#12198), index-anchored UNION ALL arms for
// readiness vulnerability_advisory (#12196, #12192), and L1/L2 producer
// activation lock ordering in SettleClaimedProducerActivation (#12195,
// #11923).
//
// Answer-quality score, core auth middleware seams, and parent re-pin
// (v0.9.4, tagged): adds 2 names over v0.9.3 (193 in v0.9.3, 195 here;
// #12215) and changes no earlier signature; module closure holds at
// 1146/1148 packages (0 new packages, 0 new third-party modules).
// answer_quality.go exports MountAnswerQualityScore (+1 name), delegating to
// (&support.Handlers{}).Mount on a private inner http.ServeMux and
// registering ONLY POST /api/v0/answer-quality/score (1 MiB body cap -> 413,
// strict single-object JSON decode -> 400 on empty/malformed/invalid/unknown
// fields/trailing values, 200 scored verdict with plain JSON and
// application/eshu.envelope+json Accept negotiation, 405 on non-POST, 404 on
// sibling CLI-support and query routes; pure function of the request body
// with zero SQL, graph, auth, or telemetry additions; nil mux error,
// duplicate mount panic). auth.go exports WrapCoreAuth (+1 name), a one-line
// identity forwarder to query.WrapCoreAuth wrapping standalone handlers in
// core's production auth chain (shared key, scoped token, browser session,
// AuthEnforcementConfigured, GovernanceAudit, Governance route policy, and
// public path bypass such as /health and /readyz). The parent pin moves from
// 17d640193f8d to main commit 31b6dc7a9fb7
// (v0.0.0-20261206140145-31b6dc7a9fb7), adding migrations 427-433 for 456
// migration ledger rows (449 at v0.9.3; zero modifications; admin mutation
// and reader grant manifests unchanged) and carrying live
// KubernetesNamespace environment attribution for supply-chain impact
// queries (#12203, #12160; migrations 427-428), default-on
// ESHU_SUPPLY_CHAIN_IMPACT_WINNERS_READ=true with AdvisoryEvidence read-model
// wiring (#12199, #12095), and Stage 2B-1 catalog/asset indexes, asset-owned
// evaluation, winners contract v11, and default-false fail-closed cutover
// flags (#12213, #11943; migrations 429-433).
//
// Roles and pools: each mount takes that operation's own pool, connected as
// a role holding that operation's manifest; each reader (collector-failure
// and code-flow) and the audit appender each take their own role's pool too.
// Every pool keeps
// search_path at public. Run ProbeAdminMutationSchema at boot for each role
// with its manifest: a misprovisioned role can fail after a durable write
// and leave its idempotency key in progress, so a retry answers 409. Replay,
// reopen and recover-generations always, and backfill, dead-letter, skip and
// reindex when the optional Idempotency-Key header is sent, share the
// admin_replay_requests idempotency ledger, so a key one of them used
// answers 409 on another. The host owns any standby check for the reader.
//
// Shared principal: ContextWithSharedAuthContext grants the all-scope
// shared admin principal and checks nothing itself. The host must
// authenticate the shared token before it calls it, or the admin routes
// the guard protects are open. ContextWithAuthContext stays unexported, so
// a host cannot inject an arbitrary principal.
//
// Probe and pin: ProbeAdminMutationSchema enforces minimum-version
// compatibility against the migrations embedded at the pinned parent commit:
// a database behind the pin probes incompatible, a database with newer
// additive migrations stays compatible (counted in MigrationsUnrecognized),
// and an explicit incompatible_floor marker row in eshu_schema_migrations
// naming an unembedded path fails closed with
// AdminMutationFindingIncompatibleFloor. The probe checks a DELETE row as a
// table privilege. A host moving to a newer tag still needs the database at
// or past that tag's pin first.
//
// Governance posture: consumers must derive CoreServeDeps.Governance from
// GovernanceStatusConfigFromEnv, as core-api does, and not leave it zero. The
// zero value selects the permissive all-scope admission policy, so a binary
// that omits it admits tenant-bound all-scope bearers in a multi-tenant mode
// where core-api refuses them.
//
// Secret boundary: no secretcrypto type appears in the exported surface.
// The provider-config keyring is resolved inside go/internal/core/auth
// from AuthWiringDeps.Getenv (the module links secretcrypto
// transitively). An unset DEK builds nil-keyring wiring with no error:
// every mode starts degraded, provider-config secret writes, TOTP handling,
// and DB-backed OIDC/GitHub/SAML provider login fail closed until a DEK is
// configured, while env-file providers keep working. A malformed DEK fails
// BuildAuthWiring with "configure provider secret keyring" in every mode,
// the same degraded startup core-api has. Only core-api's generated-mode
// seed (no existing identity, no ESHU_ADMIN_USERNAME/PASSWORD) still needs
// a DEK at seed time, and that seed is not exported here.
//
// Surface limits: component.Policy, status.AnswerNarrationStatus,
// APIRouter, and the ExtraMounts hook are deliberately NOT re-exported.
// External callers leave ComponentPolicy and ExtraMounts zero (nil/empty),
// and either pass BuildAsk(...).NarrationPosture() directly into
// CoreServeDeps.NarrationPosture (without naming the internal status type)
// or leave NarrationPosture nil; the underlying mux treats nil/empty as
// safe no-op defaults. The first-admin seed, the OIDC session refresh
// worker, and every bootstrap or migration function are not exported
// either: exactly one binary, core-api, runs startup writes and the
// background refresh. Widening the surface needs a follow-up version, not
// a local fork. The exported name list is pinned by a test, so a tag
// changes it on purpose.
//
// Per-process behavior: the OIDC rate limiter keeps one budget per
// binary, and traces use the otel global tracer, so the caller's global
// TracerProvider applies. NewInstruments registers under the same meter
// scope core uses, so both binaries produce identical eshu_dp_* series.
//
// Module discipline: this directory is its own module (github.com/eshu-hq/eshu/go/coreserve)
// with no replace directives; the parent require pins the pseudo-version
// v0.0.0-20261222160311-569125d3186e (main commit 569125d3186e, v0.9.28),
// supplying all exported mounts, builders, readers, Ask/CLI-support/service-intel
// seams, ScopedTokenDeps.HTTPClient (DB and HTTPClient required when
// ESHU_AUTH_RESOURCE_URI is set; nil fails closed without http.DefaultClient),
// nil-keyring startup (#12273), strict JSON (#12278), DNS/cloud/IaC (#12224-#12363),
// Phase 2 (#12354-#12377), deployed infra (#12222), Cloudflare (#12303),
// toxic-combo/blast-radius (#12306), security findings (#12405), live k8s (#12232),
// DevSecOps (#12415-#12449), observability/PagerDuty (#12235-#12466), cloud
// posture/vuln diff/ownership/origin/freshness (#12444, #12454-#12519),
// auth/setup SSO/seal (#12774-#12783), fact_records domain_family LIST
// partitioning and pruned readers (#11944, #12920, #12927; domain_family on
// CodeFlowReadGrants and CodeContentReadGrants), narrowed repository_retirements
// (108->105 rows, #12937, #12944), standalone scope retirements (#13057, #13073),
// cloud/SG/KEV (#13059/#13061-#13063), image-anchored OS package readiness (#13075),
// tfstate/fact_records domain_family pruning (#13119-#13133, #13152/#13154,
// #13160/#13161), advisory_group_members (#13092), ClaimBatch single-detoast and
// deferred stale probes (#13099, #11941/#13171), runtime-admin OpenAPI Slice 3
// (#13083), Gen-1 backfill/readiness retirement (#13107/#13116, migration 545),
// NVD baseline trip close (#11135, #13131; thirteenth admin mutation), image-ref
// $14 advisory gate and v1 component_config unwrap (#13150, #13144), wait-free
// search-index retention (#13151), postgres/coordinator fixes (#13140-#13141,
// #13153/#13156, #13168), pure image consumption-key fence gating (#13145/#13167),
// readiness transaction-local setJITOff, both-anchor plan fixes, and
// release-verified OS/Go semver precise classification (#13146, #13170, #13172),
// Stage 2B-1 default-on promotion (#12921/#13164), resolved_relationships Rule A
// retention (#13162), delta-active tfstate discovery overlay (#13173), 202 exported
// names (+2 in #13259: AdminMutationFindingIncompatibleFloor and
// AdminMutationIncompatibleFloorVariant), and minimum-version schema compatibility
// over the pinned 587 migrations (DBs behind 569125d3186e or past an unembedded
// incompatible_floor marker probe AdminMutationSchemaIncompatible; newer additive
// migrations stay compatible). No parent go/v* tag is cut; consumers pin
// go/coreserve/vX.Y.Z, not a fork; go/apilib stays v0.5.2 (clean tag #13051).
//
// Observability: pure delegation. This package defines no new metric,
// span, log, status field, env var, queue, worker, lease, batch, runtime
// knob, or graph query. Operators keep diagnosing the auth family through
// the existing core-api query handler spans and /readyz probe. A pool
// opened over NewBoundedConnector emits core's existing
// postgres.store.error record, once per bounded failure, on the logger
// the caller passes, except a caller-canceled request, which logs
// nothing. The record's level and detail are those of
// go/internal/storage/postgres/boundederr at the pinned parent commit (see
// its README.md there). Core's existing admin mutation counters reach the host's meter
// provider through AdminMutationDeps.Instruments:
// eshu_dp_workflow_unclaimed_retired_total (retire), eshu_dp_reducer_requeue_total
// (replay/reopen), eshu_dp_collector_terminal_failure_acknowledgements_total (acknowledge),
// eshu_dp_superseded_generation_fence_total (replay), eshu_dp_recovery_scopes_skipped_total
// (refinalize/recover-generations), eshu_dp_recovery_delta_active_scopes_total (delta rebuilds),
// eshu_dp_repository_retirements_total (repository-retirements trigger outcomes),
// eshu_dp_nvd_baseline_trip_transitions_total (nvd-baseline-trip-close transitions),
// and eshu_dp_admin_replay_ledger_outcomes_total (admin replay-ledger outcomes across
// all eight ledger-backed routes). Core's retire, acknowledgement, replay, reopen, refinalize and
// recover-generations log lines go to slog.Default; refinalize and
// recover-generations log each completed run at INFO, or at WARN when a
// scope was skipped or re-enqueued through a delta generation. Core's
// retirement trigger logs mark failures and fence refusals at WARN. Core's
// admin_retirement_action audit events reach the host audit store through
// AdminMutationDeps.Audit. The code-flow mount defines no new signal: its
// reads serve through core's existing handler path. The host owns the
// process default logger.
package coreserve
