// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pagerdutyentities

import (
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fenced"
)

func TestGenerationAwareFenceDedup(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 12, 8, 13, 0, 0, 0, time.UTC)
	entity := func(gen string, token int64, observed time.Time, name string) Entity {
		return Entity{
			EntityKind: "service", EntityID: "e-1", GenerationID: gen,
			FencingToken: token, ObservedAt: observed, Name: name,
		}
	}
	incident := func(gen string, token int64, observed time.Time, title string) Incident {
		return Incident{
			Provider: "pagerduty", IncidentID: "i-1", GenerationID: gen,
			FencingToken: token, ObservedAt: observed, Title: title,
		}
	}
	cases := []struct {
		name string
		in   []Entity
		want string
	}{
		{"newer generation beats retried older", []Entity{
			entity("gen-1", 2, t0, "old"), entity("gen-2", 1, t0.Add(time.Minute), "new"),
		}, "new"},
		{"late retry of older does not regress newer", []Entity{
			entity("gen-2", 1, t0.Add(time.Minute), "new"), entity("gen-1", 3, t0, "old"),
		}, "new"},
		{"same generation retry beats stale lease under skew", []Entity{
			entity("gen-1", 1, t0, "stale"), entity("gen-1", 2, t0.Add(-time.Second), "retry"),
		}, "retry"},
		{"identical replay converges", []Entity{
			entity("gen-1", 1, t0, "same"), entity("gen-1", 1, t0, "same"),
		}, "same"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			out, err := normalizeEntities(tc.in, "gen-2")
			if err != nil {
				t.Fatalf("normalizeEntities: %v", err)
			}
			if len(out) != 1 || out[0].Name != tc.want {
				t.Fatalf("entity dedup winner = %+v, want name %q", out, tc.want)
			}
		})
	}
	incOut, err := normalizeIncidents([]Incident{
		incident("gen-1", 2, t0, "old"), incident("gen-2", 1, t0.Add(time.Minute), "new"),
	}, "gen-2")
	if err != nil {
		t.Fatalf("normalizeIncidents: %v", err)
	}
	if len(incOut) != 1 || incOut[0].Title != "new" {
		t.Fatalf("incident dedup winner = %+v, want title %q", incOut, "new")
	}
}

func TestGenerationAwareFenceSQLShape(t *testing.T) {
	t.Parallel()
	for table, sql := range map[string]string{
		"pagerduty_entities_current": upsertEntitiesSQL,
		"incidents_current":          upsertIncidentsSQL,
	} {
		want := fenced.WinsSQL(table+".generation_id", table+".fencing_token", table+".observed_at",
			"EXCLUDED.generation_id", "EXCLUDED.fencing_token", "EXCLUDED.observed_at", true)
		if !strings.Contains(sql, want) {
			t.Fatalf("%s upsert SQL lacks generation-aware fence:\n%s", table, sql)
		}
	}
	deleteWant := fenced.WinsSQL("t.generation_id", "t.fencing_token", "t.observed_at",
		"d.generation_id", "d.fencing_token_raw::bigint", "d.observed_at_raw::timestamptz", true)
	if !strings.Contains(deleteEntityTombstonesSQL, deleteWant) ||
		!strings.Contains(deleteEntityTombstonesSQL, "AS d(entity_kind, entity_id, generation_id, fencing_token_raw, observed_at_raw)") {
		t.Fatalf("entity tombstone SQL lacks generation-aware fence:\n%s", deleteEntityTombstonesSQL)
	}
	if !strings.Contains(deleteIncidentTombstonesSQL, deleteWant) ||
		!strings.Contains(deleteIncidentTombstonesSQL, "AS d(provider, incident_id, generation_id, fencing_token_raw, observed_at_raw)") {
		t.Fatalf("incident tombstone SQL lacks generation-aware fence:\n%s", deleteIncidentTombstonesSQL)
	}
	pruneWant := fenced.WinsSQL("t.generation_id", "t.fencing_token", "t.observed_at", "$4", "$5", "$6", false)
	if !strings.Contains(pruneAbsentEntitiesSQL, pruneWant) {
		t.Fatalf("entity prune SQL lacks generation-aware fence:\n%s", pruneAbsentEntitiesSQL)
	}
	if !strings.Contains(pruneAbsentIncidentsSQL, pruneWant) {
		t.Fatalf("incident prune SQL lacks generation-aware fence:\n%s", pruneAbsentIncidentsSQL)
	}
}
