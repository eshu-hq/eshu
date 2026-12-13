// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package freshness

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/status/generation"
)

type recordingGenerationLifecycleReader struct {
	page       generation.LifecyclePage
	err        error
	lastFilter generation.LifecycleFilter
}

func (r *recordingGenerationLifecycleReader) ListGenerationLifecycle(
	_ context.Context,
	filter generation.LifecycleFilter,
) (generation.LifecyclePage, error) {
	r.lastFilter = filter
	if r.err != nil {
		return generation.LifecyclePage{}, r.err
	}
	return r.page, nil
}

func newFreshnessMux(reader GenerationLifecycleReader) *http.ServeMux {
	handler := &Handler{Generations: reader, Profile: querycontract.ProfileLocalAuthoritative}
	mux := http.NewServeMux()
	handler.Mount(mux)
	return mux
}

func doFreshnessRequest(t *testing.T, mux *http.ServeMux, target string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, target, nil)
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	return w
}

func decodeFreshnessEnvelope(t *testing.T, w *httptest.ResponseRecorder) querycontract.ResponseEnvelope {
	t.Helper()
	var envelope querycontract.ResponseEnvelope
	if err := json.Unmarshal(w.Body.Bytes(), &envelope); err != nil {
		t.Fatalf("decode envelope: %v; body = %s", err, w.Body.String())
	}
	return envelope
}

func TestFreshnessGenerationLifecycleActive(t *testing.T) {
	t.Parallel()

	reader := &recordingGenerationLifecycleReader{page: generation.LifecyclePage{
		Records: []generation.LifecycleRecord{{
			ScopeID:                   "git-repository-scope:acme/app",
			GenerationID:              "gen-active",
			ScopeKind:                 "repository",
			SourceSystem:              "github",
			CollectorKind:             "git",
			CurrentActiveGenerationID: "gen-active",
			IsActive:                  true,
			Status:                    "active",
			QueueStatus:               generation.QueueStatus{Total: 3, Succeeded: 3},
		}},
		Limit: 50,
	}}
	mux := newFreshnessMux(reader)

	w := doFreshnessRequest(t, mux, "/api/v0/freshness/generations?scope_id=git-repository-scope:acme/app")
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", w.Code, w.Body.String())
	}
	envelope := decodeFreshnessEnvelope(t, w)
	if envelope.Truth == nil || envelope.Truth.Freshness.State != querycontract.FreshnessFresh {
		t.Fatalf("expected fresh truth, got %+v", envelope.Truth)
	}
	data, _ := envelope.Data.(map[string]any)
	if data["count"].(float64) != 1 || data["truncated"].(bool) {
		t.Fatalf("unexpected data: %+v", data)
	}
	if reader.lastFilter.ScopeID != "git-repository-scope:acme/app" {
		t.Fatalf("filter scope_id = %q", reader.lastFilter.ScopeID)
	}
}

func TestFreshnessGenerationLifecyclePendingMarksBuilding(t *testing.T) {
	t.Parallel()

	reader := &recordingGenerationLifecycleReader{page: generation.LifecyclePage{
		Records: []generation.LifecycleRecord{{
			ScopeID:      "git-repository-scope:acme/app",
			GenerationID: "gen-pending",
			Status:       "pending",
			QueueStatus:  generation.QueueStatus{Total: 2, Outstanding: 2},
		}},
		Limit: 50,
	}}
	mux := newFreshnessMux(reader)

	w := doFreshnessRequest(t, mux, "/api/v0/freshness/generations?repository=acme/app")
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", w.Code, w.Body.String())
	}
	envelope := decodeFreshnessEnvelope(t, w)
	if envelope.Truth.Freshness.State != querycontract.FreshnessBuilding {
		t.Fatalf("freshness = %q, want building", envelope.Truth.Freshness.State)
	}
}

