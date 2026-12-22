// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"regexp"
	"slices"
	"strings"
	"testing"
)

// BootstrapDefinitions enumerates every file under migrations/. The tracked
// runner skips completed files, but an existing database without receipts must
// replay the entire tree once. Retries can also replay an interrupted file.
// Keep that replay path free of index rebuild loops and idempotent where
// historical SQL has already run.
//
// An index name that one definition CREATEs and another DROPs breaks that. The
// drop leaves the name absent, so the next bootstrap's `IF NOT EXISTS` no
// longer skips and rebuilds the index -- concurrently, over a populated table
// -- and the drop removes it again in the same replay. Replacing an
// index therefore means creating the replacement under a NEW name and dropping
// the old one, with no create of the old name left in the tree:
// 059_relationship_family_candidate_index.sql with
// 068_drop_relationship_family_candidate_index_legacy.sql is the shape, and
// 101/102 is the same shape for code_reachability_rows.

// migrationIndexCreatePattern and migrationIndexDropPattern read the index name
// out of a CREATE INDEX or DROP INDEX statement in any of the spellings this
// directory uses: UNIQUE, CONCURRENTLY, and IF [NOT] EXISTS are all optional.
var (
	migrationIndexCreatePattern = regexp.MustCompile(
		`(?is)\bCREATE\s+(?:UNIQUE\s+)?INDEX\s+(?:CONCURRENTLY\s+)?(?:IF\s+NOT\s+EXISTS\s+)?([A-Za-z_][A-Za-z0-9_$]*)`)
	migrationIndexDropPattern = regexp.MustCompile(
		`(?is)\bDROP\s+INDEX\s+(?:CONCURRENTLY\s+)?(?:IF\s+EXISTS\s+)?([A-Za-z_][A-Za-z0-9_$]*)`)
)

