// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"slices"
	"strings"
	"testing"
)

func TestOrderAckProofSeededTables(t *testing.T) {
	t.Parallel()

	t.Run("parents precede children with alphabetical tie-breaking", func(t *testing.T) {
		t.Parallel()
		tables := []string{
			"fact_work_items",
			"scope_generations",
			"ingestion_scopes",
			"graph_projection_phase_state",
			"content_substring_index_state",
		}
		edges := []ackProofFKEdge{
			{child: "scope_generations", parent: "ingestion_scopes"},
			{child: "fact_work_items", parent: "ingestion_scopes"},
			{child: "fact_work_items", parent: "scope_generations"},
			{child: "graph_projection_phase_state", parent: "ingestion_scopes"},
			{child: "graph_projection_phase_state", parent: "scope_generations"},
			// Duplicate and self edges must not break ordering or double-count in-degree.
			{child: "scope_generations", parent: "ingestion_scopes"},
			{child: "ingestion_scopes", parent: "ingestion_scopes"},
			// Edge to an unseeded table is ignored.
			{child: "fact_work_items", parent: "unseeded_table"},
		}
		got, err := orderAckProofSeededTables(tables, edges)
		if err != nil {
			t.Fatalf("orderAckProofSeededTables: %v", err)
		}
		want := []string{
			"content_substring_index_state",
			"ingestion_scopes",
			"scope_generations",
			"fact_work_items",
			"graph_projection_phase_state",
		}
		if !slices.Equal(got, want) {
			t.Fatalf("order = %v, want %v", got, want)
		}
	})

	t.Run("detects foreign-key cycle loudly", func(t *testing.T) {
		t.Parallel()
		tables := []string{"a", "b", "c"}
		edges := []ackProofFKEdge{
			{child: "a", parent: "b"},
			{child: "b", parent: "a"},
		}
		_, err := orderAckProofSeededTables(tables, edges)
		if err == nil || !strings.Contains(err.Error(), "cycle") {
			t.Fatalf("cycle error = %v, want FK cycle error", err)
		}
	})
}

func TestBuildAckProofSeedRestoreSQL(t *testing.T) {
	t.Parallel()

	regular := buildAckProofSeedRestoreSQL("work_s", "base_s", ackProofSeededTable{
		name:    "ingestion_scopes",
		columns: []string{"scope_id", "status"},
	})
	wantRegular := `INSERT INTO "work_s"."ingestion_scopes" ("scope_id", "status") SELECT "scope_id", "status" FROM "base_s"."ingestion_scopes"`
	if regular != wantRegular {
		t.Fatalf("regular SQL =\n%s\nwant:\n%s", regular, wantRegular)
	}

	identity := buildAckProofSeedRestoreSQL("work_s", "base_s", ackProofSeededTable{
		name:              "seq_tbl",
		columns:           []string{"id", "label"},
		hasAlwaysIdentity: true,
	})
	wantIdentity := `INSERT INTO "work_s"."seq_tbl" ("id", "label") OVERRIDING SYSTEM VALUE SELECT "id", "label" FROM "base_s"."seq_tbl"`
	if identity != wantIdentity {
		t.Fatalf("identity SQL =\n%s\nwant:\n%s", identity, wantIdentity)
	}
}

func TestAckProofSchemaCacheSlotCheckoutReleaseAndEviction(t *testing.T) {
	t.Parallel()

	cache := &ackProofSchemaCache{slots: map[string][]*ackProofSchemaSlot{}}
	key := ackProofSchemaCacheKey("postgres://example/test", ackProofSchemaVariantFull)

	if got := cache.checkoutIdleSlot(key); got != nil {
		t.Fatalf("empty cache returned %+v, want nil", got)
	}

	slot0 := &ackProofSchemaSlot{workSchema: "work_0", baselineSchema: "base_0"}
	cache.registerCheckedOutSlot(key, slot0)
	if !slot0.inUse {
		t.Fatal("registered slot must start checked out")
	}
	// Concurrent caller while slot0 is in use gets nil (triggers a second slot instead of deadlocking).
	if got := cache.checkoutIdleSlot(key); got != nil {
		t.Fatalf("busy cache returned %+v, want nil", got)
	}

	cache.releaseSlot(slot0)
	if got := cache.checkoutIdleSlot(key); got != slot0 {
		t.Fatalf("released slot not reused: got %+v, want %+v", got, slot0)
	}

	// Evicting a poisoned slot removes it so later callers never reuse it.
	cache.evictAndDropSlot(key, slot0)
	if got := cache.checkoutIdleSlot(key); got != nil {
		t.Fatalf("evicted slot still returned: %+v", got)
	}
	if len(cache.slots) != 0 {
		t.Fatalf("cache keys after eviction = %d, want 0", len(cache.slots))
	}
}
