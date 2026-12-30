// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evidence_test

import (
	"context"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
	supplyevidence "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/evidence"
	supplyfanout "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/fanout"
)

type staticSupplyChainQueryer struct {
	rows *fake.Rows
}

func (q staticSupplyChainQueryer) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	return q.rows, nil
}

func TestSupplyChainImpactScannersPreserveExactInt64(t *testing.T) {
	t.Parallel()

	const wantNum int64 = 9007199254740993
	raw := []byte(`{"provider_alert_number":9007199254740993,"confidence":1.0,"score":0.85}`)
	observed := time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC)

	t.Run("pgshared.ScanSizedSupplyChainImpactFact", func(t *testing.T) {
		t.Parallel()
		rows := &fake.Rows{
			Data: [][]any{{
				"fact-1", "scope-1", "gen-1", "security_alert", "stable-1", "1.0.0",
				"github", int64(1), "reported", "github", "src-key", "uri", "rec-1",
				observed, false, raw,
			}},
		}
		if !rows.Next() {
			t.Fatal("rows.Next() = false")
		}
		env, _, err := pgshared.ScanSizedSupplyChainImpactFact(rows)
		if err != nil {
			t.Fatalf("pgshared.ScanSizedSupplyChainImpactFact() error = %v", err)
		}
		if got, ok := env.Payload["provider_alert_number"].(int64); !ok || got != wantNum {
			t.Fatalf("payload[provider_alert_number] = %T(%v), want int64(%d)", env.Payload["provider_alert_number"], env.Payload["provider_alert_number"], wantNum)
		}
		if got, ok := env.Payload["confidence"].(float64); !ok || got != 1.0 {
			t.Fatalf("payload[confidence] = %T(%v), want float64(1.0)", env.Payload["confidence"], env.Payload["confidence"])
		}
	})

	t.Run("scanAuthorizedImpactAdvisoryFact", func(t *testing.T) {
		t.Parallel()
		rows := &fake.Rows{
			Data: [][]any{{
				"fact-2", "scope-1", "gen-1", "advisory", "stable-2", "1.0.0",
				"osv", int64(1), "reported", "osv", "src-key", "uri", "rec-2",
				observed, false, raw, "sha-1", "collector-inst-1",
			}},
		}
		if !rows.Next() {
			t.Fatal("rows.Next() = false")
		}
		row, err := supplyevidence.ScanAuthorizedImpactAdvisoryFact(rows)
		if err != nil {
			t.Fatalf("scanAuthorizedImpactAdvisoryFact() error = %v", err)
		}
		if got, ok := row.Envelope.Payload["provider_alert_number"].(int64); !ok || got != wantNum {
			t.Fatalf("payload[provider_alert_number] = %T(%v), want int64(%d)", row.Envelope.Payload["provider_alert_number"], row.Envelope.Payload["provider_alert_number"], wantNum)
		}
	})

	t.Run("supplyChainImpactSupportsDrain.page", func(t *testing.T) {
		t.Parallel()
		rows := &fake.Rows{
			Data: [][]any{{
				"fact-3", "scope-1", "gen-1", "reported", true, raw,
			}},
		}
		drain := supplyfanout.SupplyChainImpactSupportsDrain{}
		_, _, active, err := drain.Page(t.Context(), staticSupplyChainQueryer{rows: rows}, "SELECT 1", nil)
		if err != nil {
			t.Fatalf("drain.Page() error = %v", err)
		}
		if len(active) != 1 {
			t.Fatalf("len(active) = %d, want 1", len(active))
		}
		if got, ok := active[0].Payload["provider_alert_number"].(int64); !ok || got != wantNum {
			t.Fatalf("payload[provider_alert_number] = %T(%v), want int64(%d)", active[0].Payload["provider_alert_number"], active[0].Payload["provider_alert_number"], wantNum)
		}
	})
}