// replayRebuiltIndexNames are the index names a full untracked replay both
// drops and recreates, wasting a build on an existing database. It holds
// one entry, and an entry is a record of a known defect rather than a licence:
// the assertion below requires the violating set to equal this list exactly, so
// a new offender fails the test and cannot be waved through without adding a
// name here and inviting the review that costs.
//
// It listed fact_records_identity_epoch_idx until #6543. Migration 069 created
// that name, 076 dropped it, and 077 created it again under the SAME name with
// a wider predicate, so every historical bootstrap dropped the index and rebuilt it
// concurrently over fact_records with no covering index in between. Deleting a
// file could not fix that the way it fixed code_reachability_entity_repository_idx,
// because the replacement reused the name: an install still holding 069's
// definition was indistinguishable from one holding 077's. #6543 applied the
// 059/068 and 101/102 shape instead -- the surviving predicate is created under
// a new name and the legacy name only ever dropped, which
// TestIdentityEpochIndexIsCreatedOnceAndNeverDropped pins.
//
// fact_records_supply_chain_impact_package_lookup_idx (#10544): migration
// 003 creates the name and is shipped and immutable (#7002 pins its
// checksum, and the ledger rejects a changed checksum on every tracked
// install), so the create cannot leave the tree the way the 059/068 and
// 101/102 creates did. Migration 293 drops it concurrently and the Go
// bootstrap fragment no longer creates it, so every tracked install
// converges once and stays converged; the cost recorded here falls only on
// a full untracked replay over an existing database, which rebuilds the
// index in 003 and drops it again in 293. The replacement (migration 291)
// already lives under a new name, so no rename can remove the pair.
//
// supply_chain_impact_finding_supports_covering_winner_idx (#12366):
// migration 366 creates the name and is shipped and immutable (#7002 pins
// its checksum), so the create stays in the tree. Migration 538 builds the
// KEV-first covering_winner_v2_idx replacement and migration 539 drops the
// v1 index concurrently (adjacent net-zero replacement). Every tracked
// install converges once; an untracked replay rebuilds the index in 366
// and drops it again in 539.
// supply_chain_impact_finding_supports_keyed_triple_guard_idx (#11905):
// migration 363 creates the name and is shipped and immutable (#7002 pins
// its checksum), so the create stays in the tree. Migration 379 drops it
// concurrently in favor of migration 366's covering_winner_idx (a strict
// superset under a new name). Every tracked install converges once; an
// untracked replay rebuilds the index in 363 and drops it again in 379.
// Nine verified zero-scan legacy/post-358 fact_records indexes (#11937):
// migrations 003, 084, 288, 289, and 337 are shipped and immutable (#7002),
// so their creates stay in the tree. Migrations 391-399 drop each index
// concurrently and schema_fact_records*.go no longer creates them, so every
// tracked install converges once and stays converged.
// Six verified zero-scan fact_records indexes (#11937 Part 1B): migrations
// 003 and 003a are shipped and immutable (#7002), so their creates stay in the
// tree. Migrations 435-440 drop each index concurrently (438 using the full
// 66-byte DDL identifier matching 003a) and schema_fact_records*.go no longer
// creates the three Go-mirrored indexes, so every tracked install converges
// once and stays converged.
// fact_work_items_cross_scope_source_v2_idx (#12224): migration 113 is shipped
// and immutable (#7002 pins its checksum), so its create stays in the tree.
// Migration 449 builds replacement fact_work_items_cross_scope_source_v3_idx
// (including dns_record_materialization), and migration 450 drops v2_idx
// concurrently; every tracked install converges once and stays converged.
// fact_records_domain_family_fact_id_uniq (#11944): migration 511 creates the
// name and is shipped and immutable (#7002 pins its checksum), so the create
// stays in the tree. Migration 514 drops it concurrently to eliminate the
// PostgreSQL ExecInsertIndexTuples UNIQUE_CHECK_YES dual-unique-index 23505
// concurrency hazard; every tracked install converges once and stays converged.
// collector_evidence_summary_scope_gen_idx: migration 036 creates the name and
// is shipped and immutable (#7002 pins its checksum), so the create stays in the
// tree. Migration 521 drops it concurrently because collector_evidence_summary_pkey
// already leads with (scope_id, generation_id, evidence_source, source_system);
// every tracked install converges once and stays converged.
// Nine retired fact_records indexes (#12920 Stage 5 of #11935): migrations
// 003, 075, 088, 291, 360, and 428 are shipped and immutable (#7002), so their
// creates stay in the tree. Migrations 532a-532k drop each leaf-local index
// concurrently (plus the defensive pre-524 unsplit anchor_payload_trgm_idx
// name), and schema_fact_records*.go no longer creates the retired indexes
// it previously mirrored, so every tracked install converges once and stays
// converged.
// fact_work_items_reducer_conflict_claim_idx (#11941): migration 005 creates
// the name and is shipped and immutable (#7002 pins its checksum), so the
// create stays in the tree. Migration 550 drops it concurrently because
// live-lease fencing runs through fact_work_items_reducer_live_lease_uniq
// plus live_fence_keys (migration 548) and pg_stat_user_indexes shows
// near-zero lifetime scans; every tracked install converges once and stays
// converged, and an untracked replay rebuilds it in 005 and drops it in 550.
var replayRebuiltIndexNames = []string{
	"collector_evidence_summary_scope_gen_idx",
	"fact_records_active_container_image_refs_idx",
	"fact_records_active_package_dependency_entity_idx",
	"fact_records_anchor_payload_trgm_idx",
	"fact_records_container_image_identity_digest_idx",
	"fact_records_container_image_identity_legacy_cleanup_idx",
	"fact_records_container_image_identity_outcome_idx",
	"fact_records_container_image_identity_ref_idx",
	"fact_records_container_image_identity_repository_idx",
	"fact_records_container_image_identity_service_anchor_idx",
	"fact_records_container_image_identity_source_repository_anchor_idx",
	"fact_records_container_image_identity_workload_anchor_idx",
	"fact_records_domain_family_fact_id_uniq",
	"fact_records_kubernetes_live_namespace_lookup_idx",
	"fact_records_kubernetes_live_pod_template_object_idx",
	"fact_records_sci_foreign_member_tokens_v4_idx",
	"fact_records_supply_chain_impact_active_scan_idx",
	"fact_records_supply_chain_impact_advisory_lookup_idx",
	"fact_records_supply_chain_impact_finding_id_idx",
	"fact_records_supply_chain_impact_group_members_idx",
	"fact_records_supply_chain_impact_lookup_idx",
	"fact_records_supply_chain_impact_package_lookup_idx",
	"fact_records_supply_chain_impact_priority_lookup_idx",
	"fact_records_supply_chain_impact_repository_lookup_idx",
	"fact_records_supply_chain_impact_status_lookup_idx",
	"fact_records_supply_chain_impact_winners_keyed_idx",
	"fact_records_work_item_external_link_url_idx",
	"fact_work_items_cross_scope_source_v2_idx",
	"fact_work_items_cross_scope_source_v3_idx",
	"fact_work_items_cross_scope_source_v4_idx",
	"fact_work_items_reducer_conflict_claim_idx",
	"supply_chain_impact_finding_supports_keyed_triple_guard_idx",
	"supply_chain_impact_finding_supports_covering_winner_idx",
}

