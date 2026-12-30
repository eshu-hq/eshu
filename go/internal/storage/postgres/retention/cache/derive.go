// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cache

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// Batch-dependent content-attribution tables that depend on the ordered batch
// $1 and retained generations outside $1; these are never cached per
// generation and instead run through the doomed_files / doomed_entities fast
// paths only when at least one candidate in the batch holds live file or
// content_entity facts.
var (
	doomedFileTables = []string{
		"content_file_references",
		"content_files",
		"content_file_secret_lines",
	}
	doomedEntityTables = []string{
		"content_entities",
		"infra_resource_entities",
	}
	// cacheableOwnedTables are the closed-mutator generation-owned tables whose
	// counts change only under generation retention chunk predrain or
	// search-index drain (both of which call cache.Invalidate in the same tx).
	// Every arm in generationRetentionRowCountsQuery must be explicitly assigned
	// here, to volatileTables, or to doomedFileTables/doomedEntityTables so
	// future oracle additions fail closed rather than defaulting to cached.
	cacheableOwnedTables = []string{
		"admission_decision_evidence",
		"admission_decisions",
		"code_reachability_repository_watermarks",
		"code_reachability_rows",
		"code_root_verdicts",
		"container_image_identity_cutovers",
		"deferred_backfill_partition_memo",
		"eshu_search_document_projection_state",
		"eshu_search_index_documents",
		"eshu_search_index_stats",
		"eshu_search_index_terms",
		"eshu_search_vector_metadata",
		"eshu_search_vector_scope_state",
		"eshu_search_vector_values",
		"fact_records",
		"generation_commit_fences",
		"iac_reachability_rows",
		"reducer_input_invalid_facts",
		"relationship_reference_candidate_keys",
		"security_alert_reconciliation_keys",
		"security_alert_target_read_states",
		"security_alert_unread_repositories",
		"semantic_extraction_jobs",
		"supply_chain_impact_finding_supports",
		"supply_chain_impact_retracted_finding_keys",
	}
	// volatileTables are generation-owned tables with independent mutators
	// outside chunk predrain and search-index retention (obligation pruners,
	// reopen fingerprint/owed invalidators, consumption key rebuilds, work-item
	// lease sweeps, replay/repair writers, retirement intent purges, the
	// vulnerability catalog index sync and its backfill, and rebuild
	// resets). They are NEVER cached and are always queried live in
	// Queries.VolatileQuery on every cache-hit or partial-miss CountRows call.
	volatileTables = []string{
		"activation_obligations",
		"argocd_manifest_scope_index",
		"aws_drift_reopen_fingerprints",
		"container_identity_reopen_epochs",
		"deferred_maintenance_reopen_owed",
		"deployable_unit_reopen_fingerprints",
		"fact_replay_events",
		"fact_work_items",
		"graph_projection_phase_repair_queue",
		"graph_projection_phase_state",
		"package_manifest_consumption_keys",
		"package_registry_identity_keys",
		"producer_activation_obligations",
		"service_catalog_correlation_reopen_fingerprints",
		"shared_projection_acceptance",
		"shared_projection_intents",
		"shared_projection_unroutable_intents",
		"vuln_catalog_cpe_index",
		"vuln_catalog_package_index",
		"workload_materialization_reopen_fingerprints",
	}
)

var armTablePattern = regexp.MustCompile(`'([a-z0-9_]+)' AS table_name`)

// Queries holds the split SQL statements derived directly from the shipped
// generationRetentionRowCountsQuery so any new cascade arm added to the oracle
// is automatically reflected without hand-copied SQL drift.
type Queries struct {
	// FullQuery is the unchanged oracle query passed to NewQueries.
	FullQuery string
	// OwnedQuery counts only the cacheable closed-mutator generation-owned
	// tables (all arms outside doomed_files, doomed_entities, and
	// volatileTables), using the single candidate CTE.
	OwnedQuery string
	// VolatileQuery counts the volatile externally-mutated tables live on every
	// cache-hit or partial-miss CountRows call (never cached).
	VolatileQuery string
	// DoomedFilesQuery counts the three file-content tables (content_files,
	// content_file_references, content_file_secret_lines) over the full batch.
	DoomedFilesQuery string
	// DoomedEntitiesQuery counts the two entity-content tables
	// (content_entities, infra_resource_entities) over the full batch.
	DoomedEntitiesQuery string
	// OwnedTables lists every cacheable generation-owned table name in OwnedQuery.
	OwnedTables []string
	// VolatileTables lists every live-queried volatile table name in VolatileQuery.
	VolatileTables []string
	// SchemaVersion is a deterministic positive non-zero int64 (>= 2)
	// fingerprint of OwnedQuery stored in __complete so schema evolution
	// (added, removed, or rewritten cached arms) automatically misses stale
	// cache entries and recomputes.
	SchemaVersion int64

	ownedTableSet map[string]struct{}
}

