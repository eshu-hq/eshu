// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package freshness

import (
	"context"
	"net/http"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/status/changedsince"
)

type recordingServiceChangedSinceReader struct {
	summary    changedsince.ServiceSummary
	err        error
	lastFilter changedsince.ServiceFilter
}

func (r *recordingServiceChangedSinceReader) ComputeServiceChangedSinceDelta(
	_ context.Context,
	filter changedsince.ServiceFilter,
) (changedsince.ServiceSummary, error) {
	r.lastFilter = filter
	if r.err != nil {
		return changedsince.ServiceSummary{}, r.err
	}
	return r.summary, nil
}

func newServiceChangedSinceMux(reader ServiceChangedSinceReader) *http.ServeMux {
	handler := &Handler{ServiceChangedSince: reader, Profile: querycontract.ProfileLocalAuthoritative}
	mux := http.NewServeMux()
	handler.Mount(mux)
	return mux
}

func TestServiceChangedSinceUnchangedProducesNoFalseDeltas(t *testing.T) {
	t.Parallel()

	reader := &recordingServiceChangedSinceReader{summary: changedsince.ServiceSummary{
		ServiceID:                 "svc-checkout",
		SinceGenerationID:         "gen-prior",
		CurrentActiveGenerationID: "gen-current",
		SampleLimit:               25,
		Categories: []changedsince.CategoryDelta{
			{Category: changedsince.CategoryOwnership, Counts: changedsince.Counts{Unchanged: 3}},
		},
	}}
	mux := newServiceChangedSinceMux(reader)

	w := doFreshnessRequest(t, mux, "/api/v0/freshness/services/changed-since?service_id=svc-checkout&since_generation_id=gen-prior")
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", w.Code, w.Body.String())
	}
	envelope := decodeFreshnessEnvelope(t, w)
	if envelope.Truth == nil || envelope.Truth.Freshness.State != querycontract.FreshnessFresh {
		t.Fatalf("expected fresh truth, got %+v", envelope.Truth)
	}
	data := envelope.Data.(map[string]any)
	category := data["categories"].([]any)[0].(map[string]any)
	counts := category["counts"].(map[string]any)
	for _, key := range []string{"added", "updated", "retired", "superseded"} {
		if counts[key].(float64) != 0 {
			t.Fatalf("ownership has false %s delta: %+v", key, counts)
		}
	}
}

func TestServiceChangedSinceUnknownServiceNotFound(t *testing.T) {
	t.Parallel()

	reader := &recordingServiceChangedSinceReader{summary: changedsince.ServiceSummary{}}
	mux := newServiceChangedSinceMux(reader)

	w := doFreshnessRequest(t, mux, "/api/v0/freshness/services/changed-since?service_id=missing&since_generation_id=gen-prior")
	if w.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404; body = %s", w.Code, w.Body.String())
	}
	envelope := decodeFreshnessEnvelope(t, w)
	if envelope.Error == nil || envelope.Error.Code != querycontract.ErrorCodeServiceNotFound {
		t.Fatalf("expected service_not_found error, got %+v", envelope.Error)
	}
}

func TestServiceChangedSinceUnavailableWhenNoActiveGeneration(t *testing.T) {
	t.Parallel()

	reader := &recordingServiceChangedSinceReader{summary: changedsince.ServiceSummary{
		ServiceID:   "svc-checkout",
		SampleLimit: 25,
		Unavailable: true,
		Categories: []changedsince.CategoryDelta{
			{Category: changedsince.CategoryOwnership, Unavailable: true},
		},
	}}
	mux := newServiceChangedSinceMux(reader)

	w := doFreshnessRequest(t, mux, "/api/v0/freshness/services/changed-since?service_id=svc-checkout&since_generation_id=gen-prior")
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", w.Code, w.Body.String())
	}
	envelope := decodeFreshnessEnvelope(t, w)
	if envelope.Truth == nil || envelope.Truth.Freshness.State != querycontract.FreshnessUnavailable {
		t.Fatalf("expected unavailable freshness, got %+v", envelope.Truth)
	}
}