// replayGuardedRedefinition records an index name a later migration redefines
// IN PLACE because an immutable earlier migration still creates the name. The
// drop is legitimate only while it is guarded on the stale definition, so it
// fires once per database and is a no-op on every replay after the live create
// has run; TestReplayGuardedRedefinitionsAreGuarded pins that shape and a live
// test proves the no-rebuild behaviour against real Postgres.
type replayGuardedRedefinition struct {
	// DropPath is the only definition allowed to drop the name.
	DropPath string
	// Guard must appear in DropPath's statements: the predicate that limits
	// the drop to the stale definition.
	Guard string
	// LivePath is the last definition to create the name, and its create must
	// carry LiveMarker, the column the guard looks for.
	LivePath   string
	LiveMarker string
	// LiveProof names the live test that proves a replay neither drops nor
	// rebuilds the redefined index.
	LiveProof string
}

// replayGuardedRedefinitions is keyed by index name. An entry exempts that name
// from TestBootstrapDefinitionsDoNotRebuildIndexesOnEveryReplay only while
// TestReplayGuardedRedefinitionsAreGuarded holds for it.
//
// service_materialization_generations_active_service_idx (#6475): migration
// 025 is shipped and immutable and creates the name on (service_id). Replacing
// it under a new name would leave 025 recreating the single-active-per-service
// index on any untracked replay, which FAILS once two ingestion scopes hold an
// active generation for one service id. So 128 drops the name only while its
// indexdef lacks scope_id, and 129 recreates it on (scope_id, service_id);
// after that, 025, 128, and 129 are all no-ops on replay.
var replayGuardedRedefinitions = map[string]replayGuardedRedefinition{
	"service_materialization_generations_active_service_idx": {
		DropPath:   "go/internal/storage/postgres/migrations/128_service_materialization_generations_active_service_idx_rescope.sql",
		Guard:      "indexdef NOT LIKE '%scope_id%'",
		LivePath:   "go/internal/storage/postgres/migrations/129_service_materialization_generations_active_service_idx_v2.sql",
		LiveMarker: "(scope_id, service_id)",
		LiveProof:  "TestServiceMaterializationActiveIndexReplayConvergesLive",
	},
	// content_files_language_repo_idx (#7728): migration 004 is shipped and
	// immutable and creates the name with the old (language, repo_id)
	// definition under IF NOT EXISTS, which matches on NAME only. Replacing
	// it under a new name would leave 004 recreating the old definition on
	// any untracked replay, so 171 drops the name only while its indexdef
	// lacks indexed_at, and 172 recreates it on
	// (language, repo_id) INCLUDE (indexed_at); after that, 004, 171, and
	// 172 are all no-ops on replay.
	"content_files_language_repo_idx": {
		DropPath:   "go/internal/storage/postgres/migrations/171_drop_content_files_language_repo_idx.sql",
		Guard:      "indexdef NOT LIKE '%indexed_at%'",
		LivePath:   "go/internal/storage/postgres/migrations/172_content_files_language_covering_idx.sql",
		LiveMarker: "(language, repo_id) INCLUDE (indexed_at)",
		LiveProof:  "TestContentFilesLanguageCoveringIndexReplayConvergesLive",
	},
	// supply_chain_impact_winners_dirty_log_scope_key_uniq (#11940): migration
	// 306 is shipped and immutable and creates the name on (scope_id,
	// generation_id). Sharding requires (shard_id, scope_id, generation_id) so
	// scope marks fan out independently across shards 0..15; 389 drops the
	// 2-column definition only while its indexdef lacks shard_id, and 390
	// recreates it on (shard_id, scope_id, generation_id); after that, 306,
	// 389, and 390 are all no-ops on replay.
	"supply_chain_impact_winners_dirty_log_scope_key_uniq": {
		DropPath:   "go/internal/storage/postgres/migrations/389_supply_chain_impact_winners_dirty_log_scope_shard_uniq_drop.sql",
		Guard:      "indexdef NOT LIKE '%shard_id%'",
		LivePath:   "go/internal/storage/postgres/migrations/390_supply_chain_impact_winners_dirty_log_scope_shard_uniq.sql",
		LiveMarker: "(shard_id, scope_id, generation_id)",
		LiveProof:  "TestSupplyChainImpactWinnersResweepShardedScopeIndexReplayConvergesLive",
	},
}

