// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudposture_test

import (
	"context"
	"database/sql"
	"slices"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/cloudposture"
)

// assertFindingPruneSourceServices proves a complete write's prune deletes
// only the listed source services, on both prune statements: nil prunes the
// whole scope and an empty list prunes nothing (eshu-hq/eshu#12543).
// TestCloudPostureStoresLiveRoundTripReplayAndFencing runs it.
func assertFindingPruneSourceServices(ctx context.Context, t *testing.T, database *sql.DB) {
	t.Helper()
	store := cloudposture.NewFindingStore(postgres.SQLDB{DB: database})

	t1 := time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)
	t2 := t1.Add(5 * time.Minute)
	services := []string{"guardduty", "inspector2", "securityhub"}

	for _, tt := range []struct {
		name    string
		account string
		sources []string
		want    []string
	}{
		{name: "one service", account: "111111111111", sources: []string{"guardduty"}, want: []string{"inspector2", "securityhub"}},
		{name: "two services", account: "222222222222", sources: []string{"guardduty", "inspector2"}, want: []string{"securityhub"}},
		{name: "nil prunes the scope", account: "333333333333", sources: nil, want: nil},
		{name: "empty prunes nothing", account: "444444444444", sources: []string{}, want: services},
	} {
		for _, token := range []bool{true, false} {
			fence := "watermark"
			if token {
				fence = "token"
			}
			t.Run(tt.name+" by "+fence, func(t *testing.T) {
				scopeID := "aws:" + tt.account + ":us-east-1:" + fence
				seedCloudPostureScope(ctx, t, database, scopeID, scopeID+"/gen-1", scopeID+"/gen-1", t1)
				prior := make([]cloudposture.FindingRow, 0, len(services))
				for _, svc := range services {
					prior = append(prior, cloudposture.FindingRow{
						Provider: "aws", SourceService: svc, DedupKey: "dk-" + svc,
						AccountID: tt.account, Region: "us-east-1", SeverityLabel: "HIGH",
						RecordState: "ACTIVE", FencingToken: 10, ObservedAt: t1,
					})
				}
				if _, err := store.ReplaceScopeGeneration(ctx, cloudposture.FindingGenerationWrite{
					ScopeID: scopeID, GenerationID: scopeID + "/gen-1", Rows: prior,
				}); err != nil {
					t.Fatalf("seed rows: %v", err)
				}

				seedCloudPostureScope(ctx, t, database, scopeID, scopeID+"/gen-2", scopeID+"/gen-2", t2)
				res, err := store.ReplaceScopeGeneration(ctx, cloudposture.FindingGenerationWrite{
					ScopeID: scopeID, GenerationID: scopeID + "/gen-2", Complete: true,
					HasFencingToken: token, FencingToken: 20, PruneWatermark: t2,
					PruneSourceServices: tt.sources,
				})
				if err != nil {
					t.Fatalf("complete write: %v", err)
				}
				if wantPruned := int64(len(services) - len(tt.want)); res.Pruned != wantPruned {
					t.Fatalf("pruned = %d, want %d", res.Pruned, wantPruned)
				}
				rows, err := store.List(ctx, cloudposture.FindingFilter{ScopeIDs: []string{scopeID}})
				if err != nil {
					t.Fatalf("list: %v", err)
				}
				var kept []string
				for _, row := range rows {
					kept = append(kept, row.SourceService)
				}
				slices.Sort(kept)
				if !slices.Equal(kept, tt.want) {
					t.Fatalf("kept source services = %v, want %v", kept, tt.want)
				}
			})
		}
	}

	assertCustomSlicePrunePreservesSiblingScope(ctx, t, database, store, t1, t2)
}

