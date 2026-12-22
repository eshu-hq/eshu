// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package backfill_test

import (
	"encoding/json"
	"math"
	"testing"
	"time"

	projectorruntime "github.com/eshu-hq/eshu/go/internal/projector/runtime"
	workitemdecode "github.com/eshu-hq/eshu/go/internal/query/decode/workitem"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
)

func scanFactEnvelopeRow(t *testing.T, factKind, schemaVersion string, rawPayload []byte) *fake.Rows {
	t.Helper()
	rows := &fake.Rows{
		Data: [][]any{{
			"fact-1",
			"scope-1",
			"gen-1",
			factKind,
			"stable-key-1",
			schemaVersion,
			"jira",
			int64(1),
			"reported",
			"jira",
			"source-key-1",
			"https://example.invalid/item/1",
			"rec-1",
			time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC),
			false,
			rawPayload,
		}},
	}
	if !rows.Next() {
		t.Fatal("fake rows did not advance")
	}
	return rows
}

func TestScanFactEnvelopePreservesExactInt64AndNormalizesExponentInteger(t *testing.T) {
	t.Parallel()

	t.Run("work_item project_metadata issue_count 2^53+1 round-trips losslessly", func(t *testing.T) {
		t.Parallel()
		const wantIssueCount int64 = 9007199254740993
		raw := []byte(`{"provider":"jira_cloud","project_id":"p1","project_key":"ENG","issue_count":9007199254740993,"max_i64":9223372036854775807,"min_i64":-9223372036854775808,"confidence":1.0,"score":0.85}`)

		env, err := backfill.ScanFactEnvelope(scanFactEnvelopeRow(t, "work_item.project_metadata", "1.0.0", raw))
		if err != nil {
			t.Fatalf("ScanFactEnvelope() error = %v", err)
		}

		// Direct payload types: integral literals without '.' become native Go int64
		// (compatible with Neo4j driver parameters and lossless JSON re-serialization),
		// while decimal literals stay float64.
		gotIssueCount, ok := env.Payload["issue_count"].(int64)
		if !ok || gotIssueCount != wantIssueCount {
			t.Fatalf("payload[issue_count] = %T(%v), want int64(%d)", env.Payload["issue_count"], env.Payload["issue_count"], wantIssueCount)
		}
		if got, ok := env.Payload["max_i64"].(int64); !ok || got != math.MaxInt64 {
			t.Fatalf("payload[max_i64] = %T(%v), want int64(%d)", env.Payload["max_i64"], env.Payload["max_i64"], int64(math.MaxInt64))
		}
		if got, ok := env.Payload["min_i64"].(int64); !ok || got != math.MinInt64 {
			t.Fatalf("payload[min_i64] = %T(%v), want int64(%d)", env.Payload["min_i64"], env.Payload["min_i64"], int64(math.MinInt64))
		}
		if got, ok := env.Payload["confidence"].(float64); !ok || got != 1.0 {
			t.Fatalf("payload[confidence] = %T(%v), want float64(1.0)", env.Payload["confidence"], env.Payload["confidence"])
		}
		if got, ok := env.Payload["score"].(float64); !ok || got != 0.85 {
			t.Fatalf("payload[score] = %T(%v), want float64(0.85)", env.Payload["score"], env.Payload["score"])
		}

		// Exact #8941 reproduction through workitemdecode.DecodeProjectMetadata.
		decoded, err := workitemdecode.DecodeProjectMetadata(workitemdecode.DecodeInput{
			FactID:        env.FactID,
			SchemaVersion: env.SchemaVersion,
			Payload:       env.Payload,
		})
		if err != nil {
			t.Fatalf("DecodeProjectMetadata() error = %v", err)
		}
		if decoded.IssueCount == nil || *decoded.IssueCount != wantIssueCount {
			t.Fatalf("decoded.IssueCount = %v, want %d", decoded.IssueCount, wantIssueCount)
		}

		// Representative JSON/API serialization check: int64 marshals back losslessly.
		reencoded, err := json.Marshal(map[string]any{"issue_count": env.Payload["issue_count"]})
		if err != nil {
			t.Fatalf("json.Marshal() error = %v", err)
		}
		if got, want := string(reencoded), `{"issue_count":9007199254740993}`; got != want {
			t.Fatalf("json.Marshal() = %s, want %s", got, want)
		}
	})

	t.Run("content entity materialization preserves exponent integer start_line 7e0", func(t *testing.T) {
		t.Parallel()
		raw := []byte(`{"relative_path":"pkg/foo.go","entity_type":"Function","entity_name":"Bar","start_line":7e0,"end_line":12e0}`)

		env, err := backfill.ScanFactEnvelope(scanFactEnvelopeRow(t, "codegraph.entity", "1.0.0", raw))
		if err != nil {
			t.Fatalf("ScanFactEnvelope() error = %v", err)
		}
		if got, ok := env.Payload["start_line"].(int64); !ok || got != 7 {
			t.Fatalf("payload[start_line] = %T(%v), want int64(7)", env.Payload["start_line"], env.Payload["start_line"])
		}

		entity, ok := projectorruntime.BuildContentEntityRecord("repo-1", env)
		if !ok {
			t.Fatal("BuildContentEntityRecord() ok = false, want true")
		}
		if entity.StartLine != 7 {
			t.Fatalf("entity.StartLine = %d, want 7", entity.StartLine)
		}
		if entity.EndLine != 12 {
			t.Fatalf("entity.EndLine = %d, want 12", entity.EndLine)
		}
	})
}
