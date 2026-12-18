// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coreserve_test

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/eshu-hq/eshu/go/coreserve"
)

// TestCodeFlowConsumerLive mounts the cfg-summary seam over its own
// least-privilege role and reads through NewCodeFlowReader over the read-only
// reader role, both built from the exported surface only. The full-manifest
// role serves ListCodeFlow over one seeded parser dataflow fact, a role
// missing one manifest column fails the same read, and a write through the
// reader pool is refused with 42501. The same role also serves the trio
// mounts (pdg-summary, reaching-def, taint-path): the read is
// kind-parameterized over the same tables and columns, so the manifest
// must not widen for them.
//
// It needs a database already bootstrapped by core at the pinned parent
// commit and the disposable opt-in; see openLiveConsumer.
func TestCodeFlowConsumerLive(t *testing.T) {
	c := openLiveConsumer(t)
	grants := coreserve.CodeFlowReadGrants()
	pool := c.rolePool(t, grants)
	store := coreserve.NewCodeFlowReader(pool)
	if store == nil {
		t.Fatal("NewCodeFlowReader(role pool) = nil; want a store")
	}
	mux := http.NewServeMux()
	if err := coreserve.MountCodeFlowCfgSummary(mux, coreserve.CodeFlowCfgSummaryDeps{CodeFlow: store}); err != nil {
		t.Fatalf("mount code-flow: %v", err)
	}
	for _, tc := range codeFlowTrioMounts {
		if err := tc.mount(mux, coreserve.CodeFlowDeps{CodeFlow: store}); err != nil {
			t.Fatalf("mount %s: %v", tc.name, err)
		}
	}

	prefix := "coreserve-" + randomSuffix(t)
	fact, repo, fname := seedCodeFlow(t, c, prefix)
	body := fmt.Sprintf(`{"repo_id":%q,"language":"go","symbol":%q,"limit":5}`, repo, fname)
	code, resp := postCodeFlowLive(t, mux, body)
	if code != http.StatusOK {
		t.Fatalf("cfg-summary = %d %s; want 200", code, resp)
	}
	if !strings.Contains(resp, `"function_name":`+strconvQuote(fname)) {
		t.Errorf("cfg-summary body = %s; want the seeded function %q", resp, fname)
	}
	if !strings.Contains(resp, `"repo_id":`+strconvQuote(repo)) {
		t.Errorf("cfg-summary body = %s; want the seeded repo %q", resp, repo)
	}

	// The trio routes serve under the same role and manifest.
	// pdg-summary and reaching-def read the same seeded dataflow fact
	// kind as cfg-summary, so the seeded function must appear;
	// taint-path reads the seeded taint evidence fact, so its
	// evidence handle must appear.
	taintFact := seedCodeFlowTaint(t, c, prefix, repo, fname)
	for _, tc := range codeFlowTrioMounts {
		code, resp := postCodeFlowRoute(t, mux, tc.path, body)
		if code != http.StatusOK {
			t.Errorf("%s = %d %s; want 200 under the cfg-summary role", tc.name, code, resp)
			continue
		}
		if strings.Contains(resp, "code-flow read failed") {
			t.Errorf("%s body = %s; the shared manifest must serve the trio read", tc.name, resp)
		}
		if tc.name == "taint-path" {
			wantHandle := `"evidence_handle":` + strconvQuote("fact://code_taint_evidence/"+taintFact)
			if !strings.Contains(resp, wantHandle) {
				t.Errorf("taint-path body = %s; want the seeded evidence handle %s", resp, wantHandle)
			}
			continue
		}
		if !strings.Contains(resp, `"function_name":`+strconvQuote(fname)) {
			t.Errorf("%s body = %s; want the seeded function %q", tc.name, resp, fname)
		}
	}

	for _, droppedCol := range []string{"payload", "domain_family"} {
		narrow := dropGrantColumn(t, grants, "fact_records", droppedCol)
		narrowPool := c.rolePool(t, narrow)
		narrowMux := http.NewServeMux()
		if err := coreserve.MountCodeFlowCfgSummary(narrowMux, coreserve.CodeFlowCfgSummaryDeps{CodeFlow: coreserve.NewCodeFlowReader(narrowPool)}); err != nil {
			t.Fatalf("mount code-flow over the narrowed role without %s: %v", droppedCol, err)
		}
		if code, resp := postCodeFlowLive(t, narrowMux, body); code != http.StatusInternalServerError {
			t.Fatalf("cfg-summary without the %s column = %d %s; want 500", droppedCol, code, resp)
		} else if !strings.Contains(resp, "code-flow read failed") {
			t.Errorf("cfg-summary without the %s column = %s; want the fixed %q", droppedCol, resp, "code-flow read failed")
		}

		// The same narrowed role must fail every trio route: both payload and
		// domain_family are load-bearing for the kind-parameterized read itself,
		// not only for the cfg kind.
		for _, tc := range codeFlowTrioMounts {
			if err := tc.mount(narrowMux, coreserve.CodeFlowDeps{CodeFlow: coreserve.NewCodeFlowReader(narrowPool)}); err != nil {
				t.Fatalf("mount %s over the narrowed role without %s: %v", tc.name, droppedCol, err)
			}
		}
		for _, tc := range codeFlowTrioMounts {
			code, resp := postCodeFlowRoute(t, narrowMux, tc.path, body)
			if code != http.StatusInternalServerError {
				t.Errorf("%s without the %s column = %d %s; want 500", tc.name, droppedCol, code, resp)
				continue
			}
			if !strings.Contains(resp, "code-flow read failed") {
				t.Errorf("%s without the %s column = %s; want the fixed %q", tc.name, droppedCol, resp, "code-flow read failed")
			}
		}
	}

	_, err := pool.ExecContext(c.ctx, `UPDATE fact_records SET is_tombstone = TRUE WHERE fact_id = $1`, fact)
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "42501" {
		t.Fatalf("write through the reader pool = %v; want SQLSTATE 42501", err)
	}
}