func TestFreshnessGenerationLifecycleFailedCarriesFailure(t *testing.T) {
	t.Parallel()

	reader := &recordingGenerationLifecycleReader{page: generation.LifecyclePage{
		Records: []generation.LifecycleRecord{{
			ScopeID:      "git-repository-scope:acme/app",
			GenerationID: "gen-failed",
			Status:       "failed",
			QueueStatus:  generation.QueueStatus{Total: 1, Failed: 1},
			LatestFailure: &generation.LatestFailure{
				FailureClass:   "parser_panic",
				FailureMessage: "panic decoding tree",
			},
		}},
		Limit: 50,
	}}
	mux := newFreshnessMux(reader)

	w := doFreshnessRequest(t, mux, "/api/v0/freshness/generations?scope_id=git-repository-scope:acme/app&status=failed")
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", w.Code, w.Body.String())
	}
	envelope := decodeFreshnessEnvelope(t, w)
	data := envelope.Data.(map[string]any)
	generations := data["generations"].([]any)
	first := generations[0].(map[string]any)
	failure, ok := first["latest_failure"].(map[string]any)
	if !ok || failure["failure_class"] != "parser_panic" {
		t.Fatalf("expected latest_failure, got %+v", first)
	}
	if reader.lastFilter.Status != "failed" {
		t.Fatalf("status filter = %q, want failed", reader.lastFilter.Status)
	}
}

func TestFreshnessGenerationLifecycleSupersededUnchanged(t *testing.T) {
	t.Parallel()

	reader := &recordingGenerationLifecycleReader{page: generation.LifecyclePage{
		Records: []generation.LifecycleRecord{
			{
				ScopeID:                   "git-repository-scope:acme/app",
				GenerationID:              "gen-old",
				CurrentActiveGenerationID: "gen-new",
				Status:                    "superseded",
			},
			{
				ScopeID:       "git-repository-scope:acme/app",
				GenerationID:  "gen-unchanged",
				Status:        "completed",
				FreshnessHint: "unchanged",
				IsActive:      true,
				QueueStatus:   generation.QueueStatus{Total: 4, Succeeded: 4},
			},
		},
		Limit: 50,
	}}
	mux := newFreshnessMux(reader)

	w := doFreshnessRequest(t, mux, "/api/v0/freshness/generations?scope_id=git-repository-scope:acme/app")
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", w.Code, w.Body.String())
	}
	envelope := decodeFreshnessEnvelope(t, w)
	// No pending/outstanding rows -> fresh, not building.
	if envelope.Truth.Freshness.State != querycontract.FreshnessFresh {
		t.Fatalf("freshness = %q, want fresh", envelope.Truth.Freshness.State)
	}
}

func TestFreshnessGenerationLifecycleUnknownScopeNotFound(t *testing.T) {
	t.Parallel()

	reader := &recordingGenerationLifecycleReader{page: generation.LifecyclePage{Limit: 50}}
	mux := newFreshnessMux(reader)

	w := doFreshnessRequest(t, mux, "/api/v0/freshness/generations?scope_id=does-not-exist")
	if w.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404; body = %s", w.Code, w.Body.String())
	}
	envelope := decodeFreshnessEnvelope(t, w)
	if envelope.Error == nil || envelope.Error.Code != querycontract.ErrorCodeScopeNotFound {
		t.Fatalf("expected scope_not_found, got %+v", envelope.Error)
	}
}

func TestFreshnessGenerationLifecycleUnknownGenerationNotFound(t *testing.T) {
	t.Parallel()

	reader := &recordingGenerationLifecycleReader{page: generation.LifecyclePage{Limit: 50}}
	mux := newFreshnessMux(reader)

	w := doFreshnessRequest(t, mux, "/api/v0/freshness/generations?generation_id=missing")
	if w.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404; body = %s", w.Code, w.Body.String())
	}
	envelope := decodeFreshnessEnvelope(t, w)
	if envelope.Error == nil || envelope.Error.Code != querycontract.ErrorCodeNotFound {
		t.Fatalf("expected not_found, got %+v", envelope.Error)
	}
}

