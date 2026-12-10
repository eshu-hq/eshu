// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/reducer/crossscope"
)

func TestBootstrapDefinitionsIncludeCrossScopeCompletionQueue(t *testing.T) {
	t.Parallel()

	var def Definition
	for _, candidate := range BootstrapDefinitions() {
		if candidate.Name == "cross_scope_completion_queue" {
			def = candidate
			break
		}
	}
	if def.Name == "" {
		t.Fatal("cross_scope_completion_queue definition missing")
	}
	for _, want := range []string{
		"CREATE TABLE IF NOT EXISTS cross_scope_completion_events",
		"producer_item_count BIGINT NOT NULL",
		"claim_epoch BIGINT NOT NULL DEFAULT 0",
		"cross_scope_completion_events_pending_idx",
		"cross_scope_completion_events_queued_domain_uniq",
		"cross_scope_completion_events_live_domain_uniq",
		"ADD COLUMN cross_scope_replay_required",
		"ADD COLUMN cross_scope_completion_ack_epoch",
		"BEFORE UPDATE OF status ON fact_work_items",
		"AFTER UPDATE OF status ON fact_work_items",
		"FOR EACH ROW",
		"OLD.cross_scope_completion_ack_epoch = NEW.cross_scope_completion_ack_epoch",
		"cross_scope_completion_events.created_at + INTERVAL '2 seconds'",
		"CHECK (producer_item_count > 0)",
		"cross_scope_completion_events_lease_shape_check",
	} {
		if !strings.Contains(def.SQL, want) {
			t.Fatalf("cross-scope completion schema SQL missing %q:\n%s", want, def.SQL)
		}
	}

	var indexDef Definition
	for _, candidate := range BootstrapDefinitions() {
		if candidate.Name == "fact_work_items_cross_scope_source_v5_idx" {
			indexDef = candidate
			break
		}
	}
	if indexDef.Name == "" {
		t.Fatal("fact_work_items_cross_scope_source_v5_idx definition missing")
	}
	if !strings.Contains(indexDef.SQL, "CREATE INDEX CONCURRENTLY IF NOT EXISTS") {
		t.Fatalf("populated fact_work_items index must build concurrently:\n%s", indexDef.SQL)
	}
	if strings.Contains(def.SQL, "fact_work_items_cross_scope_source_idx") {
		t.Fatal("concurrent fact_work_items index cannot share migration 093's multi-statement transaction")
	}
	for _, forbidden := range []string{
		"producer_work_item_ids",
		"processed_at",
		"fanout_token",
		"cross_scope_completion_event_token",
	} {
		if strings.Contains(def.SQL, forbidden) {
			t.Fatalf("bounded queue schema retains terminal/audit field %q:\n%s", forbidden, def.SQL)
		}
	}
	if strings.Contains(
		def.SQL,
		"CHECK (status IN ('pending', 'claimed', 'running', 'retrying', 'succeeded'))",
	) {
		t.Fatalf("completion events must not retain succeeded rows:\n%s", def.SQL)
	}

	seedSQL := MigrationSQL("cross_scope_completion_upgrade_seed")
	for _, want := range []string{
		"cross_scope_completion_upgrade_095",
		"container_image_identity",
		"ci_cd_run_correlation",
		"cross_scope_completion_upgrade_markers",
		"cross_scope_replay_required = source.status IN ('claimed', 'running')",
		"WHEN source.status = 'succeeded' THEN 'pending'",
	} {
		if !strings.Contains(seedSQL, want) {
			t.Fatalf("quiet-upgrade seed missing %q:\n%s", want, seedSQL)
		}
	}

	provenanceSeedSQL := MigrationSQL("provenance_edge_identity_upgrade_seed")
	for _, want := range []string{
		"provenance_edge_identity_upgrade_096",
		"package_source_correlation",
		"container_image_identity",
		"cross_scope_completion_upgrade_markers",
		"cross_scope_replay_required = source.status IN ('claimed', 'running')",
		"ADD COLUMN IF NOT EXISTS provenance_edge_identity_upgrade_required",
		"CREATE OR REPLACE FUNCTION require_provenance_edge_identity_upgrade()",
		"BEFORE INSERT ON fact_work_items",
		"BEFORE UPDATE OF status, domain, stage ON fact_work_items",
		"AND NOT OLD.provenance_edge_identity_upgrade_required",
		"CREATE OR REPLACE FUNCTION enforce_provenance_edge_identity_upgrade()",
		"NEW.status IN ('succeeded', 'failed', 'dead_letter')",
		"provenance_edge_identity_upgrade_required = TRUE",
		"WHEN source.status = 'succeeded' THEN 'pending'",
		"source.status IN ('pending', 'retrying', 'succeeded', 'claimed', 'running')",
		"scope.active_generation_id = source.generation_id",
		"generation.status = 'active'",
	} {
		if !strings.Contains(provenanceSeedSQL, want) {
			t.Fatalf("provenance identity upgrade seed missing %q:\n%s", want, provenanceSeedSQL)
		}
	}
}

