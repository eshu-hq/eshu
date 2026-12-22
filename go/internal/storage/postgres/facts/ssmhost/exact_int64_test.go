// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ssmhost

import (
	"testing"
	"time"
)

func TestScanFactEnvelopePreservesExactInt64(t *testing.T) {
	t.Parallel()

	const wantCount int64 = 9007199254740993
	rows := &fakeRows{
		rows: []fakeRowData{{
			factID:        "fact-ssm-1",
			scopeID:       "scope-aws-1",
			generationID:  "gen-1",
			factKind:      "aws_ssm_host_platform",
			schemaVersion: "1.0.0",
			observedAt:    time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC),
			payloadJSON:   []byte(`{"instance_id":"i-123","exact_id":9007199254740993,"confidence":1.0}`),
		}},
	}
	if !rows.Next() {
		t.Fatal("fakeRows.Next() = false")
	}

	env, err := scanFactEnvelope(rows)
	if err != nil {
		t.Fatalf("scanFactEnvelope() error = %v", err)
	}
	if got, ok := env.Payload["exact_id"].(int64); !ok || got != wantCount {
		t.Fatalf("payload[exact_id] = %T(%v), want int64(%d)", env.Payload["exact_id"], env.Payload["exact_id"], wantCount)
	}
	if got, ok := env.Payload["confidence"].(float64); !ok || got != 1.0 {
		t.Fatalf("payload[confidence] = %T(%v), want float64(1.0)", env.Payload["confidence"], env.Payload["confidence"])
	}
}
