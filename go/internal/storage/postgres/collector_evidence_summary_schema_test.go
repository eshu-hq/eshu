// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/coordination"
)

// TestBootstrapDefinitionsIncludeCollectorEvidenceSummary pins the #3466
// collector-readiness evidence summary table into the bootstrap schema. The
// readiness read joins this materialized table instead of scanning fact_records,
// so it must exist in fresh and bootstrapped data planes. If a later edit drops
// the grain primary key or the NOT NULL aggregate columns, the exact-count wire
// contract and the resweep upsert regress.
func TestBootstrapDefinitionsIncludeCollectorEvidenceSummary(t *testing.T) {
	t.Parallel()

	var def Definition
	for _, d := range BootstrapDefinitions() {
		if d.Name == "collector_evidence_summary" {
			def = d
			break
		}
	}
	if def.Name == "" {
		t.Fatal("collector_evidence_summary definition missing")
	}
	if def.Path != "go/internal/storage/postgres/migrations/036_collector_evidence_summary.sql" {
		t.Fatalf("unexpected Path %q", def.Path)
	}
	for _, want := range []string{
		"CREATE TABLE IF NOT EXISTS collector_evidence_summary",
		"source_system     TEXT NOT NULL DEFAULT ''",
		"observation_count BIGINT NOT NULL",
		"materialized_at   TIMESTAMPTZ NOT NULL",
		"PRIMARY KEY (scope_id, generation_id, evidence_source, source_system)",
		"CREATE INDEX IF NOT EXISTS collector_evidence_summary_scope_gen_idx",
	} {
		if !strings.Contains(def.SQL, want) {
			t.Fatalf("collector evidence summary schema SQL missing %q:\n%s", want, def.SQL)
		}
	}
}

// TestBootstrapDefinitionsIncludeCollectorEvidenceInstanceColumn pins the
// #10601 leg1 summary-read migration 296: the resweep-maintained
// collector_instance_id column is NOT NULL with the empty-string sentinel
// default, so
// pre-resweep rows and scopes with no non-blank work item keep the read
// shape-identical. The grain primary key is unchanged: an instance change on
// an unchanged scope upserts in place.
func TestBootstrapDefinitionsIncludeCollectorEvidenceInstanceColumn(t *testing.T) {
	t.Parallel()

	var def Definition
	for _, d := range BootstrapDefinitions() {
		if d.Name == "collector_evidence_summary_instance_id" {
			def = d
			break
		}
	}
	if def.Name == "" {
		t.Fatal("collector_evidence_summary_instance_id definition missing")
	}
	if def.Path != "go/internal/storage/postgres/migrations/296_collector_evidence_summary_instance_id.sql" {
		t.Fatalf("unexpected Path %q", def.Path)
	}
	for _, want := range []string{
		"ALTER TABLE collector_evidence_summary",
		"ADD COLUMN IF NOT EXISTS collector_instance_id TEXT NOT NULL DEFAULT ''",
	} {
		if !strings.Contains(def.SQL, want) {
			t.Fatalf("collector evidence instance schema SQL missing %q:\n%s", want, def.SQL)
		}
	}
}

func TestBootstrapDefinitionsIncludeCollectorEvidenceSummaryBloatAndIndexMigrations(t *testing.T) {
	t.Parallel()

	byName := make(map[string]Definition)
	for _, d := range BootstrapDefinitions() {
		byName[d.Name] = d
	}

	mat, ok := byName["collector_evidence_summary_materialization"]
	if !ok {
		t.Fatal("collector_evidence_summary_materialization definition missing")
	}
	if mat.Path != "go/internal/storage/postgres/migrations/519_collector_evidence_summary_materialization.sql" {
		t.Fatalf("unexpected materialization Path %q", mat.Path)
	}
	for _, want := range []string{
		"CREATE TABLE IF NOT EXISTS collector_evidence_summary_materialization",
		"singleton SMALLINT PRIMARY KEY DEFAULT 1 CHECK (singleton = 1)",
		"materialized_at TIMESTAMPTZ NOT NULL",
		"WITH (fillfactor = 50)",
	} {
		if !strings.Contains(mat.SQL, want) {
			t.Fatalf("migration 519 missing %q:\n%s", want, mat.SQL)
		}
	}

	ff, ok := byName["collector_evidence_summary_fillfactor"]
	if !ok {
		t.Fatal("collector_evidence_summary_fillfactor definition missing")
	}
	if ff.Path != "go/internal/storage/postgres/migrations/520_collector_evidence_summary_fillfactor.sql" {
		t.Fatalf("unexpected fillfactor Path %q", ff.Path)
	}
	if !strings.Contains(ff.SQL, "ALTER TABLE collector_evidence_summary SET (fillfactor = 70);") {
		t.Fatalf("migration 520 missing fillfactor ALTER:\n%s", ff.SQL)
	}

	dropIdx, ok := byName["drop_collector_evidence_summary_scope_gen_idx"]
	if !ok {
		t.Fatal("drop_collector_evidence_summary_scope_gen_idx definition missing")
	}
	if dropIdx.Path != "go/internal/storage/postgres/migrations/521_drop_collector_evidence_summary_scope_gen_idx.sql" {
		t.Fatalf("unexpected drop index Path %q", dropIdx.Path)
	}
	if !strings.Contains(dropIdx.SQL, "DROP INDEX CONCURRENTLY IF EXISTS collector_evidence_summary_scope_gen_idx;") {
		t.Fatalf("migration 521 missing DROP INDEX CONCURRENTLY:\n%s", dropIdx.SQL)
	}
	if !coordination.IsSoleConcurrentIndexStatement(dropIdx.SQL) {
		t.Fatalf("migration 521 must be classified as a sole concurrent index statement:\n%s", dropIdx.SQL)
	}
}

// TestBootstrapDefinitionsIncludeCollectorEvidenceFullMaterialization pins
// migration 523 (#12925): the full-resweep watermark is its own singleton
// table, never an ALTER on collector_evidence_summary_materialization, because
// a running resweep holds ROW EXCLUSIVE on that table for its whole statement.
func TestBootstrapDefinitionsIncludeCollectorEvidenceFullMaterialization(t *testing.T) {
	t.Parallel()

	var def Definition
	for _, d := range BootstrapDefinitions() {
		if d.Name == "collector_evidence_summary_full_materialization" {
			def = d
			break
		}
	}
	if def.Name == "" {
		t.Fatal("collector_evidence_summary_full_materialization definition missing")
	}
	if def.Path != "go/internal/storage/postgres/migrations/523_collector_evidence_summary_full_materialization.sql" {
		t.Fatalf("unexpected Path %q", def.Path)
	}
	for _, want := range []string{
		"CREATE TABLE IF NOT EXISTS collector_evidence_summary_full_materialization",
		"singleton SMALLINT PRIMARY KEY DEFAULT 1 CHECK (singleton = 1)",
		"full_materialized_at TIMESTAMPTZ NOT NULL",
		"WITH (fillfactor = 50)",
	} {
		if !strings.Contains(def.SQL, want) {
			t.Fatalf("migration 523 missing %q:\n%s", want, def.SQL)
		}
	}
	for _, line := range strings.Split(def.SQL, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "ALTER ") {
			t.Fatalf("migration 523 must not ALTER an existing table: %q", line)
		}
	}
}
