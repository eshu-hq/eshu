// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package identity

import (
	"fmt"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/governanceaudit"
)

func TestAuditSummaryJSONCapsReasonCounts(t *testing.T) {
	t.Parallel()

	over := auditSummaryReasonCountLimit + 30
	reasons := make([]governanceaudit.Count, 0, over)
	for i := 0; i < over; i++ {
		// Name order ascends while counts ascend, so the dropped rows are
		// the alphabetically first, lowest-count ones.
		reasons = append(reasons, governanceaudit.Count{Name: fmt.Sprintf("reason-%04d", i), Count: i + 1})
	}
	got := auditSummaryJSON(governanceaudit.Summary{ReasonCounts: reasons})

	rows, ok := got["reason_counts"].([]map[string]any)
	if !ok {
		t.Fatalf("reason_counts type = %T, want []map[string]any", got["reason_counts"])
	}
	if len(rows) != auditSummaryReasonCountLimit {
		t.Fatalf("len(reason_counts) = %d, want %d", len(rows), auditSummaryReasonCountLimit)
	}
	if got["reason_counts_truncated"] != true {
		t.Fatalf("reason_counts_truncated = %#v, want true", got["reason_counts_truncated"])
	}
	if first, want := rows[0]["name"], "reason-0030"; first != want {
		t.Fatalf("first kept reason = %v, want %s (top by count, input order kept)", first, want)
	}
}

func TestAuditSummaryJSONBelowReasonCapHasNoTruncationFlag(t *testing.T) {
	t.Parallel()

	got := auditSummaryJSON(governanceaudit.Summary{
		ReasonCounts: []governanceaudit.Count{{Name: "ok", Count: 3}},
	})
	if _, ok := got["reason_counts_truncated"]; ok {
		t.Fatalf("reason_counts_truncated present below cap: %#v", got)
	}
	if rows := got["reason_counts"].([]map[string]any); len(rows) != 1 {
		t.Fatalf("len(reason_counts) = %d, want 1", len(rows))
	}
}