func TestFreshnessGenerationLifecycleBroadScanEmptyIsNotNotFound(t *testing.T) {
	t.Parallel()

	reader := &recordingGenerationLifecycleReader{page: generation.LifecyclePage{Limit: 50}}
	mux := newFreshnessMux(reader)

	// No scope selector: an empty page is a confident empty list, not 404.
	w := doFreshnessRequest(t, mux, "/api/v0/freshness/generations?collector_kind=git")
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", w.Code, w.Body.String())
	}
}

func TestFreshnessGenerationLifecycleRejectsBadLimit(t *testing.T) {
	t.Parallel()

	mux := newFreshnessMux(&recordingGenerationLifecycleReader{})
	for _, target := range []string{
		"/api/v0/freshness/generations?limit=0",
		"/api/v0/freshness/generations?limit=99999",
		"/api/v0/freshness/generations?limit=abc",
	} {
		target := target
		t.Run(target, func(t *testing.T) {
			t.Parallel()
			w := doFreshnessRequest(t, mux, target)
			if w.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400; body = %s", w.Code, w.Body.String())
			}
		})
	}
}

func TestFreshnessGenerationLifecycleRejectsBadStatus(t *testing.T) {
	t.Parallel()

	mux := newFreshnessMux(&recordingGenerationLifecycleReader{})
	w := doFreshnessRequest(t, mux, "/api/v0/freshness/generations?status=bogus")
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400; body = %s", w.Code, w.Body.String())
	}
}

func TestFreshnessGenerationLifecycleNilReaderUnavailable(t *testing.T) {
	t.Parallel()

	handler := &Handler{Profile: querycontract.ProfileLocalAuthoritative}
	mux := http.NewServeMux()
	handler.Mount(mux)

	w := doFreshnessRequest(t, mux, "/api/v0/freshness/generations?scope_id=x")
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503; body = %s", w.Code, w.Body.String())
	}
}

func TestFreshnessGenerationLifecycleTruncatedReported(t *testing.T) {
	t.Parallel()

	reader := &recordingGenerationLifecycleReader{page: generation.LifecyclePage{
		Records:   []generation.LifecycleRecord{{ScopeID: "s", GenerationID: "g", Status: "completed"}},
		Limit:     1,
		Truncated: true,
	}}
	mux := newFreshnessMux(reader)

	w := doFreshnessRequest(t, mux, "/api/v0/freshness/generations?collector_kind=git&limit=1")
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", w.Code, w.Body.String())
	}
	envelope := decodeFreshnessEnvelope(t, w)
	data := envelope.Data.(map[string]any)
	if !data["truncated"].(bool) {
		t.Fatalf("truncated = false, want true")
	}
}

// TestFreshnessGenerationLifecycleExposesPriorFailure pins #7385: a superseded
// generation's latest_failure carries the prior failure the supersede kept, with
// status, class, message and updated_at, and no details text.
func TestFreshnessGenerationLifecycleExposesPriorFailure(t *testing.T) {
	t.Parallel()

	reader := &recordingGenerationLifecycleReader{page: generation.LifecyclePage{
		Records: []generation.LifecycleRecord{{
			ScopeID: "git-repository-scope:acme/app", GenerationID: "gen-old", Status: "superseded",
			LatestFailure: &generation.LatestFailure{
				FailureClass: "projector_superseded_by_newer_generation",
				PriorFailure: &generation.PriorFailure{
					Status: "dead_letter", FailureClass: "graph_write_timeout",
					FailureMessage: "neo4j execute group timed out", UpdatedAt: "2026-06-09T09:00:00Z",
				},
			},
		}},
		Limit: 50,
	}}
	mux := newFreshnessMux(reader)

	w := doFreshnessRequest(t, mux, "/api/v0/freshness/generations?scope_id=git-repository-scope:acme/app")
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", w.Code, w.Body.String())
	}
	data := decodeFreshnessEnvelope(t, w).Data.(map[string]any)
	failure := data["generations"].([]any)[0].(map[string]any)["latest_failure"].(map[string]any)
	prior, ok := failure["prior_failure"].(map[string]any)
	if !ok || prior["failure_class"] != "graph_write_timeout" || prior["status"] != "dead_letter" ||
		prior["updated_at"] != "2026-06-09T09:00:00Z" {
		t.Fatalf("latest_failure.prior_failure = %+v, want the kept failure; failure = %+v", prior, failure)
	}
	if _, leaked := prior["failure_details"]; leaked {
		t.Fatalf("prior_failure carries failure_details on the wire: %+v", prior)
	}
}