// TestBootstrapDefinitionsDoNotRebuildIndexesOnEveryReplay fails when a
// bootstrap definition creates an index name another definition drops, because
// the pair costs a concurrent index build on first untracked replay.
func TestBootstrapDefinitionsDoNotRebuildIndexesOnEveryReplay(t *testing.T) {
	t.Parallel()

	created := map[string][]string{}
	dropped := map[string][]string{}
	createCount, dropCount := 0, 0
	for _, definition := range BootstrapDefinitions() {
		statements := stripSQLLineComments(definition.SQL)
		for _, match := range migrationIndexCreatePattern.FindAllStringSubmatch(statements, -1) {
			created[match[1]] = append(created[match[1]], definition.Path)
			createCount++
		}
		for _, match := range migrationIndexDropPattern.FindAllStringSubmatch(statements, -1) {
			dropped[match[1]] = append(dropped[match[1]], definition.Path)
			dropCount++
		}
	}
	// A regex that stopped matching would make every assertion below vacuously
	// true, so require the scan to have found the statements it exists to read.
	if createCount < 200 || dropCount < 5 {
		t.Fatalf("scanned %d CREATE INDEX and %d DROP INDEX statements, want at least 200 and 5; the statement patterns no longer match the migrations",
			createCount, dropCount)
	}

	rebuilt := make([]string, 0, len(dropped))
	for name := range dropped {
		if _, guarded := replayGuardedRedefinitions[name]; guarded {
			continue
		}
		if _, ok := created[name]; ok {
			rebuilt = append(rebuilt, name)
		}
	}
	slices.Sort(rebuilt)
	want := slices.Clone(replayRebuiltIndexNames)
	slices.Sort(want)
	if !slices.Equal(rebuilt, want) {
		for _, name := range rebuilt {
			if !slices.Contains(want, name) {
				t.Errorf("index %s is created by %v and dropped by %v, so an untracked replay rebuilds it; create the replacement under a new name and leave no create of the dropped one",
					name, created[name], dropped[name])
			}
		}
		for _, name := range want {
			if !slices.Contains(rebuilt, name) {
				t.Errorf("index %s no longer has a create/drop pair; remove it from replayRebuiltIndexNames", name)
			}
		}
	}
}

