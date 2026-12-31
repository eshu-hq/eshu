// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
)

// staticEnvelopeQueryer serves one canned result set to a db.Queryer port.
type staticEnvelopeQueryer struct {
	rows *fake.Rows
}

func (q staticEnvelopeQueryer) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	return q.rows, nil
}

// exactScannerExecQueryer serves one canned scanner page; writes are unused.
type exactScannerExecQueryer struct {
	rows *fake.Rows
}

func (q exactScannerExecQueryer) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	return q.rows, nil
}

func (q exactScannerExecQueryer) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return nil, errors.New("exactScannerExecQueryer: writes unused")
}

// TestCanonicalizeSuppressionPayloadPreservesExactInt64 proves the
// canonical re-marshal keeps a >2^53 integer exact, so the suppression set
// fingerprint is computed over the true digits, not the float64 rounding.
func TestCanonicalizeSuppressionPayloadPreservesExactInt64(t *testing.T) {
	t.Parallel()

	got, err := canonicalizeVulnerabilitySuppressionPayload([]byte(`{"exact_metric":9007199254740993}`))
	if err != nil {
		t.Fatalf("canonicalizeVulnerabilitySuppressionPayload() error = %v", err)
	}
	if !strings.Contains(string(got), "9007199254740993") {
		t.Fatalf("canonical payload = %s, want exact digits 9007199254740993", got)
	}
	empty, err := canonicalizeVulnerabilitySuppressionPayload([]byte(`{}`))
	if err != nil {
		t.Fatalf("canonicalizeVulnerabilitySuppressionPayload({}) error = %v", err)
	}
	if string(empty) != "{}" {
		t.Fatalf("canonical empty payload = %s, want {}", empty)
	}
}

// TestQueryDriftedEnvelopesPreservesExactInt64 proves the drifted-finding
// envelope decode keeps a >2^53 payload integer exact.
func TestQueryDriftedEnvelopesPreservesExactInt64(t *testing.T) {
	t.Parallel()

	const wantMetric int64 = 9007199254740993
	rows := &fake.Rows{Data: [][]any{{"1.0.0", `{"exact_metric":9007199254740993}`}}}
	store := PostgresCodeDriftedFindingStore{DB: staticEnvelopeQueryer{rows: rows}}
	envelopes, err := store.queryDriftedEnvelopes(context.Background(), "repo-1", []string{"finding-1"})
	if err != nil {
		t.Fatalf("queryDriftedEnvelopes() error = %v", err)
	}
	if len(envelopes) != 1 {
		t.Fatalf("queryDriftedEnvelopes() = %d envelopes, want 1", len(envelopes))
	}
	if got, ok := envelopes[0].Payload["exact_metric"].(int64); !ok || got != wantMetric {
		t.Fatalf("payload[exact_metric] = %T(%v), want int64(%d)",
			envelopes[0].Payload["exact_metric"], envelopes[0].Payload["exact_metric"], wantMetric)
	}
}

// TestListRunningScannerImageFactsPreservesExactInt64 proves a running
// scanner image fact payload integer above 2^53 stays exact in the
// returned envelope payload map.
func TestListRunningScannerImageFactsPreservesExactInt64(t *testing.T) {
	t.Parallel()

	const wantMetric int64 = 9007199254740993
	rows := &fake.Rows{Data: [][]any{{
		"fact-1", "scope-1", "gen-1", "aws_resource", []byte(`{"exact_metric":9007199254740993}`),
	}}}
	store := FactStore{database: exactScannerExecQueryer{rows: rows}}
	out, err := store.ListRunningScannerImageFactsPage(context.Background(), "", 10)
	if err != nil {
		t.Fatalf("ListRunningScannerImageFactsPage() error = %v", err)
	}
	if len(out) != 1 {
		t.Fatalf("ListRunningScannerImageFactsPage() = %d facts, want 1", len(out))
	}
	if got, ok := out[0].Payload["exact_metric"].(int64); !ok || got != wantMetric {
		t.Fatalf("Payload[exact_metric] = %T(%v), want int64(%d)",
			out[0].Payload["exact_metric"], out[0].Payload["exact_metric"], wantMetric)
	}
}

// TestWriteVulnerabilitySuppressionFactsPreservesExactInt64 proves the
// payload decode on the suppression persistence path keeps a >2^53 integer
// exact in the upserted fact payload JSON instead of the float64 rounding.
func TestWriteVulnerabilitySuppressionFactsPreservesExactInt64(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	database := &fake.ExecQueryer{QueryResponses: []fake.Rows{
		{Data: [][]any{{"fact-accepted"}}},
	}}
	tx, err := database.BeginReadOnlyRepeatableRead(ctx)
	if err != nil {
		t.Fatalf("BeginReadOnlyRepeatableRead() error = %v", err)
	}
	payloads := map[string]json.RawMessage{
		"key-1": json.RawMessage(`{"exact_metric":9007199254740993}`),
	}
	observedAt := time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC)
	if err := writeVulnerabilitySuppressionFacts(ctx, tx, "gen-1", payloads, observedAt); err != nil {
		t.Fatalf("writeVulnerabilitySuppressionFacts() error = %v", err)
	}
	found := false
	for _, query := range database.Queries {
		for _, arg := range query.Args {
			var text string
			switch value := arg.(type) {
			case string:
				text = value
			case []byte:
				text = string(value)
			default:
				continue
			}
			if strings.Contains(text, "9007199254740993") {
				found = true
			}
			if strings.Contains(text, "9007199254740992") || strings.Contains(text, "e+15") {
				t.Fatalf("persisted payload arg = %s, want exact digits", text)
			}
		}
	}
	if !found {
		t.Fatalf("queries = %+v, want one payload arg with exact digits 9007199254740993", database.Queries)
	}
}