func TestCrossScopeCompletionSchemaCoversCatalogDomainsExactly(t *testing.T) {
	t.Parallel()
	producerSet := make(map[string]struct{})
	consumerSet := make(map[string]struct{})
	for _, edge := range crossscope.CompletionEdges() {
		producerSet[string(edge.Producer)] = struct{}{}
		consumerSet[string(edge.Consumer)] = struct{}{}
	}
	quotedSorted := func(set map[string]struct{}) string {
		values := make([]string, 0, len(set))
		for value := range set {
			values = append(values, "'"+value+"'")
		}
		slices.Sort(values)
		return strings.Join(values, ", ")
	}
	// #7002 restored 093 to its originally shipped two-domain CHECK/trigger;
	// 112, 120, and 465 are the guarded upgrade deltas that converge both fresh
	// and existing installs onto the current producer catalog (see
	// migrations/README.md). 465 is the most recent delta, so it is now the
	// migration whose literal CHECK/trigger text must match
	// crossscope.CompletionEdges() exactly. A future producer addition
	// lands in a new guarded migration and moves this assertion to that file.
	queueSQL := MigrationSQL("cloudflare_cross_scope_completion_producers")
	producerList := quotedSorted(producerSet)
	for _, fragment := range []string{
		"CHECK (producer_domain IN (" + producerList + "))",
		"NEW.domain IN (" + producerList + ")",
	} {
		if !strings.Contains(queueSQL, fragment) {
			t.Fatalf("completion producer catalog drift: migration missing %q", fragment)
		}
	}
	indexSQL := MigrationSQL("fact_work_items_cross_scope_source_v5_idx")
	consumerList := quotedSorted(consumerSet)
	if fragment := "domain IN (" + consumerList + ")"; !strings.Contains(indexSQL, fragment) {
		t.Fatalf("completion consumer catalog drift: index missing %q", fragment)
	}

	targetingSQL := MigrationSQL("cross_scope_completion_semantic_targeting")
	for _, want := range []string{
		"ADD COLUMN IF NOT EXISTS last_semantic_hash BYTEA NULL",
		"ADD COLUMN IF NOT EXISTS changed_digests TEXT[] NOT NULL DEFAULT '{}'",
		"ADD COLUMN IF NOT EXISTS changed_image_refs TEXT[] NOT NULL DEFAULT '{}'",
		"ADD COLUMN IF NOT EXISTS changed_repository_ids TEXT[] NOT NULL DEFAULT '{}'",
		"ADD COLUMN IF NOT EXISTS changed_keys_unbounded BOOLEAN NOT NULL DEFAULT TRUE",
		"ADD COLUMN IF NOT EXISTS targeting_merge_epoch BIGINT NOT NULL DEFAULT 0",
		"ADD COLUMN IF NOT EXISTS cross_scope_interest_unbounded BOOLEAN NOT NULL DEFAULT TRUE",
		"ADD COLUMN IF NOT EXISTS cross_scope_producer_relevant BOOLEAN NOT NULL DEFAULT TRUE",
		"ADD COLUMN IF NOT EXISTS interested_digests TEXT[] NOT NULL DEFAULT '{}'",
		"ADD COLUMN IF NOT EXISTS interested_image_refs TEXT[] NOT NULL DEFAULT '{}'",
		"ADD COLUMN IF NOT EXISTS interested_repository_ids TEXT[] NOT NULL DEFAULT '{}'",
		"ADD COLUMN IF NOT EXISTS cross_scope_interest_ack_epoch BIGINT NOT NULL DEFAULT 0",
		"CREATE OR REPLACE FUNCTION enqueue_cross_scope_completion_event()",
		"CREATE OR REPLACE FUNCTION enforce_cross_scope_completion_unbounded_on_legacy_merge()",
		"CREATE OR REPLACE FUNCTION enforce_cross_scope_interest_unbounded_on_legacy_ack()",
	} {
		if !strings.Contains(targetingSQL, want) {
			t.Fatalf("migration 382 semantic targeting SQL missing %q:\n%s", want, targetingSQL)
		}
	}
}