// TestReplayGuardedRedefinitionsAreGuarded holds every exemption in
// replayGuardedRedefinitions to its shape: exactly one definition drops the
// name, that drop sits in a DO block behind the recorded guard, and the last
// create of the name carries the column the guard tests for -- so the guard
// turns false as soon as the live create has run.
func TestReplayGuardedRedefinitionsAreGuarded(t *testing.T) {
	t.Parallel()

	byPath := map[string]string{}
	createPaths, dropPaths := map[string][]string{}, map[string][]string{}
	for _, definition := range BootstrapDefinitions() {
		statements := stripSQLLineComments(definition.SQL)
		byPath[definition.Path] = statements
		for _, match := range migrationIndexCreatePattern.FindAllStringSubmatch(statements, -1) {
			createPaths[match[1]] = append(createPaths[match[1]], definition.Path)
		}
		for _, match := range migrationIndexDropPattern.FindAllStringSubmatch(statements, -1) {
			dropPaths[match[1]] = append(dropPaths[match[1]], definition.Path)
		}
	}
	for name, want := range replayGuardedRedefinitions {
		if got := dropPaths[name]; !slices.Equal(got, []string{want.DropPath}) {
			t.Errorf("%s is dropped by %v, want only the guarded %s", name, got, want.DropPath)
		}
		drop := byPath[want.DropPath]
		if !strings.Contains(drop, "DO $$") || !strings.Contains(drop, want.Guard) {
			t.Errorf("%s drops %s without the guard %q inside a DO block; an unguarded drop rebuilds the index on every replay", want.DropPath, name, want.Guard)
		}
		creates := createPaths[name]
		if len(creates) == 0 || creates[len(creates)-1] != want.LivePath {
			t.Errorf("%s is created by %v, want %s to be the last create", name, creates, want.LivePath)
			continue
		}
		if !strings.Contains(byPath[want.LivePath], want.LiveMarker) {
			t.Errorf("%s creates %s without %q, so the guard in %s would drop it again on every replay", want.LivePath, name, want.LiveMarker, want.DropPath)
		}
		if want.LiveProof == "" {
			t.Errorf("%s has no live replay proof recorded", name)
		}
	}
}

// TestIdentityEpochIndexIsCreatedOnceAndNeverDropped pins the end state #6543
// needs for the container-image identity epoch probe. The surviving predicate
// -- the one admitting Dockerfile base-image `file` facts, which
// identityFactFilterSQL requires and TestIdentityEpochIndexPredicateMatchesIdentityFactFilter
// drift-locks -- has exactly one create under a NEW name and no drop, and the
// legacy name has a drop and no create at all. A steady-state bootstrap
// therefore issues neither an index build nor a drop for either name, where
// before #6543 it issued one of each on every single startup.
func TestIdentityEpochIndexIsCreatedOnceAndNeverDropped(t *testing.T) {
	t.Parallel()

	const (
		liveIndex     = "fact_records_identity_epoch_idx_v2"
		scopeGenIndex = "fact_records_identity_epoch_scope_gen_idx"
		legacyIndex   = "fact_records_identity_epoch_idx"
	)
	creates, drops := migrationIndexCreateDropCounts()
	for _, want := range []struct {
		name    string
		creates int
		drops   int
	}{
		{name: liveIndex, creates: 1, drops: 0},
		{name: scopeGenIndex, creates: 1, drops: 0},
		{name: legacyIndex, creates: 0, drops: 1},
	} {
		if creates[want.name] != want.creates || drops[want.name] != want.drops {
			t.Errorf("%s has %d creates and %d drops, want %d and %d",
				want.name, creates[want.name], drops[want.name], want.creates, want.drops)
		}
	}
}

// migrationIndexCreateDropCounts counts, per index name, how many bootstrap
// definitions create it and how many drop it. Comment prose is stripped first
// so a migration header describing a statement is not counted as one.
func migrationIndexCreateDropCounts() (creates, drops map[string]int) {
	creates, drops = map[string]int{}, map[string]int{}
	for _, definition := range BootstrapDefinitions() {
		statements := stripSQLLineComments(definition.SQL)
		for _, match := range migrationIndexCreatePattern.FindAllStringSubmatch(statements, -1) {
			creates[match[1]]++
		}
		for _, match := range migrationIndexDropPattern.FindAllStringSubmatch(statements, -1) {
			drops[match[1]]++
		}
	}
	return creates, drops
}