// NewQueries derives the cacheable owned, live volatile, and doomed-content
// queries from fullRowCountsQuery. It panics if fullRowCountsQuery no longer
// carries the expected CTE markers, arms, or invariants, catching drift at init.
func NewQueries(fullRowCountsQuery string) Queries {
	queries, err := DeriveQueries(fullRowCountsQuery)
	if err != nil {
		panic(err)
	}
	return queries
}

// DeriveQueries splits fullRowCountsQuery into cacheable owned arms, live
// volatile arms, and batch-dependent content-attribution arms, failing closed
// on missing markers, merged/malformed UNION ALL arms, duplicate table names,
// missing required arms, or arm-count drift.
func DeriveQueries(fullRowCountsQuery string) (Queries, error) {
	const (
		candidateFilesMarker    = ",\ncandidate_files AS ("
		candidateEntitiesMarker = ",\ncandidate_entities AS ("
		firstArmMarker          = "\nSELECT candidate.generation_id, 'fact_records' AS table_name,"
	)
	filesIdx := strings.Index(fullRowCountsQuery, candidateFilesMarker)
	if filesIdx < 0 {
		return Queries{}, fmt.Errorf("row count cache: full query missing %q", candidateFilesMarker)
	}
	entitiesIdx := strings.Index(fullRowCountsQuery, candidateEntitiesMarker)
	if entitiesIdx < 0 || entitiesIdx <= filesIdx {
		return Queries{}, fmt.Errorf("row count cache: full query missing %q after candidate_files", candidateEntitiesMarker)
	}
	firstArmIdx := strings.Index(fullRowCountsQuery, firstArmMarker)
	if firstArmIdx < 0 || firstArmIdx <= entitiesIdx {
		return Queries{}, fmt.Errorf("row count cache: full query missing %q after candidate_entities", firstArmMarker)
	}

	baseCTE := strings.TrimSpace(fullRowCountsQuery[:filesIdx])
	filesCTEs := fullRowCountsQuery[filesIdx:entitiesIdx]
	entitiesCTEs := fullRowCountsQuery[entitiesIdx:firstArmIdx]
	armsText := strings.TrimSpace(fullRowCountsQuery[firstArmIdx:])

	rawArms := strings.Split(armsText, "\nUNION ALL\n")
	if len(rawArms) < 10 {
		return Queries{}, fmt.Errorf("row count cache: parsed only %d UNION ALL arms, want >= 10", len(rawArms))
	}

	var ownedArms, volatileArms, fileArms, entityArms []string
	var ownedTables, foundVolatileTables []string
	seenAll := make(map[string]bool, len(rawArms))
	seenFiles := make(map[string]bool, len(doomedFileTables))
	seenEntities := make(map[string]bool, len(doomedEntityTables))
	seenVolatile := make(map[string]bool, len(volatileTables))

	for _, rawArm := range rawArms {
		arm := strings.TrimSpace(rawArm)
		matches := armTablePattern.FindAllStringSubmatch(arm, -1)
		if len(matches) != 1 {
			return Queries{}, fmt.Errorf("row count cache: arm has %d table_name literals, want 1:\n%s", len(matches), arm)
		}
		table := matches[0][1]
		if seenAll[table] {
			return Queries{}, fmt.Errorf("row count cache: duplicate table_name arm %q", table)
		}
		seenAll[table] = true
		switch {
		case slices.Contains(doomedFileTables, table):
			fileArms = append(fileArms, arm)
			seenFiles[table] = true
		case slices.Contains(doomedEntityTables, table):
			entityArms = append(entityArms, arm)
			seenEntities[table] = true
		case slices.Contains(volatileTables, table):
			volatileArms = append(volatileArms, arm)
			foundVolatileTables = append(foundVolatileTables, table)
			seenVolatile[table] = true
		case slices.Contains(cacheableOwnedTables, table):
			ownedArms = append(ownedArms, arm)
			ownedTables = append(ownedTables, table)
		default:
			return Queries{}, fmt.Errorf("row count cache: unclassified oracle arm %q; assign explicitly to cacheableOwnedTables, volatileTables, or doomed content tables", table)
		}
	}

	for _, want := range doomedFileTables {
		if !seenFiles[want] {
			return Queries{}, fmt.Errorf("row count cache: full query missing doomed_files arm %q", want)
		}
	}
	for _, want := range doomedEntityTables {
		if !seenEntities[want] {
			return Queries{}, fmt.Errorf("row count cache: full query missing doomed_entities arm %q", want)
		}
	}
	for _, want := range volatileTables {
		if !seenVolatile[want] {
			return Queries{}, fmt.Errorf("row count cache: full query missing volatile arm %q", want)
		}
	}
	if len(ownedTables) == 0 {
		return Queries{}, fmt.Errorf("row count cache: derived 0 cacheable owned arms")
	}

	wantArms := strings.Count(fullRowCountsQuery, " AS table_name")
	gotArms := len(ownedTables) + len(foundVolatileTables) + len(seenFiles) + len(seenEntities)
	if gotArms != wantArms {
		return Queries{}, fmt.Errorf(
			"row count cache: classified %d arms (%d owned + %d volatile + %d file + %d entity), want %d",
			gotArms, len(ownedTables), len(foundVolatileTables), len(seenFiles), len(seenEntities), wantArms,
		)
	}

	ownedQuery := "-- retention: row count cache owned arms\n" + baseCTE + "\n" + strings.Join(ownedArms, "\nUNION ALL\n") + "\n"
	volatileQuery := "-- retention: row count cache volatile arms\n" + baseCTE + "\n" + strings.Join(volatileArms, "\nUNION ALL\n") + "\n"
	ownedSet := make(map[string]struct{}, len(ownedTables))
	for _, tbl := range ownedTables {
		ownedSet[tbl] = struct{}{}
	}

	return Queries{
		FullQuery:           fullRowCountsQuery,
		OwnedQuery:          ownedQuery,
		VolatileQuery:       volatileQuery,
		DoomedFilesQuery:    "-- retention: row count cache doomed files\n" + baseCTE + filesCTEs + "\n" + strings.Join(fileArms, "\nUNION ALL\n") + "\n",
		DoomedEntitiesQuery: "-- retention: row count cache doomed entities\n" + baseCTE + entitiesCTEs + "\n" + strings.Join(entityArms, "\nUNION ALL\n") + "\n",
		OwnedTables:         ownedTables,
		VolatileTables:      foundVolatileTables,
		SchemaVersion:       schemaVersionFingerprint(ownedQuery),
		ownedTableSet:       ownedSet,
	}, nil
}