// strconvQuote quotes s as a JSON string. The seeds use hex and dashes only,
// so a quoted Go string is a valid JSON string here.
func strconvQuote(s string) string {
	return `"` + s + `"`
}

// postCodeFlowLive posts body to the cfg-summary route with no auth context,
// mirroring the parent seam test: the route carries no guard.
func postCodeFlowLive(t *testing.T, mux http.Handler, body string) (int, string) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/v0/code/flow/cfg-summary", strings.NewReader(body))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec.Code, rec.Body.String()
}

// seedCodeFlow plants one repository scope with one active generation and one
// active parser dataflow fact for repo, and returns the fact, repo, and
// function ids. The repo id carries the canonical repo- prefix, so the
// route's repository selector resolves it without a graph or content
// backend, exactly like the parent seam test's repo-1.
func seedCodeFlow(t *testing.T, c *liveConsumer, prefix string) (fact, repo, fname string) {
	t.Helper()
	scope, generation := prefix+"-scope", prefix+"-gen"
	fact, repo, fname = prefix+"-fact", "repo-"+strings.TrimPrefix(prefix, "coreserve-"), prefix+"-handle"
	now := time.Now().UTC()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := c.admin.ExecContext(c.ctx, query, args...); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	exec(`INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind,
    partition_key, observed_at, ingested_at, status, payload)
VALUES ($1, 'repository', 'git', $2, 'git', $2, $3, $3, 'active', '{}'::jsonb)`, scope, prefix+"-key", now)
	exec(`INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, payload)
VALUES ($1, $2, 'test', $3, $3, 'active', '{}'::jsonb)`, generation, scope, now)
	exec(`UPDATE ingestion_scopes SET active_generation_id = $2 WHERE scope_id = $1`, scope, generation)
	payload := fmt.Sprintf(`{"repo_id":%q,"relative_path":"main.go","function_name":%q,"language":"go"}`, repo, fname)
	exec(`INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key,
    source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
VALUES ($1, $2, $3, 'code_dataflow_function', 'code', $4, 'git', 'seed', $5, $5, FALSE, $6::jsonb)`,
		fact, scope, generation, prefix+"-key", now.Add(-5*time.Minute), payload)
	return fact, repo, fname
}

// seedCodeFlowTaint plants one taint evidence fact in the scope and
// generation seedCodeFlow created for prefix, so the live test proves
// the taint-path route serves a seeded path under the shared role
// instead of only a zero-row 200. It returns the planted fact id; the
// served evidence handle is fact://code_taint_evidence/<id>.
func seedCodeFlowTaint(t *testing.T, c *liveConsumer, prefix, repo, fname string) string {
	t.Helper()
	taintFact := prefix + "-taint-fact"
	now := time.Now().UTC()
	payload := fmt.Sprintf(`{"repo_id":%q,"relative_path":"main.go","function_name":%q,"language":"go","source_kind":"request","sink_kind":"query","source_line":3,"sink_line":7}`, repo, fname)
	if _, err := c.admin.ExecContext(c.ctx, `INSERT INTO fact_records (fact_id, scope_id, generation_id, fact_kind, domain_family, stable_fact_key,
    source_system, source_fact_key, observed_at, ingested_at, is_tombstone, payload)
VALUES ($1, $2, $3, 'code_taint_evidence', 'code', $4, 'git', 'seed', $5, $5, FALSE, $6::jsonb)`,
		taintFact, prefix+"-scope", prefix+"-gen", prefix+"-taint-key", now.Add(-4*time.Minute), payload); err != nil {
		t.Fatalf("seed taint: %v", err)
	}
	return taintFact
}

// dropGrantColumn returns a copy of grants with column removed from the table
// row, so the live test proves that column is necessary.
func dropGrantColumn(t *testing.T, grants []coreserve.AdminMutationGrant, table, column string) []coreserve.AdminMutationGrant {
	t.Helper()
	out := make([]coreserve.AdminMutationGrant, 0, len(grants))
	dropped := false
	for _, g := range grants {
		if g.Kind == coreserve.AdminMutationObjectTable && g.Table == table {
			kept := make([]string, 0, len(g.Columns))
			for _, col := range g.Columns {
				if col != column {
					kept = append(kept, col)
				} else {
					dropped = true
				}
			}
			g.Columns = kept
		}
		out = append(out, g)
	}
	if !dropped {
		t.Fatalf("column %s on %s not found in the manifest", column, table)
	}
	return out
}