// TestCodeReachabilityWalkIndexIsCreatedOnceAndNeverDropped pins the specific
// end state #5167 needs: the four-column walk index has exactly one create and
// no drop, and the two-column index it supersedes has a drop and no create at
// all, so a steady-state bootstrap issues neither a build nor a drop for
// code_reachability_rows.
func TestCodeReachabilityWalkIndexIsCreatedOnceAndNeverDropped(t *testing.T) {
	t.Parallel()

	const (
		walkIndex       = "code_reachability_entity_repository_scope_generation_idx"
		supersededIndex = "code_reachability_entity_repository_idx"
	)
	creates, drops := migrationIndexCreateDropCounts()
	for _, want := range []struct {
		name    string
		creates int
		drops   int
	}{
		{name: walkIndex, creates: 1, drops: 0},
		{name: supersededIndex, creates: 0, drops: 1},
	} {
		if creates[want.name] != want.creates || drops[want.name] != want.drops {
			t.Errorf("%s has %d creates and %d drops, want %d and %d",
				want.name, creates[want.name], drops[want.name], want.creates, want.drops)
		}
	}
}

// stripSQLLineComments removes whole-line `--` comments so prose describing a
// statement is not read as one. Every comment in migrations/ is a whole-line
// comment; a trailing comment on a statement line is left alone deliberately,
// because removing it would need an SQL lexer to tell a comment from a `--`
// inside a string literal.
func stripSQLLineComments(sql string) string {
	lines := strings.Split(sql, "\n")
	kept := make([]string, 0, len(lines))
	for _, line := range lines {
		if strings.HasPrefix(strings.TrimSpace(line), "--") {
			continue
		}
		kept = append(kept, line)
	}
	return strings.Join(kept, "\n")
}

// TestCodeReachabilityPageRankIndexIsCreatedOnceAndNeverDropped pins the same
// end state for the index the cross-repo consumer-evidence PAGE needs (#6527).
// That statement orders a producer entity's consumers by confidence ahead of
// its LIMIT, so without an index in that order Postgres has to read the whole
// fan-in group before it can emit the group's first row. The index carrying the
// order is a create with no drop, like every other index in this directory: an
// install that already has it does no index work on bootstrap.
func TestCodeReachabilityPageRankIndexIsCreatedOnceAndNeverDropped(t *testing.T) {
	t.Parallel()

	const pageRankIndex = "code_reachability_entity_confidence_rank_idx"
	creates, drops := migrationIndexCreateDropCounts()
	if creates[pageRankIndex] != 1 || drops[pageRankIndex] != 0 {
		t.Errorf("%s has %d creates and %d drops, want 1 and 0",
			pageRankIndex, creates[pageRankIndex], drops[pageRankIndex])
	}
}

// TestContentEntitiesLanguageTypeIndexIsCreatedOnceAndNeverDropped pins the
// same end state for the index the language/entity-type content read needs
// (#6540). At the checkout where this was diagnosed no index in this directory
// carried `language` at all (104 has since merged and does), so
// a filter matching no rows -- (hcl, Function), which is empty in any real
// corpus because HCL has no function declarations -- walked
// content_entities_path_idx to the end and returned nothing after 2,013,451
// buffers. The index carrying the equality and the ORDER BY is a create with no
// drop: an install that already has it does no index work on bootstrap.
//
// content_entities is hot and continuously ingested, which is exactly why a
// rebuild-every-startup pair would be worse here than on a colder table.
func TestContentEntitiesLanguageTypeIndexIsCreatedOnceAndNeverDropped(t *testing.T) {
	t.Parallel()

	const languageTypeIndex = "content_entities_language_type_path_idx"
	creates, drops := 0, 0
	for _, definition := range BootstrapDefinitions() {
		statements := stripSQLLineComments(definition.SQL)
		for _, match := range migrationIndexCreatePattern.FindAllStringSubmatch(statements, -1) {
			if match[1] == languageTypeIndex {
				creates++
			}
		}
		for _, match := range migrationIndexDropPattern.FindAllStringSubmatch(statements, -1) {
			if match[1] == languageTypeIndex {
				drops++
			}
		}
	}
	if creates != 1 || drops != 0 {
		t.Errorf("%s has %d creates and %d drops, want 1 and 0", languageTypeIndex, creates, drops)
	}
}

