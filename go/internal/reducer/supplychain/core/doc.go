// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package core orchestrates the supply-chain impact reducer handler
// (SupplyChainImpactHandler), bounded active-evidence loading, sibling
// attachment readiness waits, fact-kind registry bindings, SQL proof seams,
// and the compatibility facade over the acyclic supplychain sibling
// subpackages (winners, finding, suppress, version, advisory, reach, evaluate,
// writer, evidence, and fanout). The facade lives in facade_consts.go,
// facade_types.go, and facade_funcs.go; forwards with no caller anywhere in
// the tree are deleted rather than kept as dead shims (#13610).
//
// All non-handler sibling-scoped test suites now live with their owning
// siblings (advisory, evaluate, evidence, fanout, finding, reach, suppress,
// version, winners, and writer) as black-box (<sibling>_test) suites. Their
// shared, non-core-dependent fixture builders live in supplychain/testutil
// (which must never import this package or any sibling) and their shared
// finding-typed assertions in supplychain/findingtest. The tests remaining in
// this package are strictly core-owned: SupplyChainImpactHandler integration
// tests (multi-round evidence loading, attachment/readiness waits, scoped and
// authorized passes, handler-level fan-out/writer/signal wiring), core-only
// unexported unit tests and compile-time port bindings, facade parity tests
// (facade_forwarding_parity_test.go, facade_test.go), proof-seam census tests,
// and core-coupled test doubles rooted in impact_test.go and export_test.go.
// Remaining tests use testutil and findingtest directly like the relocated
// suites do.
//
// The family reads vulnerability-intelligence facts (CVE, affected package /
// product, OS package, EPSS, KEV, suppression), package-registry and
// manifest/lockfile dependency evidence, SBOM, container-image identity,
// and SSM host platform evidence, repository facts, CI run correlation
// output, and provider security alerts, and writes reducer-derived
// supply-chain impact findings plus suppression decisions. Its handler is
// driven by the reducer runtime
// through the default domain catalog like every other family; see the parent
// package's registry for construction.
//
// Dependency rule: this package imports the shared tier (contract, factload,
// factdecode, factwrite, schemadecode, crossscope, payloadcore,
// supplychainmodel) and the already-extracted cicdrun, containerimage,
// servicecatalog, correlation, source, and securityalert subpackages one-way
// (only their exported consts, fact kinds, and alert/consumption types), plus
// facts, packageidentity, telemetry, truth, environment, and the SDK
// factschema. It never imports the parent reducer package, and the parent
// references it only through supplychaincore-qualified names — external
// callers keep their reducer.X spelling through the supply_chain_impact
// stanza in the parent's compat_correlation.go. File names in this package
// carry no family prefix (rule: never repeat the directory in the file
// name); the impact builders live in short plain-English files
// (finding.go, writer.go, index_build.go); the suppression story lives in
// evaluation.go (Decision + Evaluate), decode.go, reasons.go, and scope.go,
// with the suppression-only holder fan-out decided in suppression_diff.go
// and suppression_walk.go and wired in suppression_fanout_wire.go (#10019);
// the holder fan-out drops holders whose queued pass already covers the
// change with one set read before its 256 cap, and the reopen widens the stamp
// of an uncovered one (fanout_prefilter.go, #10972); a pass whose own
// generation holds no EPSS or KEV fact originates its fan-out only for rows
// whose identity digest changed, the full digest minus the EPSS and KEV
// fields (fanout_identity_gate.go, #10972 D7);
// and the Go reachability classifier in go_reachability*.go.
//
// The exported surface is the join contract other families program against:
// the impact builders and finding type (BuildSupplyChainImpactFindings,
// BuildAuthorizedScanImpactFindings, SupplyChainImpactFinding). The authorized
// builder accepts already-classified legacy findings and complete server-authorized
// target snapshots, returning one union for a complete writer pass. It rejects
// incomplete or mismatched target authority and any derived finding passed as
// legacy input. The handler uses it only after a trusted loader proves the
// static source split and protected prewrite authorization and association
// ports are wired. Incomplete authorized coverage stops publication; the
// writer commits a complete union and protected associations in one
// transaction. The other
// exported surface includes the suppression evaluation
// (BuildVulnerabilitySuppressions, EvaluateSupplyChainSuppression,
// SupplyChainSuppressionDecision), the handler and writers
// (SupplyChainImpactHandler, PostgresSupplyChainImpactWriter,
// SupplyChainImpactWinnersMaintainer, whose resweep writes only the winner rows
// that changed, skips when another resweep is in flight, and reports inserted,
// updated, deleted and unchanged counts (#9774); the writer replaces a (scope,
// generation)'s finding set in one locked transaction and tombstones the
// findings a pass no longer derives, #6831; on an advisory group merge or
// split the writer also reports the touched group set — every changed or
// retracted row's coalesced group id, plus the old and new member ids of
// rows that replaced a stored row under a different group id or member
// set (candidate prior groups, D2); member ids for holder lookup ride the
// changed and recovery CVE unions. A pass that rewrote nothing reports
// none — and the pass dispatcher counts one
// eshu_dp_supply_chain_impact_rekey_total point with the closed outcome:
// merge (old keys retired while new keys committed), split (the pass
// dropped suppression coverage), member_only (keys rewritten in place), or
// retire_only (rows retired, nothing derived), staying silent when the
// pass changed no group identity (however many rows it wrote or retracted)
// — unless it dropped suppression coverage, which reports split —
// #10408. Suppression identity matching consults the finding's whole
// matchable set (group members plus its own cve/advisory ids) per scope
// field, and decisions record which id and field matched (#10409).
// Suppression carry and orphan magnitudes
// ride eshu_dp_supply_chain_impact_suppression_carried_via_member_total
// and eshu_dp_supply_chain_impact_suppression_orphaned_by_split_total
// under the same outcome label, and per-pass magnitudes ride the
// rekey_groups_touched, rekey_findings_rekeyed, and rekey_rows_tombstoned
// result sub-signals. Group projection stays out of scope: findings stay
// in Postgres either way; the wave mechanics and freshness bound live in
// HOLDER_FANOUT.md. With a keyed rebuilder the
// maintainer decides every tick from the persisted winners contract (#11117):
// a missing, NULL or lower stored version runs one full across all instances,
// an equal version runs keyed ticks that recompute only the keys the writer,
// activation and scanner captures logged (#9805), and a higher version stands
// the binary down), and the
// Go reachability classifier
// (ClassifyGoVulnerabilityReachability). A git manifest marker intent
// (payload PayloadKeyTrigger=TriggerManifestDependency, #9874) writes no
// findings: the handler gates it on generation activation, derives the
// changed packages from the generation's own dependency rows, and reopens the
// scopes holding advisory evidence for them (manifest_trigger.go). Before the
// fencing token and every evidence load, a findings pass reads its own scope
// generation's sbom_attestation_attachment work (SBOMAttachmentReadiness,
// #11105): while that work is pending, retrying, claimed, or running inside
// crossscope.ProducerReadinessMaxWait the pass defers with the non-counting
// SBOMAttachmentNotReadyFailureClass and writes nothing, and the attachment's
// terminal Ack reopens it; a dead-lettered or silent-past-the-bound attachment
// lets the pass run without it (attachment_wait.go). The index build files each OSV distro
// record (Debian, Ubuntu, Alpine and any record with an upstream list) under
// the CVE ids its typed upstream list names, so one installed package reads one
// finding per CVE (groupOSAdvisoriesByUpstream, #9914). The join is on the
// advisory id, and an OS finding is named by the record that decided it, so its
// identity does not depend on what the pass loaded. The load filter asks for the
// KEV, EPSS and suppression facts of the CVEs an upstream list names on its own
// field, UpstreamCVEIDs, and never for their NVD record or product rows. Test seams for the reducer root's
// own wiring test live in the parent's compat stanza, following the
// containerimage precedent; family-local test doubles live in
// cross_scope_test_doubles_test.go.
//
// Every pass that commits its write also reports why it ran and whether it
// changed anything (repend_cause.go, #10972): the re-pend cause is read from
// the claim's attempt count, fanout_remaining list, fanout_origin stamp, owed
// marker and enqueue and cycle timestamps, with no new query, and the
// counter, the pass-complete log line and the span attributes carry the same
// closed label values.
//
// No-Regression Evidence: skipping the startup full resweep when a committed
// watermark exists (#10706, since decided every tick from the persisted winners
// contract by #11117) removes an hours-long one-shot pass, not per-tick
// work — the keyed tick path, claim shape, locks, and worker counts are
// unchanged. Baseline is the unconditional startup full (92M-row
// fact_records; observed stuck 87+ min on QA holding the single-flight
// advisory lock with zero commits). After-measurement is hermetic:
// TestWinnersMaintainerSkipsStartupFullWhenWatermarkExists plus the
// winners_maintainer_test.go positive/negative/error triple, full
// supplychain/core suite green (0.834s), no new hot path (seed runs once
// per restart, not per tick). Live QA proof (R advancing post-deploy) is
// owned by the post-merge rollout, not this change.
//
// Observability Evidence: the skip path emits an INFO log naming the
// committed watermark time; the existing path-dimensioned resweep metrics
// plus the watermark gauge already distinguish "straight to keyed" from
// "startup full" with no new counter needed.
//
// CPE-consumption bridge (#12310): an NVD CPE-only affected_product with no
// SBOM path joins Maven consumption (pom.xml GAV evidence) and SSM host
// application observations instead of dropping as an unanchored weak_product
// row, with explicit confidence tiers (cpe_exact, cpe_mapped); the pass
// result carries the cpe_consumption_matches sub-signal so operators see how
// many findings the bridge anchored (one per anchored repository/host, counted
// before coalesce).
//
// The winners maintainer's lease claims (tick and sharded tick)
// and releases each run on a context that survives shutdown
// cancellation, bounded at 10s, so a stalled database can delay shutdown by
// up to 20s (10s claim + 10s release; #12560). ReleasePartitionLease begins
// its transaction on the release context, so its COMMIT is bounded too.
// Every claim error is followed by an owner-scoped release, because a claim
// can commit before it errors.
//
// Scope-file delegation (#13009): when FactLoader implements all three
// dedicated reachability file loaders (activeSupplyChainImpactFactLoader for
// JS/TS file_repo_id + fold, pythonReachabilityFileFolder for Python paged
// fold, and activeJVMReachabilityFactLoader for JVM), load_scope_facts omits
// factload.FactKindFile and reports sub-signal scope_files_delegated=1 so
// large git-repository scopes avoid reading and cloning tens of thousands of
// unprojected parser file payloads before ecosystem applicability is known.
//
// The scanner-analysis scope stage (scanner_analysis_load.go, #13036) reads
// each os_package scan scope's sibling scanner_worker.analysis through
// factload.LoadFactsByKindForScopeGenerations in chunks of
// supplyChainImpactFilterChunkSize pairs, walking each chunk one pair group
// at a time so the per-pair evidence-budget charges — and therefore the
// loaded set, budget.used, and budget.exhausted() at any cutoff — stay
// byte-identical to the serial per-pair loop it replaced.
//
// Write-stage canonical advisory naming (#11103): non-OS findings keyed to a
// canonical CVE id name advisory_id after that CVE (while preserving native
// source advisory ids such as GHSA, GO, and PYSEC in
// provenance.advisory_group_members for widened query filters and suppressions),
// and truncated passes still re-key non-denied, non-withdrawn, within-cap
// single-CVE records onto their sole canonical CVE while leaving multi-CVE
// ambiguous records and zero-CVE advisories on their per-record keys. OS-class
// and OS-vendor findings keep their deciding record advisory id (#9914).
//
// Detection-profile classification (profile.go, #13146): findings with status
// affected_exact or not_affected_known_fixed, a non-empty ObservedVersion, and
// an allowlisted ecosystem-aware match reason classify as
// DetectionProfilePrecise, including release-line-verified apk_affected_range
// and dpkg_affected_range as well as go_semver_affected_range and
// go_semver_known_fixed. Non-exact OS known-fixed reasons (apk_known_fixed and
// dpkg_known_fixed) remain DetectionProfileComprehensive because their emitters
// are reachable without release evidence.
package core
