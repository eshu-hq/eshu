// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package links

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

// TestPreStatementTransientErrorIsAFailureNotAReasonlessRetry pins #12694: a
// transient SQLSTATE is queue-retryable, but a begin or lock-read failure
// carries no RetryReason, so it must stay a logged failure rather than a
// retries_total{reason=""} sample.
func TestPreStatementTransientErrorIsAFailureNotAReasonlessRetry(t *testing.T) {
	cause := fmt.Errorf("changed-since link: begin: %w", &pgconn.PgError{Code: "08006"})
	linker := &fakeLinker{calls: map[string]int{}, scripts: map[string][]linkStep{"a": {{err: cause}}}}
	r, reader, logs := observedRunner(t, linker, "a")
	result, err := r.RunOnce(context.Background())
	if err != nil {
		t.Fatalf("RunOnce: %v", err)
	}
	if result.Retries != 0 {
		t.Fatalf("Retries = %d, want 0", result.Retries)
	}
	if got := counterPoints(t, reader, "eshu_dp_changed_since_link_retries_total", "reason"); len(got) != 0 {
		t.Fatalf("retries_total = %v, want empty", got)
	}
	if got := counterPoints(t, reader, "eshu_dp_changed_since_links_total", "outcome"); got["failed"] != 1 {
		t.Fatalf("links_total by outcome = %v, want failed 1", got)
	}
	if !strings.Contains(logs.String(), "failed before its statement ran") {
		t.Fatalf("failure not logged:\n%s", logs.String())
	}
}