// TestContentEntitiesLanguageTypeIndexCarriesTheOrderByKey pins WHY the index
// works, which the create/drop guard above cannot see.
//
// This change measured a plain (language, entity_type) index -- #6540 named it
// as a candidate to try, it did not measure it -- and the planner did not take
// it: with it present the plan was byte-identical to the baseline, still
// an ordered walk of content_entities_path_idx with `Rows Removed by Filter:
// 2000000`. What makes the shipped index usable is that its trailing columns
// are exactly the statement's ORDER BY key, so one ordered index scan serves
// the equality AND the sort. Truncating it back to two columns would leave the
// name and the guard above intact while silently restoring the defect, so the
// column list is asserted here rather than assumed.
func TestContentEntitiesLanguageTypeIndexCarriesTheOrderByKey(t *testing.T) {
	t.Parallel()

	const (
		indexName = "content_entities_language_type_path_idx"
		// The ORDER BY of SearchEntitiesByLanguageAndTypeForAccess, preceded by
		// the two equality columns its WHERE binds.
		wantColumns = "(language, entity_type, relative_path, start_line, entity_name)"
	)
	var found string
	for _, definition := range BootstrapDefinitions() {
		if !strings.Contains(definition.SQL, indexName) {
			continue
		}
		for _, line := range strings.Split(stripSQLLineComments(definition.SQL), "\n") {
			if strings.Contains(line, "ON content_entities") {
				found = strings.TrimSpace(line)
			}
		}
	}
	if found == "" {
		t.Fatalf("no CREATE INDEX statement for %s found in the bootstrap definitions", indexName)
	}
	if !strings.Contains(found, wantColumns) {
		t.Errorf("%s is defined as %q, want the equality columns followed by the statement's ORDER BY key %s; a shorter key is not taken by the planner under ORDER BY ... LIMIT (#6540)",
			indexName, found, wantColumns)
	}
}

// TestContentEntitiesRepoLanguageTypeIndexIsCreatedOnceAndNeverDropped pins the
// same end state for the index that bounds the #6540 existence gate by
// repository (#7729): one create, no drop, so an install that has it does no
// index work on bootstrap and content_entities (hot, continuously ingested) is
// never asked to rebuild it.
func TestContentEntitiesRepoLanguageTypeIndexIsCreatedOnceAndNeverDropped(t *testing.T) {
	t.Parallel()

	const repoLanguageTypeIndex = "content_entities_repo_language_type_idx"
	creates, drops := migrationIndexCreateDropCounts()
	if creates[repoLanguageTypeIndex] != 1 || drops[repoLanguageTypeIndex] != 0 {
		t.Errorf("%s has %d creates and %d drops, want 1 and 0",
			repoLanguageTypeIndex, creates[repoLanguageTypeIndex], drops[repoLanguageTypeIndex])
	}
}

// TestContentEntitiesRepoLanguageTypeIndexKeyLeadsWithRepository pins WHY the
// index works, which the create/drop guard above cannot see. The existence gate
// binds repo_id, language and entity_type by equality; with repo_id first the
// gate is one btree descent whatever the repository's rows look like in the
// corpus-wide (language, entity_type) index. Reordering the key to lead with
// language, or dropping repo_id, keeps the name and the guard above intact
// while restoring the defect (121,106 filtered entries, 155,688 buffers on the
// production read replica), so the column list is asserted here.
func TestContentEntitiesRepoLanguageTypeIndexKeyLeadsWithRepository(t *testing.T) {
	t.Parallel()

	const (
		indexName   = "content_entities_repo_language_type_idx"
		wantColumns = "(repo_id, language, entity_type)"
	)
	var found string
	for _, definition := range BootstrapDefinitions() {
		if !strings.Contains(definition.SQL, indexName) {
			continue
		}
		for _, line := range strings.Split(stripSQLLineComments(definition.SQL), "\n") {
			if strings.Contains(line, "ON content_entities") {
				found = strings.TrimSpace(line)
			}
		}
	}
	if found == "" {
		t.Fatalf("no CREATE INDEX statement for %s found in the bootstrap definitions", indexName)
	}
	if !strings.Contains(found, wantColumns) {
		t.Errorf("%s is defined as %q, want the three equality columns %s with repo_id first (#7729)",
			indexName, found, wantColumns)
	}
}

