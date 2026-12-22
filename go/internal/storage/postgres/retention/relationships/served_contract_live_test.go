// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationshipretention_test

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #10823 disposable PostgreSQL 18 served-contract and reopen-fingerprint proof: the real evidence drilldown handler over the real ContentReader read model answers 200 for the resolved_id of a retained generation and, after a sweep that deletes the swept generation's evidence, candidate, resolved_relationships and generation rows, answers the existing 404 (relationship evidence not found) byte for byte what an id that never existed answers; and backfill.ResolvedInputFingerprintSQL stays byte-equal before and after a populated relationshipretention.Sweep deleting orphan resolved rows while active rows touching the same repositories stay untouched
//eshu:readiness:env ESHU_POSTGRES_DISPOSABLE ESHU_POSTGRES_DSN

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	relationshipretention "github.com/eshu-hq/eshu/go/internal/storage/postgres/retention/relationships"
)

// getEvidence calls the real relationship evidence drilldown, the route a graph
// edge's resolved_id is followed through, on the real read model.
func (f *liveFixture) getEvidence(t *testing.T, resolvedID string) *httptest.ResponseRecorder {
	t.Helper()
	mux := http.NewServeMux()
	(&query.EvidenceHandler{Content: query.NewContentReader(f.db)}).Mount(mux)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequestWithContext(f.ctx, http.MethodGet, "/api/v0/evidence/relationships/"+resolvedID, nil))
	return rec
}

// TestSweptResolvedIDAnswersTheExistingNotFoundLive pins the served contract the
// docs state: after the sweep removes a generation and its resolved_relationships
// rows, a resolved_id that belonged to it answers the existing 404, byte for
// byte what an id that never existed answers, with no new status, while the
// retained generation's resolved rows stay and answer 200.
func TestSweptResolvedIDAnswersTheExistingNotFoundLive(t *testing.T) {
	f := openLiveFixture(t)
	f.scope(t, "served-scope")
	f.scopeGeneration(t, "served-scope", "served-kept", "active")
	f.pointer(t, "served-scope", "served-kept")
	f.generation(t, "served-scope", "served-kept", "active")
	f.generation(t, "served-scope", "served-swept", "superseded")
	for _, generationID := range []string{"served-kept", "served-swept"} {
		f.evidence(t, generationID, 2)
		f.candidates(t, generationID, 1)
		f.resolved(t, generationID, 2)
	}

	for _, resolvedID := range []string{"served-kept-res-1", "served-swept-res-1", "served-swept-res-2"} {
		rec := f.getEvidence(t, resolvedID)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), resolvedID) {
			t.Fatalf("before the sweep GET %s = %d %s, want 200 with the row", resolvedID, rec.Code, rec.Body.String())
		}
	}

	result := f.sweep(t)
	if result.GenerationsSwept != 1 || result.RowsSwept[relationshipretention.ResolvedTable] != 2 {
		t.Fatalf("swept %d generations, rows %v, want only served-swept with 2 resolved rows deleted",
			result.GenerationsSwept, result.RowsSwept)
	}

	if rec := f.getEvidence(t, "served-kept-res-1"); rec.Code != http.StatusOK {
		t.Fatalf("after the sweep the retained generation's resolved_id answered %d %s, want 200", rec.Code, rec.Body.String())
	}
	unknown := f.getEvidence(t, "served-never-existed")
	if unknown.Code != http.StatusNotFound || !strings.Contains(unknown.Body.String(), "relationship evidence not found") {
		t.Fatalf("GET of an id that never existed = %d %s, want the 404 \"relationship evidence not found\"", unknown.Code, unknown.Body.String())
	}
	for _, resolvedID := range []string{"served-swept-res-1", "served-swept-res-2"} {
		rec := f.getEvidence(t, resolvedID)
		if rec.Code != unknown.Code || rec.Body.String() != unknown.Body.String() {
			t.Errorf("after the sweep GET %s = %d %s, want exactly what an id that never existed answers: %d %s",
				resolvedID, rec.Code, rec.Body.String(), unknown.Code, unknown.Body.String())
		}
	}
	if got, want := f.of(t, "served-swept"), (counts{0, 0, 0, 0}); got != want {
		t.Errorf("served-swept after the sweep = %+v, want %+v: all four tables swept", got, want)
	}
	if got, want := f.of(t, "served-kept"), (counts{2, 1, 1, 2}); got != want {
		t.Errorf("served-kept after the sweep = %+v, want %+v: retained generation untouched", got, want)
	}
}

// TestSweepLeavesReopenFingerprintByteEqualLive proves that a real populated
// relationshipretention.Sweep deleting orphan resolved_relationships rows
// (superseded-generation and generation-row-less orphans touching the same
// repositories as active rows) leaves backfill.ResolvedInputFingerprintSQL
// byte-identical before and after the sweep.
func TestSweepLeavesReopenFingerprintByteEqualLive(t *testing.T) {
	f := openLiveFixture(t)
	f.scope(t, "fp-scope-active")
	f.scopeGeneration(t, "fp-scope-active", "fp-gen-active", "active")
	f.pointer(t, "fp-scope-active", "fp-gen-active")
	f.generation(t, "fp-scope-active", "fp-gen-active", "active")
	f.evidence(t, "fp-gen-active", 2)
	f.candidates(t, "fp-gen-active", 2)
	f.resolved(t, "fp-gen-active", 3)

	// Orphan with a superseded relationship_generations row, sharing repo-1..repo-3 and repo-t.
	f.scope(t, "fp-scope-old")
	f.generation(t, "fp-scope-old", "fp-gen-old", "superseded")
	f.evidence(t, "fp-gen-old", 2)
	f.candidates(t, "fp-gen-old", 2)
	f.resolved(t, "fp-gen-old", 4)

	// Orphan with no relationship_generations row at all (no_rg), sharing repo-1..repo-2 and repo-t.
	f.resolved(t, "fp-gen-norg", 2)

	readFingerprint := func() string {
		t.Helper()
		var fp string
		if err := f.db.QueryRowContext(f.ctx,
			"SELECT "+backfill.ResolvedInputFingerprintSQL("$1::text[]"),
			array.StringArray([]string{"repo-1", "repo-2", "repo-t"})).Scan(&fp); err != nil {
			t.Fatalf("read reopen fingerprint: %v", err)
		}
		return fp
	}

	before := readFingerprint()
	if before == "" || before == reducercontract.EmptyResolvedReadFingerprint {
		t.Fatalf("reopen fingerprint before sweep = %q, want non-empty active digest", before)
	}

	result := f.sweep(t)
	if result.GenerationsSwept != 2 || result.RowsSwept[relationshipretention.ResolvedTable] != 6 {
		t.Fatalf("sweep = %d generations, rows %v, want 2 orphan generations and 6 resolved rows deleted",
			result.GenerationsSwept, result.RowsSwept)
	}
	if got := f.of(t, "fp-gen-old"); got != (counts{}) {
		t.Fatalf("fp-gen-old after sweep = %+v, want empty", got)
	}
	if got := f.of(t, "fp-gen-norg"); got != (counts{}) {
		t.Fatalf("fp-gen-norg after sweep = %+v, want empty", got)
	}
	if got := f.of(t, "fp-gen-active"); got != (counts{2, 2, 1, 3}) {
		t.Fatalf("fp-gen-active after sweep = %+v, want active rows untouched", got)
	}
	if after := readFingerprint(); after != before {
		t.Fatalf("reopen fingerprint moved across real Sweep: before %q, after %q", before, after)
	}
}
