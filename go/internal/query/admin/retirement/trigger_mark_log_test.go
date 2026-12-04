// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package retirement

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"

	pgstorage "github.com/eshu-hq/eshu/go/internal/storage/postgres"
)

// markFailedRecord runs a one-repository trigger whose mark fails with
// markErr and returns the decoded "repository retirement mark failed" WARN
// record plus the raw log text.
func markFailedRecord(t *testing.T, markErr error) (map[string]any, string) {
	t.Helper()
	var buf bytes.Buffer
	trigger := &Trigger{
		Marker: &scriptedMarker{failRepos: map[string]error{"PARTITION:log-repo": markErr}},
		Fencer: &scriptedFencer{},
		Purger: &scriptedPurger{},
		Logger: slog.New(slog.NewJSONHandler(&buf, nil)),
	}
	_, err := trigger.TriggerRetirement(context.Background(), TriggerRequest{
		Retirements:    []TriggerRetirement{{RetirementID: "rr_log01", RepoID: "PARTITION:log-repo", ScopeID: "log-scope"}},
		Reason:         "log proof",
		ActorClass:     "operator",
		IdempotencyKey: "key-log",
	})
	if !errors.Is(err, markErr) {
		t.Fatalf("err = %v, want the mark error", err)
	}
	for _, line := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
		var record map[string]any
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatalf("log line %q: %v", line, err)
		}
		if record["msg"] == "repository retirement mark failed" {
			return record, buf.String()
		}
	}
	t.Fatalf("no mark-failed WARN in %s", buf.String())
	return nil, ""
}

// TestTriggerMarkFailedLogsSQLStateAndConstraint pins the operator signal for
// a failed mark (#7766): the WARN carries the SQLSTATE and the constraint
// name from the Postgres error anywhere in the wrapped chain, so a unique
// violation is distinguishable from a lock timeout or a denied grant without
// reading the error text, and it never carries the server's Detail (which
// echoes key values).
func TestTriggerMarkFailedLogsSQLStateAndConstraint(t *testing.T) {
	pgErr := &pgconn.PgError{
		Severity:       "ERROR",
		Code:           "23505",
		Message:        `duplicate key value violates unique constraint "repository_retirements_pkey"`,
		Detail:         "Key (retirement_id)=(rr_detail_value) already exists.",
		ConstraintName: "repository_retirements_pkey",
	}
	record, raw := markFailedRecord(t, fmt.Errorf("retirement insert PARTITION:log-repo: %w", pgErr))
	if got := record["sqlstate"]; got != "23505" {
		t.Fatalf("sqlstate = %v, want 23505", got)
	}
	if got := record["constraint"]; got != "repository_retirements_pkey" {
		t.Fatalf("constraint = %v, want repository_retirements_pkey", got)
	}
	if strings.Contains(raw, "rr_detail_value") {
		t.Fatalf("log carries the server Detail: %s", raw)
	}
}

// TestTriggerMarkFailedOmitsSQLStateWithoutPostgresError keeps the WARN
// honest for a failure that is not a Postgres error: no empty or guessed
// SQLSTATE attribute.
func TestTriggerMarkFailedOmitsSQLStateWithoutPostgresError(t *testing.T) {
	record, _ := markFailedRecord(t, pgstorage.ErrRetirementMarkUnresolved)
	if _, ok := record["sqlstate"]; ok {
		t.Fatalf("sqlstate present without a Postgres error: %v", record)
	}
	if _, ok := record["constraint"]; ok {
		t.Fatalf("constraint present without a Postgres error: %v", record)
	}
}