type pagedGenerationLifecycleReader struct {
	records []generation.LifecycleRecord
	filters []generation.LifecycleFilter
}

func (r *pagedGenerationLifecycleReader) ListGenerationLifecycle(
	_ context.Context,
	filter generation.LifecycleFilter,
) (generation.LifecyclePage, error) {
	r.filters = append(r.filters, filter)
	var matched []generation.LifecycleRecord
	for _, rec := range r.records {
		if filter.ScopeID != "" && rec.ScopeID != filter.ScopeID {
			continue
		}
		if filter.GenerationID != "" && rec.GenerationID != filter.GenerationID {
			continue
		}
		matched = append(matched, rec)
	}
	if filter.Offset >= len(matched) {
		return generation.LifecyclePage{
			Records:   []generation.LifecycleRecord{},
			Limit:     filter.Limit,
			Truncated: false,
		}, nil
	}
	sliced := matched[filter.Offset:]
	truncated := len(sliced) > filter.Limit
	if truncated {
		sliced = sliced[:filter.Limit]
	}
	return generation.LifecyclePage{
		Records:   sliced,
		Limit:     filter.Limit,
		Truncated: truncated,
	}, nil
}

func TestFreshnessGenerationLifecycleOffsetPaginationAndMetadata(t *testing.T) {
	t.Parallel()

	reader := &pagedGenerationLifecycleReader{
		records: []generation.LifecycleRecord{
			{ScopeID: "scope-1", GenerationID: "gen-3", Status: "active", IsActive: true},
			{ScopeID: "scope-1", GenerationID: "gen-2", Status: "superseded"},
			{ScopeID: "scope-1", GenerationID: "gen-1", Status: "superseded"},
		},
	}
	mux := newFreshnessMux(reader)

	// Page 1: limit=2, offset=0 -> 2 records, truncated=true, next_offset=2.
	w1 := doFreshnessRequest(t, mux, "/api/v0/freshness/generations?scope_id=scope-1&limit=2&offset=0")
	if w1.Code != http.StatusOK {
		t.Fatalf("page 1 status = %d, want 200; body = %s", w1.Code, w1.Body.String())
	}
	data1 := decodeFreshnessEnvelope(t, w1).Data.(map[string]any)
	if data1["offset"] != float64(0) {
		t.Fatalf("page 1 offset = %#v, want 0", data1["offset"])
	}
	if data1["next_offset"] != float64(2) {
		t.Fatalf("page 1 next_offset = %#v, want 2", data1["next_offset"])
	}
	pg1, ok := data1["pagination"].(map[string]any)
	if !ok {
		t.Fatalf("page 1 missing pagination metadata: %#v", data1)
	}
	if pg1["mode"] != "offset" || pg1["has_more"] != true || pg1["returned"] != float64(2) || pg1["current_page"] != float64(1) {
		t.Fatalf("page 1 unexpected pagination metadata: %#v", pg1)
	}
	nextArgs1, _ := pg1["next_args"].(map[string]any)
	if nextArgs1["offset"] != float64(2) {
		t.Fatalf("page 1 next_args = %#v, want offset=2", nextArgs1)
	}

	// Page 2: limit=2, offset=2 -> 1 record, truncated=false, no next_offset.
	w2 := doFreshnessRequest(t, mux, "/api/v0/freshness/generations?scope_id=scope-1&limit=2&offset=2")
	if w2.Code != http.StatusOK {
		t.Fatalf("page 2 status = %d, want 200; body = %s", w2.Code, w2.Body.String())
	}
	data2 := decodeFreshnessEnvelope(t, w2).Data.(map[string]any)
	if data2["count"] != float64(1) || data2["offset"] != float64(2) {
		t.Fatalf("page 2 count/offset = %#v/%#v, want 1/2", data2["count"], data2["offset"])
	}
	if _, hasNext := data2["next_offset"]; hasNext {
		t.Fatalf("page 2 expected no next_offset on terminal page: %#v", data2)
	}
	pg2 := data2["pagination"].(map[string]any)
	if pg2["has_more"] != false || pg2["total_count"] != float64(3) || pg2["total_count_accuracy"] != "exact" {
		t.Fatalf("page 2 unexpected pagination metadata: %#v", pg2)
	}

	// Page 3 (past end of valid scope): returns 200 empty page, NOT 404.
	w3 := doFreshnessRequest(t, mux, "/api/v0/freshness/generations?scope_id=scope-1&limit=2&offset=10")
	if w3.Code != http.StatusOK {
		t.Fatalf("past-end valid scope status = %d, want 200; body = %s", w3.Code, w3.Body.String())
	}
	data3 := decodeFreshnessEnvelope(t, w3).Data.(map[string]any)
	if data3["count"] != float64(0) || data3["offset"] != float64(10) {
		t.Fatalf("past-end valid scope count/offset = %#v/%#v, want 0/10", data3["count"], data3["offset"])
	}

	// Unknown scope with offset > 0 still returns 404 (no existence oracle).
	w4 := doFreshnessRequest(t, mux, "/api/v0/freshness/generations?scope_id=missing-scope&limit=2&offset=10")
	if w4.Code != http.StatusNotFound {
		t.Fatalf("unknown scope with offset > 0 status = %d, want 404; body = %s", w4.Code, w4.Body.String())
	}

	// Invalid offsets rejected with 400.
	for _, bad := range []string{"-1", "10001", "abc"} {
		wb := doFreshnessRequest(t, mux, "/api/v0/freshness/generations?offset="+bad)
		if wb.Code != http.StatusBadRequest {
			t.Fatalf("offset=%s status = %d, want 400", bad, wb.Code)
		}
	}
}