// assertCustomSlicePrunePreservesSiblingScope proves a custom multi-service
// slice's complete nil-prune write deletes stale rows of that scope only and
// leaves a sibling slice's older rows untouched on both prune statements
// (eshu-hq/eshu#12530).
func assertCustomSlicePrunePreservesSiblingScope(
	ctx context.Context,
	t *testing.T,
	database *sql.DB,
	store *cloudposture.FindingStore,
	t1, t2 time.Time,
) {
	t.Helper()

	for _, fc := range []struct {
		name         string
		account      string
		hasToken     bool
		wantFenceSrc string
	}{
		{
			name:         "token",
			account:      "111111111111",
			hasToken:     true,
			wantFenceSrc: cloudposture.PruneFenceSourceBatch,
		},
		{
			name:         "watermark",
			account:      "555555555555",
			hasToken:     false,
			wantFenceSrc: cloudposture.PruneFenceSourceGenWatermark,
		},
	} {
		t.Run("custom slice nil prune preserves sibling scope by "+fc.name, func(t *testing.T) {
			customScope := "aws:" + fc.account + ":us-east-1:security"
			siblingScope := "aws:" + fc.account + ":us-east-1:inspector2"

			seedCloudPostureScope(ctx, t, database, siblingScope, siblingScope+"/gen-1", siblingScope+"/gen-1", t1)
			siblingRow := cloudposture.FindingRow{
				Provider: "aws", SourceService: "inspector2", DedupKey: "dk-sibling-inspector2",
				FindingID: "f-sibling-inspector2", Title: "Sibling Inspector2 Finding",
				AccountID: fc.account, Region: "us-east-1", SeverityLabel: "HIGH",
				RecordState: "ACTIVE", FencingToken: 10, ObservedAt: t1,
			}
			if res, err := store.ReplaceScopeGeneration(ctx, cloudposture.FindingGenerationWrite{
				ScopeID: siblingScope, GenerationID: siblingScope + "/gen-1",
				Rows: []cloudposture.FindingRow{siblingRow},
			}); err != nil || res.Upserted != 1 {
				t.Fatalf("seed sibling scope: res=%+v err=%v", res, err)
			}

			seedCloudPostureScope(ctx, t, database, customScope, customScope+"/gen-1", customScope+"/gen-1", t1)
			priorCustom := []cloudposture.FindingRow{
				{
					Provider: "aws", SourceService: "config", DedupKey: "dk-config",
					FindingID: "f-stale-config", Title: "Stale Config Finding",
					AccountID: fc.account, Region: "us-east-1", SeverityLabel: "HIGH",
					RecordState: "ACTIVE", FencingToken: 10, ObservedAt: t1,
				},
				{
					Provider: "aws", SourceService: "guardduty", DedupKey: "dk-guardduty",
					FindingID: "f-stale-guardduty", Title: "Stale GuardDuty Finding",
					AccountID: fc.account, Region: "us-east-1", SeverityLabel: "HIGH",
					RecordState: "ACTIVE", FencingToken: 10, ObservedAt: t1,
				},
				{
					Provider: "aws", SourceService: "securityhub", DedupKey: "dk-securityhub",
					FindingID: "f-prior-securityhub", Title: "Prior SecurityHub Finding",
					AccountID: fc.account, Region: "us-east-1", SeverityLabel: "HIGH",
					RecordState: "ACTIVE", FencingToken: 10, ObservedAt: t1,
				},
			}
			if res, err := store.ReplaceScopeGeneration(ctx, cloudposture.FindingGenerationWrite{
				ScopeID: customScope, GenerationID: customScope + "/gen-1",
				Rows: priorCustom,
			}); err != nil || res.Upserted != 3 {
				t.Fatalf("seed custom slice scope: res=%+v err=%v", res, err)
			}

			seedCloudPostureScope(ctx, t, database, customScope, customScope+"/gen-2", customScope+"/gen-2", t2)
			res, err := store.ReplaceScopeGeneration(ctx, cloudposture.FindingGenerationWrite{
				ScopeID:             customScope,
				GenerationID:        customScope + "/gen-2",
				Complete:            true,
				HasFencingToken:     fc.hasToken,
				FencingToken:        20,
				PruneWatermark:      t2,
				PruneSourceServices: nil,
				Rows: []cloudposture.FindingRow{
					{
						Provider: "aws", SourceService: "securityhub", DedupKey: "dk-securityhub",
						FindingID: "f-live-securityhub", Title: "Live SecurityHub Finding",
						AccountID: fc.account, Region: "us-east-1", SeverityLabel: "HIGH",
						RecordState: "ACTIVE", FencingToken: 20, ObservedAt: t2,
					},
				},
			})
			if err != nil {
				t.Fatalf("custom slice complete write: %v", err)
			}
			if res.Upserted != 1 || res.Pruned != 2 ||
				res.PruneStatus != cloudposture.PruneStatusApplied ||
				res.PruneFenceSource != fc.wantFenceSrc {
				t.Fatalf("custom slice write res = %+v, want Upserted=1 Pruned=2 Status=%s FenceSource=%s",
					res, cloudposture.PruneStatusApplied, fc.wantFenceSrc)
			}

			customRows, err := store.List(ctx, cloudposture.FindingFilter{ScopeIDs: []string{customScope}})
			if err != nil {
				t.Fatalf("list custom slice scope: %v", err)
			}
			if len(customRows) != 1 ||
				customRows[0].ScopeID != customScope ||
				customRows[0].SourceService != "securityhub" ||
				customRows[0].DedupKey != "dk-securityhub" ||
				customRows[0].FindingID != "f-live-securityhub" ||
				customRows[0].Title != "Live SecurityHub Finding" ||
				customRows[0].GenerationID != customScope+"/gen-2" ||
				customRows[0].FencingToken != 20 ||
				!customRows[0].ObservedAt.Equal(t2) {
				t.Fatalf("custom slice rows = %+v, want only live securityhub row", customRows)
			}

			siblingRows, err := store.List(ctx, cloudposture.FindingFilter{ScopeIDs: []string{siblingScope}})
			if err != nil {
				t.Fatalf("list sibling scope: %v", err)
			}
			if len(siblingRows) != 1 ||
				siblingRows[0].ScopeID != siblingScope ||
				siblingRows[0].SourceService != "inspector2" ||
				siblingRows[0].DedupKey != "dk-sibling-inspector2" ||
				siblingRows[0].FindingID != "f-sibling-inspector2" ||
				siblingRows[0].Title != "Sibling Inspector2 Finding" ||
				siblingRows[0].GenerationID != siblingScope+"/gen-1" ||
				siblingRows[0].FencingToken != 10 ||
				!siblingRows[0].ObservedAt.Equal(t1) {
				t.Fatalf("sibling scope rows = %+v, want untouched inspector2 row", siblingRows)
			}
		})
	}
}
