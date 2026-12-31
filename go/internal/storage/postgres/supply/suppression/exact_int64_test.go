// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package suppression

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
)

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