func TestFreshnessGenerationLifecycleSurfacesAWSWarningFields(t *testing.T) {
	t.Parallel()

	reader := &recordingGenerationLifecycleReader{page: generation.LifecyclePage{
		Records: []generation.LifecycleRecord{{
			ScopeID:           "aws:123456789012:us-east-1:aws",
			GenerationID:      "gen-partial",
			Status:            "completed",
			DeniedServices:    []string{"ec2", "iam"},
			SkippedServices:   []string{"eks"},
			WarningCount:      3,
			WarningsTruncated: true,
		}},
		Limit: 50,
	}}
	mux := newFreshnessMux(reader)

	w := doFreshnessRequest(t, mux, "/api/v0/freshness/generations?scope_id=aws:123456789012:us-east-1:aws")
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", w.Code, w.Body.String())
	}
	data := decodeFreshnessEnvelope(t, w).Data.(map[string]any)
	rec := data["generations"].([]any)[0].(map[string]any)
	if rec["warning_count"] != float64(3) {
		t.Fatalf("warning_count = %#v, want 3", rec["warning_count"])
	}
	denied := rec["denied_services"].([]any)
	if len(denied) != 2 || denied[0] != "ec2" || denied[1] != "iam" {
		t.Fatalf("denied_services = %#v, want [ec2 iam]", denied)
	}
	skipped := rec["skipped_services"].([]any)
	if len(skipped) != 1 || skipped[0] != "eks" {
		t.Fatalf("skipped_services = %#v, want [eks]", skipped)
	}
	if got, ok := rec["warnings_truncated"].(bool); !ok || !got {
		t.Fatalf("warnings_truncated = %#v, want true", rec["warnings_truncated"])
	}
}
