// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package containerimage

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestListRunningScannerImageFactsPageValidationAndErrors(t *testing.T) {
	t.Parallel()

	t.Run("rejects nil database", func(t *testing.T) {
		t.Parallel()

		_, err := ListRunningScannerImageFactsPage(context.Background(), nil, "", 10)
		if err == nil || !strings.Contains(err.Error(), "require database") {
			t.Fatalf("ListRunningScannerImageFactsPage(nil) error = %v, want require database", err)
		}
	})

	t.Run("rejects out-of-range limits", func(t *testing.T) {
		t.Parallel()

		db := &supportLoaderFakeDB{}
		for _, limit := range []int{-1, 0, maxRunningScannerFactPage + 1} {
			_, err := ListRunningScannerImageFactsPage(context.Background(), db, "", limit)
			if err == nil || !strings.Contains(err.Error(), "limit must be between 1") {
				t.Fatalf("limit=%d error = %v, want limit bounds error", limit, err)
			}
		}
	})

	t.Run("wraps query error", func(t *testing.T) {
		t.Parallel()

		queryErr := errors.New("scanner query boom")
		db := &supportLoaderFakeDB{
			queryResponses: []supportLoaderFakeRows{{queryErr: queryErr}},
		}
		_, err := ListRunningScannerImageFactsPage(context.Background(), db, "", 1)
		if !errors.Is(err, queryErr) {
			t.Fatalf("error = %v, want wrapped %v", err, queryErr)
		}
	})

	t.Run("wraps scan error", func(t *testing.T) {
		t.Parallel()

		scanErr := errors.New("scanner scan boom")
		db := &supportLoaderFakeDB{
			queryResponses: []supportLoaderFakeRows{{
				rows:    [][]any{{"fact-1", "scope-1", "gen-1", "kubernetes_live.pod_template", []byte(`{}`)}},
				scanErr: scanErr,
			}},
		}
		_, err := ListRunningScannerImageFactsPage(context.Background(), db, "", 1)
		if !errors.Is(err, scanErr) {
			t.Fatalf("error = %v, want wrapped %v", err, scanErr)
		}
	})

	t.Run("returns payload decode error", func(t *testing.T) {
		t.Parallel()

		db := &supportLoaderFakeDB{
			queryResponses: []supportLoaderFakeRows{{
				rows: [][]any{{"fact-1", "scope-1", "gen-1", "kubernetes_live.pod_template", []byte(`{not-json`)}},
			}},
		}
		_, err := ListRunningScannerImageFactsPage(context.Background(), db, "", 1)
		if err == nil || !strings.Contains(err.Error(), "decode running scanner image fact") {
			t.Fatalf("error = %v, want decode error", err)
		}
	})

	t.Run("wraps rows iteration error", func(t *testing.T) {
		t.Parallel()

		rowsErr := errors.New("scanner rows err")
		db := &supportLoaderFakeDB{
			queryResponses: []supportLoaderFakeRows{{rowsErr: rowsErr}},
		}
		_, err := ListRunningScannerImageFactsPage(context.Background(), db, "", 1)
		if !errors.Is(err, rowsErr) {
			t.Fatalf("error = %v, want wrapped %v", err, rowsErr)
		}
	})
}

func TestListRunningScannerImageFactsPageDecodesRows(t *testing.T) {
	t.Parallel()

	db := &supportLoaderFakeDB{
		queryResponses: []supportLoaderFakeRows{{
			rows: [][]any{{
				"fact-running-1",
				"scope-running-1",
				"gen-running-1",
				"kubernetes_live.pod_template",
				[]byte(`{"collector_instance_id":"inst-1"}`),
			}},
		}},
	}
	page, err := ListRunningScannerImageFactsPage(context.Background(), db, "", maxRunningScannerFactPage)
	if err != nil {
		t.Fatalf("ListRunningScannerImageFactsPage() error = %v", err)
	}
	if len(page) != 1 || page[0].FactID != "fact-running-1" ||
		page[0].ScopeID != "scope-running-1" ||
		page[0].GenerationID != "gen-running-1" ||
		page[0].FactKind != "kubernetes_live.pod_template" ||
		page[0].Payload["collector_instance_id"] != "inst-1" {
		t.Fatalf("page = %+v, want decoded running scanner fact", page)
	}
}

func TestListRunningScannerImageFactsExcludesDisabledAndPagesLive(t *testing.T) {
	database, ctx := openRunningScannerIntegrationDB(t)
	now := time.Now().UTC()
	for _, row := range []struct {
		id      string
		enabled bool
	}{{"source-enabled", true}, {"source-disabled", false}} {
		if _, err := database.ExecContext(ctx, `INSERT INTO collector_instances
          (instance_id,collector_kind,mode,enabled,claims_enabled,configuration,last_observed_at,created_at,updated_at)
          VALUES ($1,'kubernetes_live','continuous',$2,TRUE,'{}'::jsonb,$3,$3,$3)`, row.id, row.enabled, now); err != nil {
			t.Fatal(err)
		}
		scopeID := "source-scope-" + row.id
		generationID := "source-gen-" + row.id
		if _, err := database.ExecContext(ctx, `INSERT INTO ingestion_scopes
          (scope_id,scope_kind,source_system,source_key,collector_kind,partition_key,observed_at,ingested_at,status,active_generation_id)
          VALUES ($1,'kubernetes','kubernetes_live',$1,'kubernetes_live',$1,$2,$2,'active',$3)`, scopeID, now, generationID); err != nil {
			t.Fatal(err)
		}
		if _, err := database.ExecContext(ctx, `INSERT INTO scope_generations
          (generation_id,scope_id,trigger_kind,observed_at,ingested_at,status)
          VALUES ($1,$2,'snapshot',$3,$3,'active')`, generationID, scopeID, now); err != nil {
			t.Fatal(err)
		}
		if _, err := database.ExecContext(ctx, `INSERT INTO fact_records
          (fact_id,scope_id,generation_id,fact_kind,domain_family,stable_fact_key,source_system,source_fact_key,observed_at,ingested_at,payload)
          VALUES ($1,$2,$3,'kubernetes_live.pod_template',fact_domain_family('kubernetes_live.pod_template'),$1,'kubernetes_live',$1,$4,$4,$5::jsonb)`,
			"fact-"+row.id, scopeID, generationID, now, `{"collector_instance_id":"`+row.id+`","containers":[{"resolved_image_digest":"registry.example.invalid/team/service@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}]}`); err != nil {
			t.Fatal(err)
		}
	}
	page, err := ListRunningScannerImageFactsPage(ctx, liveSQLDB{DB: database}, "", 1)
	if err != nil || len(page) != 1 || page[0].FactID != "fact-source-enabled" {
		t.Fatalf("first page = %+v, %v", page, err)
	}
	page, err = ListRunningScannerImageFactsPage(ctx, liveSQLDB{DB: database}, page[0].FactID, 1)
	if err != nil || len(page) != 0 {
		t.Fatalf("second page = %+v, %v; want empty", page, err)
	}
}