// schemaVersionFingerprint computes a deterministic positive int64 >= 2 from
// ownedQuery. Values 0 (incomplete) and 1 (legacy unversioned sentinel) are
// reserved so legacy rows always miss and recompute.
func schemaVersionFingerprint(ownedQuery string) int64 {
	sum := sha256.Sum256([]byte(ownedQuery))
	v := int64(binary.BigEndian.Uint64(sum[:8]) & 0x7fffffffffffffff)
	if v <= 1 {
		v += 2
	}
	return v
}

// IsOwnedTable reports whether table belongs to the cacheable closed-mutator
// OwnedTables set of q.
func (q Queries) IsOwnedTable(table string) bool {
	_, ok := q.ownedTableSet[table]
	return ok
}

// IsContentTable reports whether table is one of the five batch-dependent
// content-attribution tables that are never cached per generation.
func IsContentTable(table string) bool {
	return slices.Contains(doomedFileTables, table) || slices.Contains(doomedEntityTables, table)
}

// IsVolatileTable reports whether table is one of the externally-mutated tables
// that are always queried live in Queries.VolatileQuery and never cached.
func IsVolatileTable(table string) bool {
	return slices.Contains(volatileTables, table)
}

// ContentTables returns the five batch-dependent content-attribution table names.
func ContentTables() []string {
	out := make([]string, 0, len(doomedFileTables)+len(doomedEntityTables))
	out = append(out, doomedFileTables...)
	out = append(out, doomedEntityTables...)
	return out
}

// VolatileTables returns a copy of the externally-mutated table names queried
// live on every CountRows call.
func VolatileTables() []string {
	return slices.Clone(volatileTables)
}