func TestServiceChangedSinceUnknownPriorGenerationNotFound(t *testing.T) {
	t.Parallel()

	reader := &recordingServiceChangedSinceReader{summary: changedsince.ServiceSummary{
		ServiceID:                 "svc-checkout",
		CurrentActiveGenerationID: "gen-current",
		SampleLimit:               25,
	}}
	mux := newServiceChangedSinceMux(reader)

	w := doFreshnessRequest(t, mux, "/api/v0/freshness/services/changed-since?service_id=svc-checkout&since_generation_id=missing")
	if w.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404; body = %s", w.Code, w.Body.String())
	}
}

func TestServiceChangedSinceRequiresServiceID(t *testing.T) {
	t.Parallel()

	mux := newServiceChangedSinceMux(&recordingServiceChangedSinceReader{})
	w := doFreshnessRequest(t, mux, "/api/v0/freshness/services/changed-since?since_generation_id=gen-prior")
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400; body = %s", w.Code, w.Body.String())
	}
}

func TestServiceChangedSinceRequiresSinceReference(t *testing.T) {
	t.Parallel()

	mux := newServiceChangedSinceMux(&recordingServiceChangedSinceReader{})
	w := doFreshnessRequest(t, mux, "/api/v0/freshness/services/changed-since?service_id=svc-checkout")
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400; body = %s", w.Code, w.Body.String())
	}
}

func TestServiceChangedSinceOffsetPaginationAndMetadata(t *testing.T) {
	t.Parallel()

	reader := &recordingServiceChangedSinceReader{summary: changedsince.ServiceSummary{
		ServiceID:                 "svc-checkout",
		ScopeID:                   "scope-a",
		SinceGenerationID:         "gen-prior",
		CurrentActiveGenerationID: "gen-current",
		SampleLimit:               2,
		Categories: []changedsince.CategoryDelta{
			{
				Category: changedsince.CategoryDependencies,
				Counts:   changedsince.Counts{Added: 4},
				Samples: map[changedsince.Classification][]changedsince.Sample{
					changedsince.Added: {
						{StableFactKey: "dep:1", FactKind: "dependencies"},
						{StableFactKey: "dep:2", FactKind: "dependencies"},
					},
				},
				Truncated: map[changedsince.Classification]bool{
					changedsince.Added: true,
				},
			},
		},
	}}
	mux := newServiceChangedSinceMux(reader)

	w := doFreshnessRequest(t, mux, "/api/v0/freshness/services/changed-since?service_id=svc-checkout&since_generation_id=gen-prior&sample_limit=2&offset=0")
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", w.Code, w.Body.String())
	}
	if reader.lastFilter.Offset != 0 || reader.lastFilter.SampleLimit != 2 {
		t.Fatalf("filter offset/sample_limit = %d/%d, want 0/2", reader.lastFilter.Offset, reader.lastFilter.SampleLimit)
	}
	data := decodeFreshnessEnvelope(t, w).Data.(map[string]any)
	if data["offset"] != float64(0) || data["next_offset"] != float64(2) {
		t.Fatalf("offset/next_offset = %#v/%#v, want 0/2", data["offset"], data["next_offset"])
	}
	pg, ok := data["pagination"].(map[string]any)
	if !ok {
		t.Fatalf("missing pagination metadata: %#v", data)
	}
	if pg["mode"] != "offset" || pg["has_more"] != true || pg["total_count"] != float64(4) || pg["total_pages"] != float64(2) {
		t.Fatalf("unexpected pagination metadata: %#v", pg)
	}

	for _, bad := range []string{"-1", "10001", "abc"} {
		wb := doFreshnessRequest(t, mux, "/api/v0/freshness/services/changed-since?service_id=svc-checkout&since_generation_id=gen-prior&offset="+bad)
		if wb.Code != http.StatusBadRequest {
			t.Fatalf("offset=%s status = %d, want 400", bad, wb.Code)
		}
	}
}

func TestServiceChangedSinceReaderNotConfigured(t *testing.T) {
	t.Parallel()

	mux := newServiceChangedSinceMux(nil)
	w := doFreshnessRequest(t, mux, "/api/v0/freshness/services/changed-since?service_id=svc-checkout&since_generation_id=gen-prior")
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503; body = %s", w.Code, w.Body.String())
	}
}
