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
}