// TestContentEntitiesPageReadIndexIsCreatedOnceAndNeverDropped pins the same
// end state for the index that stops the language-query ordered page read at
// LIMIT (#7735): one create, no drop, so an install that has it does no index
// work on bootstrap and content_entities (hot, continuously ingested) is never
// asked to rebuild it.
func TestContentEntitiesPageReadIndexIsCreatedOnceAndNeverDropped(t *testing.T) {
	t.Parallel()

	const pageReadIndex = "content_entities_repo_language_type_path_idx"
	creates, drops := migrationIndexCreateDropCounts()
	if creates[pageReadIndex] != 1 || drops[pageReadIndex] != 0 {
		t.Errorf("%s has %d creates and %d drops, want 1 and 0",
			pageReadIndex, creates[pageReadIndex], drops[pageReadIndex])
	}
}

// TestContentEntitiesPageReadIndexCarriesEqualityPlusOrderBy pins WHY the
// index works, which the create/drop guard above cannot see. The page read
// binds repo_id, language and entity_type by equality and orders by
// relative_path, start_line, entity_name; with the equality columns first and
// the ORDER BY key after, the page is one btree descent that stops at LIMIT.
// A truncated key (the 164 gate key without the ordering tail) keeps the name
// and the guard above intact while restoring the defect (78,933 filtered
// entries, 80,234 buffers on the scratch clone), so the full column list is
// asserted here.
func TestContentEntitiesPageReadIndexCarriesEqualityPlusOrderBy(t *testing.T) {
	t.Parallel()

	const (
		indexName   = "content_entities_repo_language_type_path_idx"
		wantColumns = "(repo_id, language, entity_type, relative_path, start_line, entity_name)"
	)
	var found string
	for _, definition := range BootstrapDefinitions() {
		if !strings.Contains(definition.SQL, indexName) {
			continue
		}
		for _, line := range strings.Split(stripSQLLineComments(definition.SQL), "\n") {
			if strings.Contains(line, "ON content_entities") {
				found = strings.TrimSpace(line)
			}
		}
	}
	if found == "" {
		t.Fatalf("no CREATE INDEX statement for %s found in the bootstrap definitions", indexName)
	}
	if !strings.Contains(found, wantColumns) {
		t.Errorf("%s is defined as %q, want equality plus ORDER BY %s (#7735)",
			indexName, found, wantColumns)
	}
}

// TestEshuSearchIndexDocumentsBM25PostingIndexKeyCoversPostingLookup pins WHY
// the index works, which the create/drop guard above cannot see. The narrowed
// lateral probes by full document key and scores from repo_id and
// document_length; with the pkey columns as the key and exactly those two
// scoring columns INCLUDEd, the hot path is an Index Only Scan with Heap
// Fetches 0. Reordering the key, or widening INCLUDE to the payload, keeps
// the name and the guard above intact while restoring the defect (thousands
// of heap reads cold on a broad term), so the column list is asserted here.
func TestEshuSearchIndexDocumentsBM25PostingIndexKeyCoversPostingLookup(t *testing.T) {
	t.Parallel()

	const (
		indexName   = "eshu_search_index_documents_bm25_posting_idx"
		wantColumns = "(scope_id, generation_id, document_id) INCLUDE (repo_id, document_length)"
	)
	var found string
	for _, definition := range BootstrapDefinitions() {
		if !strings.Contains(definition.SQL, indexName) {
			continue
		}
		for _, line := range strings.Split(stripSQLLineComments(definition.SQL), "\n") {
			if strings.Contains(line, "ON eshu_search_index_documents") {
				found = strings.TrimSpace(line)
			}
		}
	}
	if found == "" {
		t.Fatalf("no CREATE INDEX statement for %s found in the bootstrap definitions", indexName)
	}
	if !strings.Contains(found, wantColumns) {
		t.Errorf("%s is defined as %q, want the posting key %s (#7727)",
			indexName, found, wantColumns)
	}
}
