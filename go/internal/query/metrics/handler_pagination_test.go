// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package metrics

import (
	"encoding/json"
	"net/http"
	"testing"
)

func TestTimeSeriesPaginationAndValidation(t *testing.T) {
	t.Parallel()

	handler := &Handler{
		Source: fakeMetricsSource{
			points: []Point{
				{T: "2026-07-10T00:00:00Z", V: 1},
				{T: "2026-07-10T00:01:00Z", V: 2},
				{T: "2026-07-10T00:02:00Z", V: 3},
				{T: "2026-07-10T00:03:00Z", V: 4},
			},
		},
	}

	for _, bad := range []string{"&limit=0", "&limit=501", "&offset=-1", "&limit=nope"} {
		w := requestTimeSeries(t, handler, "/api/v0/metrics/timeseries?metric=queue_depth"+bad, false)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("%s status = %d, want 400", bad, w.Code)
		}
	}

	w := requestTimeSeries(t, handler, "/api/v0/metrics/timeseries?metric=queue_depth&limit=2&offset=1", false)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", w.Code, w.Body.String())
	}
	var payload map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if payload["count"] != float64(2) || payload["limit"] != float64(2) || payload["offset"] != float64(1) {
		t.Fatalf("unexpected counts: %#v", payload)
	}
	if payload["truncated"] != true || payload["next_offset"] != float64(3) {
		t.Fatalf("unexpected continuation: %#v", payload)
	}
	pg, ok := payload["pagination"].(map[string]any)
	if !ok || pg["mode"] != "offset" || pg["total_count"] != float64(4) || pg["total_count_accuracy"] != "exact" || pg["has_more"] != true {
		t.Fatalf("unexpected pagination: %#v", payload["pagination"])
	}
}
