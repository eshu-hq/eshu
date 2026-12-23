// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package advisory

import (
	"database/sql"
	"testing"
	"time"
)

// TestListAdvisoryEvidencePreservesExactInt64 proves a cvss_metrics value
// above 2^53 survives the evidence payload decode as an exact int64 instead
// of the rounded float64 a plain json.Unmarshal produces.
func TestListAdvisoryEvidencePreservesExactInt64(t *testing.T) {
	t.Parallel()

	const wantMetric int64 = 9007199254740993
	now := sql.NullTime{Time: time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC), Valid: true}
	payload := []byte(`{"source":"osv","advisory_id":"OSV-1","cve_id":"CVE-2026-0005","cvss_metrics":{"exact_metric":9007199254740993}}`)
	rows := &cov7EvidenceRows{rows: [][]any{
		{"fact:exact", "vulnerability.cve", "reported", now, "1.0", payload},
	}}
	store := NewPostgresEvidenceStoreWithReadStore(&cov7EvidenceQueryer{rows: rows})
	got, err := store.ListAdvisoryEvidence(t.Context(), EvidenceFilter{CVEID: "CVE-2026-0005", Limit: 10})
	if err != nil {
		t.Fatalf("ListAdvisoryEvidence() error = %v", err)
	}
	if len(got) != 1 || len(got[0].Sources) != 1 {
		t.Fatalf("ListAdvisoryEvidence() = %#v, want one row with one source", got)
	}
	metric, ok := got[0].Sources[0].CVSSMetrics["exact_metric"].(int64)
	if !ok || metric != wantMetric {
		t.Fatalf("CVSSMetrics[exact_metric] = %T(%v), want int64(%d)",
			got[0].Sources[0].CVSSMetrics["exact_metric"], got[0].Sources[0].CVSSMetrics["exact_metric"], wantMetric)
	}
}
