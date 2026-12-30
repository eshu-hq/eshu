// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudposture_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/cloudposture"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

func TestCloudPostureStoresLiveRoundTripReplayAndFencing(t *testing.T) {
	ctx, database := openCloudPostureProofDB(t)
	sqlDB := postgres.SQLDB{DB: database}

	postureStore := cloudposture.NewPostureStore(sqlDB)
	snapshotStore := cloudposture.NewSnapshotStore(sqlDB)
	findingStore := cloudposture.NewFindingStore(sqlDB)
	taStore := cloudposture.NewTrustedAdvisorStore(sqlDB)
	acctStore := cloudposture.NewAccountMetadataStore(sqlDB)

	scopeID := "aws:cloudposture:111111111111:us-east-1"
	t1 := time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)
	t2 := t1.Add(5 * time.Minute)
	t3 := t2.Add(5 * time.Minute)
	day1 := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	seedCloudPostureScope(ctx, t, database, scopeID, "gen-1", "gen-1", t1)

	t.Run("finding prune limited to source services", func(t *testing.T) {
		assertFindingPruneSourceServices(ctx, t, database)
	})

	t.Run("generation_aware_fencing", func(t *testing.T) { runCloudPostureGenerationFenceLive(ctx, t, database) })

	// 1. PostureStore: round-trip, replay idempotency, complete prune, superseded skip,
	// partial no-prune, non-superseded SQL fencing rejection, and empty complete prune.
	pWrite1 := cloudposture.PostureGenerationWrite{
		ScopeID: scopeID, GenerationID: "gen-1", Complete: true,
		FencingToken: 10, HasFencingToken: true, PruneWatermark: t1,
		Rows: []cloudposture.PostureRow{
			{
				Provider: "aws", SourceService: "inspector2", AccountID: "111111111111", Region: "us-east-1",
				ResourceType: "aws_ec2_instance", ResourceID: "i-0001", ResourceARN: "arn:aws:ec2:us-east-1:111111111111:instance/i-0001",
				Platform: "AMAZON_LINUX_2023", ExposureTier: "internet_exposed", OpenInternetPorts: []int32{443, 8080},
				ScanStatus: "ACTIVE", CriticalCount: 2, HighCount: 4, TotalFindingsCount: 6,
				PublicExploitCount: 1, CriticalWithExploitAndFixCount: 1, FixOSUpdate: 3, FixKernelReboot: 1,
				LastScannedAt: &t1, FencingToken: 10, ObservedAt: t1,
			},
			{
				Provider: "aws", SourceService: "inspector2", AccountID: "111111111111", Region: "us-east-1",
				ResourceType: "aws_ecr_image", ResourceID: "sha256:aaa111", ImageDigest: "sha256:aaa111",
				ImageTags: []string{"v1.0.0", "latest"}, RepositoryName: "payments/api", Platform: "LINUX_AMD64",
				ScanStatus: "ACTIVE", CriticalCount: 1, TotalFindingsCount: 1,
				FencingToken: 10, ObservedAt: t1,
			},
		},
	}
	res1, err := postureStore.ReplaceScopeGeneration(ctx, pWrite1)
	if err != nil || res1.Upserted != 2 || res1.Pruned != 0 {
		t.Fatalf("posture gen-1 res=%+v err=%v", res1, err)
	}
	// Replay idempotency
	if replay, err := postureStore.ReplaceScopeGeneration(ctx, pWrite1); err != nil || replay.Upserted != 2 || replay.Pruned != 0 {
		t.Fatalf("posture replay res=%+v err=%v", replay, err)
	}
	// Complete gen-2 drops sha256:aaa111 -> pruned
	seedCloudPostureScope(ctx, t, database, scopeID, "gen-2", "gen-2", t2)
	pWrite2 := cloudposture.PostureGenerationWrite{
		ScopeID: scopeID, GenerationID: "gen-2", Complete: true,
		FencingToken: 20, HasFencingToken: true, PruneWatermark: t2,
		Rows: []cloudposture.PostureRow{
			{
				Provider: "aws", SourceService: "inspector2", AccountID: "111111111111", Region: "us-east-1",
				ResourceType: "aws_ec2_instance", ResourceID: "i-0001", Platform: "AMAZON_LINUX_2023",
				ExposureTier: "internet_exposed", OpenInternetPorts: []int32{443},
				ScanStatus: "ACTIVE", CriticalCount: 1, TotalFindingsCount: 1,
				FencingToken: 20, ObservedAt: t2,
			},
		},
	}
	res2, err := postureStore.ReplaceScopeGeneration(ctx, pWrite2)
	if err != nil || res2.Upserted != 1 || res2.Pruned != 1 || res2.PruneStatus != cloudposture.PruneStatusApplied {
		t.Fatalf("posture gen-2 res=%+v err=%v", res2, err)
	}
	// Late superseded retry of gen-1 skipped
	if stale, err := postureStore.ReplaceScopeGeneration(ctx, pWrite1); err != nil || !stale.Superseded {
		t.Fatalf("posture stale res=%+v err=%v", stale, err)
	}
	// (a) Partial write (Complete: false) preserves existing rows without pruning.
	pPartial, err := postureStore.ReplaceScopeGeneration(ctx, cloudposture.PostureGenerationWrite{
		ScopeID: scopeID, GenerationID: "gen-2", Complete: false,
		FencingToken: 20, HasFencingToken: true, PruneWatermark: t2,
		Rows: []cloudposture.PostureRow{
			{
				Provider: "aws", SourceService: "inspector2", AccountID: "111111111111", Region: "us-east-1",
				ResourceType: "aws_ec2_instance", ResourceID: "i-0002", Platform: "AMAZON_LINUX_2023",
				ScanStatus: "ACTIVE", CriticalCount: 0, HighCount: 2, TotalFindingsCount: 2,
				FencingToken: 20, ObservedAt: t2,
			},
		},
	})
	if err != nil || pPartial.Upserted != 1 || pPartial.Pruned != 0 || pPartial.PruneStatus != cloudposture.PruneStatusNotComplete {
		t.Fatalf("posture partial write res=%+v err=%v", pPartial, err)
	}
	postures, err := postureStore.List(ctx, cloudposture.PostureFilter{AccountID: "111111111111", Limit: 10})
	if err != nil || len(postures) != 2 || postures[0].ResourceID != "i-0001" || postures[1].ResourceID != "i-0002" {
		t.Fatalf("posture List after partial = %+v err=%v", postures, err)
	}
	// (b) Non-superseded active-generation SQL fencing rejection:
	// lower FencingToken AND equal FencingToken with earlier ObservedAt must skip via ON CONFLICT WHERE.
	lowerTok, err := postureStore.ReplaceScopeGeneration(ctx, cloudposture.PostureGenerationWrite{
		ScopeID: scopeID, GenerationID: "gen-2", Complete: false,
		Rows: []cloudposture.PostureRow{
			{
				Provider: "aws", SourceService: "inspector2", AccountID: "111111111111", Region: "us-east-1",
				ResourceType: "aws_ec2_instance", ResourceID: "i-0001", ScanStatus: "INACTIVE",
				CriticalCount: 99, TotalFindingsCount: 99, FencingToken: 19, ObservedAt: t3,
			},
		},
	})
	if err != nil || lowerTok.Superseded || lowerTok.Upserted != 0 || lowerTok.StaleSkipped != 1 {
		t.Fatalf("posture lower-token active write res=%+v err=%v, want Upserted=0 StaleSkipped=1", lowerTok, err)
	}
	earlierObs, err := postureStore.ReplaceScopeGeneration(ctx, cloudposture.PostureGenerationWrite{
		ScopeID: scopeID, GenerationID: "gen-2", Complete: false,
		Rows: []cloudposture.PostureRow{
			{
				Provider: "aws", SourceService: "inspector2", AccountID: "111111111111", Region: "us-east-1",
				ResourceType: "aws_ec2_instance", ResourceID: "i-0001", ScanStatus: "INACTIVE",
				CriticalCount: 88, TotalFindingsCount: 88, FencingToken: 20, ObservedAt: t2.Add(-time.Second),
			},
		},
	})
	if err != nil || earlierObs.Superseded || earlierObs.Upserted != 0 || earlierObs.StaleSkipped != 1 {
		t.Fatalf("posture equal-token earlier-observed active write res=%+v err=%v, want Upserted=0 StaleSkipped=1", earlierObs, err)
	}
	postures, err = postureStore.List(ctx, cloudposture.PostureFilter{AccountID: "111111111111", Limit: 10})
	// Exposure columns are seeded on insert only (gen-1: [443, 8080]); the gen-2
	// conflict update never rewrites them because ReconcileExposure owns them.
	if err != nil || len(postures) != 2 || postures[0].CriticalCount != 1 || postures[0].ScanStatus != "ACTIVE" ||
		!slices.Equal(postures[0].OpenInternetPorts, []int32{443, 8080}) {
		t.Fatalf("posture row mutated after stale active writes: %+v err=%v", postures, err)
	}
	// (c) Empty Complete: true write prunes all older rows cleanly via UNNEST('{}'::text[], ...).
	emptyScope := "aws:cloudposture:empty-prune:us-east-1"
	seedCloudPostureScope(ctx, t, database, emptyScope, "empty-gen-1", "empty-gen-1", t1)
	if res, err := postureStore.ReplaceScopeGeneration(ctx, cloudposture.PostureGenerationWrite{
		ScopeID: emptyScope, GenerationID: "empty-gen-1", Complete: true,
		FencingToken: 10, HasFencingToken: true, PruneWatermark: t1,
		Rows: []cloudposture.PostureRow{
			{
				Provider: "aws", SourceService: "inspector2", AccountID: "333333333333", Region: "us-east-1",
				ResourceType: "aws_ec2_instance", ResourceID: "i-empty-1", ScanStatus: "ACTIVE", FencingToken: 10, ObservedAt: t1,
			},
			{
				Provider: "aws", SourceService: "inspector2", AccountID: "333333333333", Region: "us-east-1",
				ResourceType: "aws_ec2_instance", ResourceID: "i-empty-2", ScanStatus: "ACTIVE", FencingToken: 10, ObservedAt: t1,
			},
		},
	}); err != nil || res.Upserted != 2 {
		t.Fatalf("emptyScope seed res=%+v err=%v", res, err)
	}
	seedCloudPostureScope(ctx, t, database, emptyScope, "empty-gen-2", "empty-gen-2", t2)
	emptyRes, err := postureStore.ReplaceScopeGeneration(ctx, cloudposture.PostureGenerationWrite{
		ScopeID: emptyScope, GenerationID: "empty-gen-2", Complete: true,
		FencingToken: 20, HasFencingToken: true, PruneWatermark: t2,
		Rows: nil,
	})
	if err != nil || emptyRes.Upserted != 0 || emptyRes.Pruned != 2 || emptyRes.PruneStatus != cloudposture.PruneStatusApplied {
		t.Fatalf("empty complete write res=%+v err=%v, want Upserted=0 Pruned=2", emptyRes, err)
	}
	if rem, err := postureStore.List(ctx, cloudposture.PostureFilter{ScopeIDs: []string{emptyScope}, Limit: 10}); err != nil || len(rem) != 0 {
		t.Fatalf("emptyScope remaining rows = %+v err=%v, want 0", rem, err)
	}

	// 2. SnapshotStore: immutable daily snapshot insert (ON CONFLICT DO NOTHING) with
	// full PK (provider, source_service, finding_key) + truncated + last_scanned_at.
	fixTrue := true
	exploitTrue := true
	nSnap1, err := snapshotStore.InsertSnapshots(ctx, []cloudposture.SnapshotRow{
		{
			ScopeID: scopeID, SnapshotDate: day1, Provider: "aws", SourceService: "inspector2",
			AccountID: "111111111111", Region: "us-east-1",
			ResourceType: "aws_ec2_instance", ResourceID: "i-0001", CVEID: "CVE-2026-0001",
			PackageName: "openssl", FindingKey: "fk-v1",
			InstalledVersion: "3.0.11", FixedVersion: "3.0.13", ScanStatus: "ACTIVE", Truncated: true,
			ResourceActive: true, SeverityLabel: "CRITICAL", FixAvailable: &fixTrue, ExploitAvailable: &exploitTrue,
			Platform: "AMAZON_LINUX_2023", GenerationID: "gen-2", LastScannedAt: &t1,
		},
		// Distinct finding_key for same CVE/package on same resource must coexist cleanly.
		{
			ScopeID: scopeID, SnapshotDate: day1, Provider: "aws", SourceService: "inspector2",
			AccountID: "111111111111", Region: "us-east-1",
			ResourceType: "aws_ec2_instance", ResourceID: "i-0001", CVEID: "CVE-2026-0001",
			PackageName: "openssl", FindingKey: "fk-v2",
			InstalledVersion: "3.0.12", FixedVersion: "3.0.13", ScanStatus: "ACTIVE", Truncated: false,
			ResourceActive: true, SeverityLabel: "HIGH", GenerationID: "gen-2", LastScannedAt: &t2,
		},
	})
	if err != nil || nSnap1 != 2 {
		t.Fatalf("InsertSnapshots first n=%d err=%v, want 2", nSnap1, err)
	}
	// Duplicate insert for exact same full PK with altered severity MUST do nothing (immutability!)
	nSnap2, err := snapshotStore.InsertSnapshots(ctx, []cloudposture.SnapshotRow{
		{
			ScopeID: scopeID, SnapshotDate: day1, Provider: "aws", SourceService: "inspector2",
			AccountID: "111111111111", Region: "us-east-1",
			ResourceType: "aws_ec2_instance", ResourceID: "i-0001", CVEID: "CVE-2026-0001",
			PackageName: "openssl", FindingKey: "fk-v1",
			ScanStatus: "INACTIVE", ResourceActive: false, SeverityLabel: "LOW", GenerationID: "gen-2",
		},
	})
	if err != nil || nSnap2 != 0 {
		t.Fatalf("InsertSnapshots duplicate n=%d err=%v, want 0", nSnap2, err)
	}
	snaps, err := snapshotStore.ListByDate(ctx, cloudposture.SnapshotFilter{
		SnapshotDate: day1, AccountID: "111111111111", FindingKey: "fk-v1", Limit: 10,
	})
	if err != nil || len(snaps) != 1 || snaps[0].SeverityLabel != "CRITICAL" || !snaps[0].ResourceActive ||
		!snaps[0].Truncated || snaps[0].LastScannedAt == nil || !snaps[0].LastScannedAt.Equal(t1) {
		t.Fatalf("ListByDate = %+v err=%v", snaps, err)
	}
	dates, err := snapshotStore.ListDates(ctx, []string{scopeID}, "111111111111", 10)
	if err != nil || len(dates) != 1 || dates[0].Format("2006-01-02") != "2026-12-10" {
		t.Fatalf("ListDates = %+v err=%v", dates, err)
	}

	// 3. FindingStore: round-trip + complete-generation prune (d)
	score := 9.8
	epss := 0.9412345
	fRes1, err := findingStore.ReplaceScopeGeneration(ctx, cloudposture.FindingGenerationWrite{
		ScopeID: scopeID, GenerationID: "gen-2", Complete: true,
		FencingToken: 20, HasFencingToken: true, PruneWatermark: t2,
		Rows: []cloudposture.FindingRow{
			{
				Provider: "aws", SourceService: "inspector2", DedupKey: "insp:f-1",
				FindingID: "f-1", FindingType: "PACKAGE_VULNERABILITY", Title: "OpenSSL RCE",
				AccountID: "111111111111", Region: "us-east-1", ResourceType: "aws_ec2_instance", ResourceID: "i-0001",
				CVEID: "CVE-2026-0001", PackageName: "openssl", InstalledVersion: "3.0.11", FixedVersion: "3.0.13",
				RemediationAction: "Upgrade openssl", SeverityLabel: "CRITICAL", SeverityScore: &score,
				FixAvailable: &fixTrue, ExploitAvailable: &exploitTrue, EPSSScore: &epss,
				RecordState: "ACTIVE", FirstSeenAt: &t1, LastSeenAt: &t2, FencingToken: 20, ObservedAt: t2,
			},
			{
				Provider: "aws", SourceService: "inspector2", DedupKey: "insp:f-2",
				FindingID: "f-2", FindingType: "PACKAGE_VULNERABILITY", Title: "Stale Finding",
				AccountID: "111111111111", Region: "us-east-1", ResourceType: "aws_ec2_instance", ResourceID: "i-0001",
				CVEID: "CVE-2026-0002", PackageName: "zlib", SeverityLabel: "HIGH",
				RecordState: "ACTIVE", FencingToken: 20, ObservedAt: t2,
			},
		},
	})
	if err != nil || fRes1.Upserted != 2 {
		t.Fatalf("FindingStore seed write res=%+v err=%v", fRes1, err)
	}
	fRes2, err := findingStore.ReplaceScopeGeneration(ctx, cloudposture.FindingGenerationWrite{
		ScopeID: scopeID, GenerationID: "gen-2", Complete: true,
		FencingToken: 25, HasFencingToken: true, PruneWatermark: t3,
		Rows: []cloudposture.FindingRow{
			{
				Provider: "aws", SourceService: "inspector2", DedupKey: "insp:f-1",
				FindingID: "f-1", FindingType: "PACKAGE_VULNERABILITY", Title: "OpenSSL RCE",
				AccountID: "111111111111", Region: "us-east-1", ResourceType: "aws_ec2_instance", ResourceID: "i-0001",
				CVEID: "CVE-2026-0001", PackageName: "openssl", InstalledVersion: "3.0.11", FixedVersion: "3.0.13",
				RemediationAction: "Upgrade openssl", SeverityLabel: "CRITICAL", SeverityScore: &score,
				FixAvailable: &fixTrue, ExploitAvailable: &exploitTrue, EPSSScore: &epss,
				RecordState: "ACTIVE", FirstSeenAt: &t1, LastSeenAt: &t3, FencingToken: 25, ObservedAt: t3,
			},
		},
	})
	if err != nil || fRes2.Upserted != 1 || fRes2.Pruned != 1 || fRes2.PruneStatus != cloudposture.PruneStatusApplied {
		t.Fatalf("FindingStore prune res=%+v err=%v, want Upserted=1 Pruned=1", fRes2, err)
	}
	findings, err := findingStore.List(ctx, cloudposture.FindingFilter{ScopeIDs: []string{scopeID}, Limit: 10})
	if err != nil || len(findings) != 1 || findings[0].DedupKey != "insp:f-1" || findings[0].EPSSScore == nil || *findings[0].EPSSScore != epss {
		t.Fatalf("FindingStore List after prune = %+v err=%v", findings, err)
	}

	// 4. TrustedAdvisorStore: checks + resources round-trip, exclusion filter, and prunes (d)
	if res, err := taStore.ReplaceChecksScopeGeneration(ctx, cloudposture.TrustedAdvisorCheckGenerationWrite{
		ScopeID: scopeID, GenerationID: "gen-2", Complete: true,
		FencingToken: 20, HasFencingToken: true, PruneWatermark: t2,
		Rows: []cloudposture.TrustedAdvisorCheckRow{
			{
				Provider: "aws", DedupKey: "ta:chk-1", AccountID: "111111111111", CheckID: "chk-1",
				Name: "S3 Bucket Permissions", Status: "ERROR", Source: "ta_check", AWSService: "s3",
				Pillars: []string{"security"}, RecommendedAction: "Block public access",
				ErrorCount: 1, FencingToken: 20, ObservedAt: t2,
			},
			{
				Provider: "aws", DedupKey: "ta:chk-2", AccountID: "111111111111", CheckID: "chk-2",
				Name: "Stale Check", Status: "WARNING", Source: "ta_check", AWSService: "ec2",
				FencingToken: 20, ObservedAt: t2,
			},
		},
	}); err != nil || res.Upserted != 2 {
		t.Fatalf("ReplaceChecksScopeGeneration seed res=%+v err=%v", res, err)
	}
	if res, err := taStore.ReplaceChecksScopeGeneration(ctx, cloudposture.TrustedAdvisorCheckGenerationWrite{
		ScopeID: scopeID, GenerationID: "gen-2", Complete: true,
		FencingToken: 25, HasFencingToken: true, PruneWatermark: t3,
		Rows: []cloudposture.TrustedAdvisorCheckRow{
			{
				Provider: "aws", DedupKey: "ta:chk-1", AccountID: "111111111111", CheckID: "chk-1",
				Name: "S3 Bucket Permissions", Status: "ERROR", Source: "ta_check", AWSService: "s3",
				Pillars: []string{"security"}, RecommendedAction: "Block public access",
				ErrorCount: 1, FencingToken: 25, ObservedAt: t3,
			},
		},
	}); err != nil || res.Upserted != 1 || res.Pruned != 1 || res.PruneStatus != cloudposture.PruneStatusApplied {
		t.Fatalf("ReplaceChecksScopeGeneration prune res=%+v err=%v", res, err)
	}
	taChecks, err := taStore.ListChecks(ctx, cloudposture.TrustedAdvisorCheckFilter{AccountID: "111111111111", Limit: 10})
	if err != nil || len(taChecks) != 1 || taChecks[0].CheckID != "chk-1" {
		t.Fatalf("ListChecks after prune = %+v err=%v", taChecks, err)
	}

	if res, err := taStore.ReplaceResourcesScopeGeneration(ctx, cloudposture.TrustedAdvisorResourceGenerationWrite{
		ScopeID: scopeID, GenerationID: "gen-2", Complete: true,
		FencingToken: 20, HasFencingToken: true, PruneWatermark: t2,
		Rows: []cloudposture.TrustedAdvisorResourceRow{
			{
				Provider: "aws", DedupKey: "ta-res:1", AccountID: "111111111111", CheckID: "chk-1",
				ResourceID: "res-1", TargetResourceID: "example-bucket", ResourceARN: "arn:aws:s3:::example-bucket",
				Status: "ERROR", Source: "ta_check", AWSService: "s3", IsExcluded: false,
				Metadata: map[string]string{"region": "us-east-1"}, FencingToken: 20, ObservedAt: t2,
			},
			{
				Provider: "aws", DedupKey: "ta-res:2", AccountID: "111111111111", CheckID: "chk-1",
				ResourceID: "res-2", TargetResourceID: "excluded-bucket", Status: "WARNING",
				Source: "ta_check", AWSService: "s3", IsExcluded: true, FencingToken: 20, ObservedAt: t2,
			},
			{
				Provider: "aws", DedupKey: "ta-res:3", AccountID: "111111111111", CheckID: "chk-1",
				ResourceID: "res-3", TargetResourceID: "stale-bucket", Status: "WARNING",
				Source: "ta_check", AWSService: "s3", IsExcluded: false, FencingToken: 20, ObservedAt: t2,
			},
		},
	}); err != nil || res.Upserted != 3 {
		t.Fatalf("ReplaceResourcesScopeGeneration seed res=%+v err=%v", res, err)
	}
	if res, err := taStore.ReplaceResourcesScopeGeneration(ctx, cloudposture.TrustedAdvisorResourceGenerationWrite{
		ScopeID: scopeID, GenerationID: "gen-2", Complete: true,
		FencingToken: 25, HasFencingToken: true, PruneWatermark: t3,
		Rows: []cloudposture.TrustedAdvisorResourceRow{
			{
				Provider: "aws", DedupKey: "ta-res:1", AccountID: "111111111111", CheckID: "chk-1",
				ResourceID: "res-1", TargetResourceID: "example-bucket", ResourceARN: "arn:aws:s3:::example-bucket",
				Status: "ERROR", Source: "ta_check", AWSService: "s3", IsExcluded: false,
				Metadata: map[string]string{"region": "us-east-1"}, FencingToken: 25, ObservedAt: t3,
			},
			{
				Provider: "aws", DedupKey: "ta-res:2", AccountID: "111111111111", CheckID: "chk-1",
				ResourceID: "res-2", TargetResourceID: "excluded-bucket", Status: "WARNING",
				Source: "ta_check", AWSService: "s3", IsExcluded: true, FencingToken: 25, ObservedAt: t3,
			},
		},
	}); err != nil || res.Upserted != 2 || res.Pruned != 1 || res.PruneStatus != cloudposture.PruneStatusApplied {
		t.Fatalf("ReplaceResourcesScopeGeneration prune res=%+v err=%v", res, err)
	}
	taResourcesActive, err := taStore.ListResources(ctx, cloudposture.TrustedAdvisorResourceFilter{AccountID: "111111111111", CheckID: "chk-1", Limit: 10})
	if err != nil || len(taResourcesActive) != 1 || taResourcesActive[0].ResourceID != "res-1" {
		t.Fatalf("ListResources(active) = %+v err=%v", taResourcesActive, err)
	}
	taResourcesAll, err := taStore.ListResources(ctx, cloudposture.TrustedAdvisorResourceFilter{AccountID: "111111111111", CheckID: "chk-1", IncludeExcluded: true, Limit: 10})
	if err != nil || len(taResourcesAll) != 2 {
		t.Fatalf("ListResources(all) = %+v err=%v", taResourcesAll, err)
	}

	// 5. AccountMetadataStore: deterministic classification, prune (d), empty-ID guard,
	// and multi-scope freshness ordering (F2).
	if res, err := acctStore.ReplaceScopeGeneration(ctx, cloudposture.AccountMetadataGenerationWrite{
		ScopeID: scopeID, GenerationID: "gen-2", Complete: true,
		FencingToken: 20, HasFencingToken: true, PruneWatermark: t2,
		Rows: []cloudposture.AccountMetadataRow{
			{Provider: "aws", AccountID: "111111111111", Alias: "acme-prod-payments", OrgUnitID: "ou-prod", OrgUnitPath: "/Root/Prod", Status: "ACTIVE", FencingToken: 20, ObservedAt: t2},
			{Provider: "aws", AccountID: "222222222222", Alias: "acme-non-prod-payments", OrgUnitID: "ou-np", OrgUnitPath: "/Root/Non-Prod", Status: "ACTIVE", FencingToken: 20, ObservedAt: t2},
		},
	}); err != nil || res.Upserted != 2 {
		t.Fatalf("AccountMetadataStore seed write res=%+v err=%v", res, err)
	}
	if res, err := acctStore.ReplaceScopeGeneration(ctx, cloudposture.AccountMetadataGenerationWrite{
		ScopeID: scopeID, GenerationID: "gen-2", Complete: true,
		FencingToken: 25, HasFencingToken: true, PruneWatermark: t3,
		Rows: []cloudposture.AccountMetadataRow{
			{Provider: "aws", AccountID: "222222222222", Alias: "acme-non-prod-payments", OrgUnitID: "ou-np", OrgUnitPath: "/Root/Non-Prod", Status: "ACTIVE", FencingToken: 25, ObservedAt: t3},
		},
	}); err != nil || res.Upserted != 1 || res.Pruned != 1 || res.PruneStatus != cloudposture.PruneStatusApplied {
		t.Fatalf("AccountMetadataStore prune res=%+v err=%v", res, err)
	}
	// Empty / whitespace accountID MUST return found=false even when rows exist.
	for _, blank := range []string{"", "   "} {
		if got, found, err := acctStore.GetByAccountID(ctx, []string{scopeID}, "aws", blank); err != nil || found || got.AccountID != "" {
			t.Fatalf("GetByAccountID(%q) = (%+v, %v, %v), want (zero, false, nil)", blank, got, found, err)
		}
	}
	// Multi-scope lookup ranks by freshness first (#13563): a newer healthy
	// scope row (fencing_token=1) beats an older retried scope row
	// (fencing_token=2), because fencing_token resets to 1 per generation
	// and is not comparable across scopes. Order: observed_at DESC,
	// fencing_token DESC, generation_id COLLATE "C" DESC, scope_id ASC.
	scopeA := "aws:cloudposture:acct-fresh-a"
	scopeB := "aws:cloudposture:acct-fresh-b"
	scopeC := "aws:cloudposture:acct-fresh-c"
	seedCloudPostureScope(ctx, t, database, scopeA, "acct-a-gen-1", "acct-a-gen-1", t2)
	seedCloudPostureScope(ctx, t, database, scopeB, "acct-b-gen-1", "acct-b-gen-1", t1)
	seedCloudPostureScope(ctx, t, database, scopeC, "acct-c-gen-1", "acct-c-gen-1", t2)
	if _, err := acctStore.ReplaceScopeGeneration(ctx, cloudposture.AccountMetadataGenerationWrite{
		ScopeID: scopeA, GenerationID: "acct-a-gen-1", Complete: true, FencingToken: 1, HasFencingToken: true, PruneWatermark: t2,
		Rows: []cloudposture.AccountMetadataRow{
			{Provider: "aws", AccountID: "999999999999", Alias: "acme-newer-token1", Environment: cloudposture.AccountEnvProd, FencingToken: 1, ObservedAt: t2},
		},
	}); err != nil {
		t.Fatalf("seed scopeA account: %v", err)
	}
	if _, err := acctStore.ReplaceScopeGeneration(ctx, cloudposture.AccountMetadataGenerationWrite{
		ScopeID: scopeB, GenerationID: "acct-b-gen-1", Complete: true, FencingToken: 2, HasFencingToken: true, PruneWatermark: t1,
		Rows: []cloudposture.AccountMetadataRow{
			{Provider: "aws", AccountID: "999999999999", Alias: "acme-older-token2", Environment: cloudposture.AccountEnvNonProd, FencingToken: 2, ObservedAt: t1},
		},
	}); err != nil {
		t.Fatalf("seed scopeB account: %v", err)
	}
	acct, found, err := acctStore.GetByAccountID(ctx, []string{scopeA, scopeB}, "aws", "999999999999")
	if err != nil || !found || acct.ScopeID != scopeA || acct.Alias != "acme-newer-token1" {
		t.Fatalf("GetByAccountID(newer token1 beats older token2) = %+v found=%v err=%v, want scopeA", acct, found, err)
	}
	// Tie on observed_at -> higher fencing_token wins.
	if _, err := acctStore.ReplaceScopeGeneration(ctx, cloudposture.AccountMetadataGenerationWrite{
		ScopeID: scopeC, GenerationID: "acct-c-gen-1", Complete: true, FencingToken: 2, HasFencingToken: true, PruneWatermark: t2,
		Rows: []cloudposture.AccountMetadataRow{
			{Provider: "aws", AccountID: "999999999999", Alias: "acme-same-obs-higher-token", Environment: cloudposture.AccountEnvNonProd, FencingToken: 2, ObservedAt: t2},
		},
	}); err != nil {
		t.Fatalf("seed scopeC account: %v", err)
	}
	acct, found, err = acctStore.GetByAccountID(ctx, []string{scopeA, scopeB, scopeC}, "aws", "999999999999")
	if err != nil || !found || acct.ScopeID != scopeC || acct.Alias != "acme-same-obs-higher-token" {
		t.Fatalf("GetByAccountID(same observed_at token tiebreak) = %+v found=%v err=%v, want scopeC", acct, found, err)
	}
	// Tie on observed_at and fencing_token -> generation_id COLLATE "C" DESC
	// wins before scope_id ASC (scopeD sorts after scopeC by scope_id).
	scopeD := "aws:cloudposture:acct-fresh-d"
	seedCloudPostureScope(ctx, t, database, scopeD, "acct-d-gen-1", "acct-d-gen-1", t2)
	if _, err := acctStore.ReplaceScopeGeneration(ctx, cloudposture.AccountMetadataGenerationWrite{
		ScopeID: scopeD, GenerationID: "acct-d-gen-1", Complete: true, FencingToken: 2, HasFencingToken: true, PruneWatermark: t2,
		Rows: []cloudposture.AccountMetadataRow{
			{Provider: "aws", AccountID: "999999999999", Alias: "acme-same-obs-token-higher-gen", Environment: cloudposture.AccountEnvProd, FencingToken: 2, ObservedAt: t2},
		},
	}); err != nil {
		t.Fatalf("seed scopeD account: %v", err)
	}
	acct, found, err = acctStore.GetByAccountID(ctx, []string{scopeA, scopeB, scopeC, scopeD}, "aws", "999999999999")
	if err != nil || !found || acct.ScopeID != scopeD || acct.Alias != "acme-same-obs-token-higher-gen" {
		t.Fatalf("GetByAccountID(generation_id tiebreak) = %+v found=%v err=%v, want scopeD", acct, found, err)
	}

	// (e) Concurrent goroutines calling ReplaceScopeGeneration on the same scope_id under -race
	// exercising pg_advisory_xact_lock with zero errors or deadlocks.
	t.Run("concurrent_same_scope_writers", func(t *testing.T) {
		concScope := "aws:cloudposture:concurrent-lock"
		seedCloudPostureScope(ctx, t, database, concScope, "conc-gen-1", "conc-gen-1", t1)
		const workers = 8
		errs := make([]error, workers)
		var wg sync.WaitGroup
		start := make(chan struct{})
		for w := 0; w < workers; w++ {
			w := w
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				tok := int64(w + 1)
				obs := t1.Add(time.Duration(w) * time.Second)
				_, errs[w] = postureStore.ReplaceScopeGeneration(ctx, cloudposture.PostureGenerationWrite{
					ScopeID: concScope, GenerationID: "conc-gen-1", Complete: w%2 == 0,
					FencingToken: tok, HasFencingToken: true, PruneWatermark: obs,
					Rows: []cloudposture.PostureRow{
						{
							Provider: "aws", SourceService: "inspector2", AccountID: "444444444444", Region: "us-east-1",
							ResourceType: "aws_ec2_instance", ResourceID: "i-shared",
							ScanStatus: "ACTIVE", CriticalCount: tok, TotalFindingsCount: tok,
							FencingToken: tok, ObservedAt: obs,
						},
						{
							Provider: "aws", SourceService: "inspector2", AccountID: "444444444444", Region: "us-east-1",
							ResourceType: "aws_ec2_instance", ResourceID: fmt.Sprintf("i-worker-%d", w),
							ScanStatus: "ACTIVE", CriticalCount: tok, TotalFindingsCount: tok,
							FencingToken: tok, ObservedAt: obs,
						},
					},
				})
			}()
		}
		close(start)
		wg.Wait()
		for w, wErr := range errs {
			if wErr != nil {
				t.Fatalf("concurrent worker %d error: %v", w, wErr)
			}
		}
		rows, err := postureStore.List(ctx, cloudposture.PostureFilter{ScopeIDs: []string{concScope}, Limit: 20})
		if err != nil {
			t.Fatalf("list after concurrent writes: %v", err)
		}
		var shared *cloudposture.PostureRow
		for i := range rows {
			if rows[i].ResourceID == "i-shared" {
				shared = &rows[i]
				break
			}
		}
		if shared == nil || shared.FencingToken != workers || shared.CriticalCount != workers {
			t.Fatalf("shared row after concurrent fenced writes = %+v, want FencingToken=%d CriticalCount=%d", shared, workers, workers)
		}
	})

	// 5b. Extended read filters, posture Count/Rollup (including multi-scope env
	// observed_at freshness), and Trusted Advisor CountChecks/CountResources/ListChecks(Category).
	t.Run("rollups_counts_and_extended_filters", func(t *testing.T) {
		rScope1 := "aws:cloudposture:rollup-s1"
		rScope2 := "aws:cloudposture:rollup-s2"
		seedCloudPostureScope(ctx, t, database, rScope1, "r-gen-1", "r-gen-1", t1)
		seedCloudPostureScope(ctx, t, database, rScope2, "r-gen-2", "r-gen-2", t2)

		// Account 555555555555: older retried row (fencing_token=2, NON-PROD,
		// t1) in rScope1 vs newer healthy row (fencing_token=1, PROD, t2) in
		// rScope2 -> PROD MUST win the LATERAL join by observed_at (#13563).
		if _, err := acctStore.ReplaceScopeGeneration(ctx, cloudposture.AccountMetadataGenerationWrite{
			ScopeID: rScope1, GenerationID: "r-gen-1", Complete: true, FencingToken: 2, HasFencingToken: true, PruneWatermark: t1,
			Rows: []cloudposture.AccountMetadataRow{
				{Provider: "aws", AccountID: "555555555555", Alias: "acme-stale-np", Environment: cloudposture.AccountEnvNonProd, FencingToken: 2, ObservedAt: t1},
			},
		}); err != nil {
			t.Fatalf("seed rScope1 acct: %v", err)
		}
		if _, err := acctStore.ReplaceScopeGeneration(ctx, cloudposture.AccountMetadataGenerationWrite{
			ScopeID: rScope2, GenerationID: "r-gen-2", Complete: true, FencingToken: 1, HasFencingToken: true, PruneWatermark: t2,
			Rows: []cloudposture.AccountMetadataRow{
				{Provider: "aws", AccountID: "555555555555", Alias: "acme-prod-core", Environment: cloudposture.AccountEnvProd, FencingToken: 1, ObservedAt: t2},
				{Provider: "aws", AccountID: "666666666666", Alias: "acme-dev", Environment: cloudposture.AccountEnvNonProd, FencingToken: 1, ObservedAt: t2},
			},
		}); err != nil {
			t.Fatalf("seed rScope2 acct: %v", err)
		}

		if _, err := postureStore.ReplaceScopeGeneration(ctx, cloudposture.PostureGenerationWrite{
			ScopeID: rScope1, GenerationID: "r-gen-1", Complete: true, FencingToken: 40, HasFencingToken: true, PruneWatermark: t1,
			Rows: []cloudposture.PostureRow{
				{
					Provider: "aws", SourceService: "inspector2", AccountID: "555555555555", Region: "us-east-1",
					ResourceType: "aws_ec2_instance", ResourceID: "i-eol-exp", Platform: "UBUNTU_20_04", EOLStatus: "EOL",
					ScanStatus: "ACTIVE", CriticalCount: 3, HighCount: 2, TotalFindingsCount: 5,
					PublicExploitCount: 2, FixOSUpdate: 1, FencingToken: 40, ObservedAt: t1,
				},
			},
		}); err != nil {
			t.Fatalf("seed rScope1 posture: %v", err)
		}
		if _, err := postureStore.ReplaceScopeGeneration(ctx, cloudposture.PostureGenerationWrite{
			ScopeID: rScope2, GenerationID: "r-gen-2", Complete: true, FencingToken: 10, HasFencingToken: true, PruneWatermark: t2,
			Rows: []cloudposture.PostureRow{
				{
					Provider: "aws", SourceService: "inspector2", AccountID: "666666666666", Region: "us-east-1",
					ResourceType: "aws_ec2_instance", ResourceID: "i-ok-nofix", Platform: "AMAZON_LINUX_2023", EOLStatus: "SUPPORTED",
					ScanStatus: "ACTIVE", CriticalCount: 0, HighCount: 1, TotalFindingsCount: 1,
					PublicExploitCount: 0, NoFixYet: 1, FencingToken: 10, ObservedAt: t2,
				},
			},
		}); err != nil {
			t.Fatalf("seed rScope2 posture: %v", err)
		}

		bothScopes := []string{rScope1, rScope2}
		yes, no := true, false
		filtered, err := postureStore.List(ctx, cloudposture.PostureFilter{
			ScopeIDs:         bothScopes,
			Environment:      "PROD",
			EOLOnly:          true,
			HasPublicExploit: &yes,
			FixAvailable:     &yes,
			Limit:            10,
		})
		if err != nil || len(filtered) != 1 || filtered[0].ResourceID != "i-eol-exp" {
			t.Fatalf("PostureStore.List(extended) = %+v err=%v, want [i-eol-exp]", filtered, err)
		}
		noFixRows, err := postureStore.List(ctx, cloudposture.PostureFilter{
			ScopeIDs:         bothScopes,
			Environment:      "NON-PROD",
			HasPublicExploit: &no,
			FixAvailable:     &no,
			Limit:            10,
		})
		if err != nil || len(noFixRows) != 1 || noFixRows[0].ResourceID != "i-ok-nofix" {
			t.Fatalf("PostureStore.List(non-prod, no-fix) = %+v err=%v, want [i-ok-nofix]", noFixRows, err)
		}

		totals, err := postureStore.Count(ctx, cloudposture.PostureFilter{ScopeIDs: bothScopes})
		if err != nil || totals.TotalResources != 2 || totals.EOLResources != 1 || totals.WithPublicExploit != 1 || totals.WithFixAvailable != 1 || totals.CriticalCount != 3 {
			t.Fatalf("PostureStore.Count = %+v err=%v", totals, err)
		}
		prodTotals, err := postureStore.Count(ctx, cloudposture.PostureFilter{ScopeIDs: bothScopes, Environment: "PROD"})
		if err != nil || prodTotals.TotalResources != 1 || prodTotals.CriticalCount != 3 {
			t.Fatalf("PostureStore.Count(PROD by observed_at winner) = %+v err=%v, want 1 resource/3 critical", prodTotals, err)
		}
		envGroups, err := postureStore.Rollup(ctx, cloudposture.PostureFilter{ScopeIDs: bothScopes}, "env", 10)
		if err != nil || len(envGroups) != 2 || envGroups[0].Key != cloudposture.AccountEnvProd || envGroups[0].ResourceCount != 1 || envGroups[1].Key != cloudposture.AccountEnvNonProd {
			t.Fatalf("PostureStore.Rollup(env) = %+v err=%v", envGroups, err)
		}

		if _, err := taStore.ReplaceChecksScopeGeneration(ctx, cloudposture.TrustedAdvisorCheckGenerationWrite{
			ScopeID: rScope1, GenerationID: "r-gen-1", Complete: true, FencingToken: 40, HasFencingToken: true, PruneWatermark: t1,
			Rows: []cloudposture.TrustedAdvisorCheckRow{
				{Provider: "aws", DedupKey: "ta:r1", AccountID: "555555555555", CheckID: "chk-a", Name: "SG Open", Status: "ERROR", Source: "ta_check", AWSService: "ec2", Category: "security", ErrorCount: 3, FencingToken: 40, ObservedAt: t1},
				{Provider: "aws", DedupKey: "ta:r2", AccountID: "555555555555", CheckID: "chk-b", Name: "Idle LB", Status: "WARNING", Source: "ta_check", AWSService: "elb", Category: "cost_optimizing", WarningCount: 2, FencingToken: 40, ObservedAt: t1},
				{Provider: "aws", DedupKey: "ta:r3", AccountID: "666666666666", CheckID: "chk-c", Name: "MFA OK", Status: "OK", Source: "ta_check", AWSService: "iam", Category: "security", OKCount: 5, FencingToken: 40, ObservedAt: t1},
			},
		}); err != nil {
			t.Fatalf("seed TA checks: %v", err)
		}
		if _, err := taStore.ReplaceResourcesScopeGeneration(ctx, cloudposture.TrustedAdvisorResourceGenerationWrite{
			ScopeID: rScope1, GenerationID: "r-gen-1", Complete: true, FencingToken: 40, HasFencingToken: true, PruneWatermark: t1,
			Rows: []cloudposture.TrustedAdvisorResourceRow{
				{Provider: "aws", DedupKey: "tar:1", AccountID: "555555555555", CheckID: "chk-a", ResourceID: "r-1", TargetResourceID: "sg-1", Status: "ERROR", Source: "ta_check", IsExcluded: false, FencingToken: 40, ObservedAt: t1},
				{Provider: "aws", DedupKey: "tar:2", AccountID: "555555555555", CheckID: "chk-a", ResourceID: "r-2", TargetResourceID: "sg-2", Status: "ERROR", Source: "ta_check", IsExcluded: true, FencingToken: 40, ObservedAt: t1},
			},
		}); err != nil {
			t.Fatalf("seed TA resources: %v", err)
		}

		secChecks, err := taStore.ListChecks(ctx, cloudposture.TrustedAdvisorCheckFilter{ScopeIDs: []string{rScope1}, Category: "security", Limit: 10})
		if err != nil || len(secChecks) != 2 {
			t.Fatalf("ListChecks(category=security) = %+v err=%v, want 2", secChecks, err)
		}
		ungrouped, err := taStore.CountChecks(ctx, cloudposture.TrustedAdvisorCheckFilter{ScopeIDs: []string{rScope1}}, "", 0)
		if err != nil || ungrouped.TotalChecks != 3 || ungrouped.ErrorChecks != 1 || ungrouped.WarningChecks != 1 || ungrouped.OKChecks != 1 {
			t.Fatalf("CountChecks(ungrouped) = %+v err=%v", ungrouped, err)
		}
		grouped, err := taStore.CountChecks(ctx, cloudposture.TrustedAdvisorCheckFilter{ScopeIDs: []string{rScope1}}, "account_id", 1)
		if err != nil || !grouped.Truncated || len(grouped.Groups) != 1 || grouped.Groups[0].Key != "555555555555" ||
			grouped.TotalChecks != 3 || grouped.ErrorChecks != 1 || grouped.WarningChecks != 1 || grouped.OKChecks != 1 {
			t.Fatalf("CountChecks(account_id, limit=1) = %+v err=%v", grouped, err)
		}
		activeResCnt, err := taStore.CountResources(ctx, cloudposture.TrustedAdvisorResourceFilter{ScopeIDs: []string{rScope1}, IncludeExcluded: false})
		if err != nil || activeResCnt != 1 {
			t.Fatalf("CountResources(active) = %d err=%v, want 1", activeResCnt, err)
		}
		allResCnt, err := taStore.CountResources(ctx, cloudposture.TrustedAdvisorResourceFilter{ScopeIDs: []string{rScope1}, IncludeExcluded: true})
		if err != nil || allResCnt != 2 {
			t.Fatalf("CountResources(all) = %d err=%v, want 2", allResCnt, err)
		}
	})

	// 6. Scope retirement ON DELETE CASCADE clears all six tables.
	mustExecCloudPostureSQL(ctx, t, database, "delete scope", `DELETE FROM ingestion_scopes WHERE scope_id = $1`, scopeID)
	for _, tbl := range []string{
		"cloud_vulnerability_posture_current",
		"cloud_vulnerability_snapshots",
		"cloud_vulnerability_findings",
		"cloud_trusted_advisor_checks_current",
		"cloud_trusted_advisor_resources_current",
		"cloud_account_metadata_current",
	} {
		var count int
		if err := database.QueryRowContext(ctx, "SELECT count(*) FROM "+tbl+" WHERE scope_id = $1", scopeID).Scan(&count); err != nil {
			t.Fatalf("count %s after cascade: %v", tbl, err)
		}
		if count != 0 {
			t.Fatalf("%s has %d rows after scope delete, want 0", tbl, count)
		}
	}
}

type capturingExecQueryer struct {
	inner     db.ExecQueryer
	lastQuery string
	lastArgs  []any
}

func (c *capturingExecQueryer) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return c.inner.ExecContext(ctx, query, args...)
}

func (c *capturingExecQueryer) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	c.lastQuery = query
	c.lastArgs = append([]any(nil), args...)
	return c.inner.QueryContext(ctx, query, args...)
}

func TestCloudPostureStoresLiveIndexPlans(t *testing.T) {
	ctx, database := openCloudPostureProofDB(t)
	sqlDB := postgres.SQLDB{DB: database}
	capDB := &capturingExecQueryer{inner: sqlDB}

	postureStore := cloudposture.NewPostureStore(sqlDB)
	snapshotStore := cloudposture.NewSnapshotStore(sqlDB)
	findingStore := cloudposture.NewFindingStore(sqlDB)
	taStore := cloudposture.NewTrustedAdvisorStore(sqlDB)
	acctStore := cloudposture.NewAccountMetadataStore(sqlDB)

	postureReader := cloudposture.NewPostureStore(capDB)
	snapshotReader := cloudposture.NewSnapshotStore(capDB)
	findingReader := cloudposture.NewFindingStore(capDB)
	taReader := cloudposture.NewTrustedAdvisorStore(capDB)
	acctReader := cloudposture.NewAccountMetadataStore(capDB)

	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	day := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	scopeID := "aws:cloudposture:plan-seed"
	scopeID2 := "aws:cloudposture:plan-seed-2"
	seedCloudPostureScope(ctx, t, database, scopeID, "gen-1", "gen-1", now)
	seedCloudPostureScope(ctx, t, database, scopeID2, "gen-2", "gen-2", now)

	const totalRows = 2500
	postures := make([]cloudposture.PostureRow, 0, totalRows)
	snaps := make([]cloudposture.SnapshotRow, 0, totalRows)
	findings := make([]cloudposture.FindingRow, 0, totalRows)
	checks := make([]cloudposture.TrustedAdvisorCheckRow, 0, totalRows)
	taRes := make([]cloudposture.TrustedAdvisorResourceRow, 0, totalRows)
	accts := make([]cloudposture.AccountMetadataRow, 0, totalRows)

	platforms := []string{
		"AMAZON_LINUX_2023", "AMAZON_LINUX_2", "UBUNTU_24_04", "UBUNTU_22_04", "UBUNTU_20_04",
		"LINUX_AMD64", "LINUX_ARM64", "DEBIAN_12", "DEBIAN_11", "RHEL_9",
		"RHEL_8", "ALPINE_3_19", "ALPINE_3_18", "SLES_15", "WINDOWS_2022",
		"WINDOWS_2019", "PYTHON_3_12", "PYTHON_3_11", "NODEJS_20", "JAVA_21",
	}
	tiers := []string{"internet_exposed", "internal", "isolated"}
	scanStatuses := []string{"ACTIVE", "INACTIVE", "SUSPENDED", "UNSUPPORTED"}
	taStatuses := []string{"ERROR", "WARNING", "OK"}
	services := []string{"s3", "ec2", "rds", "iam", "eks"}

	for i := 0; i < totalRows; i++ {
		acctID := fmt.Sprintf("10000000%04d", i%500)
		resID := fmt.Sprintf("res-%05d", i)
		digest := fmt.Sprintf("sha256:digest%05d", i)
		cve := fmt.Sprintf("CVE-2026-%05d", i%1000)
		pkg := fmt.Sprintf("pkg-%04d", i%400)
		chkID := fmt.Sprintf("chk-%04d", i%300)

		platform := ""
		if i%5 == 0 {
			platform = platforms[(i/5)%len(platforms)]
		}
		tier := ""
		if i%10 == 0 {
			tier = tiers[(i/10)%len(tiers)]
		}
		awsSvc := services[i%len(services)]
		if i < 5 {
			platform = "CENTOS_7_EOL"
			tier = "public_dmz"
			awsSvc = "cloudfront_edge"
		}

		postures = append(postures, cloudposture.PostureRow{
			Provider: "aws", SourceService: "inspector2", AccountID: acctID, Region: "us-east-1",
			ResourceType: "aws_ec2_instance", ResourceID: resID, ImageDigest: digest,
			Platform: platform, ExposureTier: tier,
			ScanStatus: scanStatuses[i%len(scanStatuses)], CriticalCount: int64(i % 7),
			HighCount: int64(i % 11), TotalFindingsCount: int64(i % 20), FencingToken: 1, ObservedAt: now,
		})
		snaps = append(snaps, cloudposture.SnapshotRow{
			ScopeID: scopeID, SnapshotDate: day.AddDate(0, 0, -(i % 30)),
			Provider: "aws", SourceService: "inspector2",
			AccountID: acctID, Region: "us-east-1", ResourceType: "aws_ec2_instance", ResourceID: resID,
			CVEID: cve, PackageName: pkg, FindingKey: fmt.Sprintf("fk-%05d", i),
			ScanStatus: "ACTIVE", ResourceActive: true,
			SeverityLabel: "HIGH", GenerationID: "gen-1",
		})
		findings = append(findings, cloudposture.FindingRow{
			Provider: "aws", SourceService: "inspector2", DedupKey: fmt.Sprintf("f-%05d", i),
			AccountID: acctID, Region: "us-east-1", ResourceType: "aws_ec2_instance", ResourceID: resID,
			ImageDigest: digest, CVEID: cve, PackageName: pkg,
			SeverityLabel: "CRITICAL", RecordState: "ACTIVE", FencingToken: 1, ObservedAt: now,
		})
		checks = append(checks, cloudposture.TrustedAdvisorCheckRow{
			Provider: "aws", DedupKey: fmt.Sprintf("ta-c-%05d", i), AccountID: acctID,
			CheckID: chkID, Name: "Check " + chkID, Status: taStatuses[i%len(taStatuses)],
			Source: "ta_check", AWSService: awsSvc, Category: []string{"security", "cost_optimizing", "fault_tolerance"}[i%3],
			FencingToken: 1, ObservedAt: now,
		})
		taRes = append(taRes, cloudposture.TrustedAdvisorResourceRow{
			Provider: "aws", DedupKey: fmt.Sprintf("ta-r-%05d", i), AccountID: acctID,
			CheckID: chkID, ResourceID: resID, TargetResourceID: "target-" + resID,
			ResourceARN: "arn:aws:ec2:us-east-1:" + acctID + ":instance/" + resID,
			Status:      taStatuses[i%len(taStatuses)], Source: "ta_check", FencingToken: 1, ObservedAt: now,
		})
		accts = append(accts, cloudposture.AccountMetadataRow{
			Provider: "aws", AccountID: fmt.Sprintf("20000000%04d", i),
			Alias: fmt.Sprintf("acme-acct-%04d", i), Environment: []string{"PROD", "NON-PROD", "UNKNOWN"}[i%3],
			OrgUnitID: fmt.Sprintf("ou-%04d", i%400), FencingToken: 1, ObservedAt: now,
		})
	}

	if _, err := postureStore.ReplaceScopeGeneration(ctx, cloudposture.PostureGenerationWrite{
		ScopeID: scopeID, GenerationID: "gen-1", Complete: true, FencingToken: 1, HasFencingToken: true, PruneWatermark: now, Rows: postures,
	}); err != nil {
		t.Fatalf("seed posture: %v", err)
	}
	if _, err := snapshotStore.InsertSnapshots(ctx, snaps); err != nil {
		t.Fatalf("seed snapshots: %v", err)
	}
	if _, err := findingStore.ReplaceScopeGeneration(ctx, cloudposture.FindingGenerationWrite{
		ScopeID: scopeID, GenerationID: "gen-1", Complete: true, FencingToken: 1, HasFencingToken: true, PruneWatermark: now, Rows: findings,
	}); err != nil {
		t.Fatalf("seed findings: %v", err)
	}
	if _, err := taStore.ReplaceChecksScopeGeneration(ctx, cloudposture.TrustedAdvisorCheckGenerationWrite{
		ScopeID: scopeID, GenerationID: "gen-1", Complete: true, FencingToken: 1, HasFencingToken: true, PruneWatermark: now, Rows: checks,
	}); err != nil {
		t.Fatalf("seed ta checks: %v", err)
	}
	if _, err := taStore.ReplaceResourcesScopeGeneration(ctx, cloudposture.TrustedAdvisorResourceGenerationWrite{
		ScopeID: scopeID, GenerationID: "gen-1", Complete: true, FencingToken: 1, HasFencingToken: true, PruneWatermark: now, Rows: taRes,
	}); err != nil {
		t.Fatalf("seed ta resources: %v", err)
	}
	accts = append(accts, cloudposture.AccountMetadataRow{
		Provider: "aws", AccountID: "100000000042",
		Alias: "acme-posture-42-old", Environment: "NON-PROD",
		OrgUnitID: "ou-posture-42", FencingToken: 2, ObservedAt: now.Add(-time.Hour),
	})
	if _, err := acctStore.ReplaceScopeGeneration(ctx, cloudposture.AccountMetadataGenerationWrite{
		ScopeID: scopeID, GenerationID: "gen-1", Complete: true, FencingToken: 2, HasFencingToken: true, PruneWatermark: now, Rows: accts,
	}); err != nil {
		t.Fatalf("seed accounts: %v", err)
	}
	if _, err := acctStore.ReplaceScopeGeneration(ctx, cloudposture.AccountMetadataGenerationWrite{
		ScopeID: scopeID2, GenerationID: "gen-2", Complete: true, FencingToken: 1, HasFencingToken: true, PruneWatermark: now,
		Rows: []cloudposture.AccountMetadataRow{{
			Provider: "aws", AccountID: "100000000042",
			Alias: "acme-posture-42-new", Environment: "PROD",
			OrgUnitID: "ou-posture-42", FencingToken: 1, ObservedAt: now,
		}},
	}); err != nil {
		t.Fatalf("seed accounts scope 2: %v", err)
	}

	for _, tbl := range []string{
		"cloud_vulnerability_posture_current",
		"cloud_vulnerability_snapshots",
		"cloud_vulnerability_findings",
		"cloud_trusted_advisor_checks_current",
		"cloud_trusted_advisor_resources_current",
		"cloud_account_metadata_current",
	} {
		mustExecCloudPostureSQL(ctx, t, database, "analyze "+tbl, "ANALYZE "+tbl)
	}

	planCases := []struct {
		label          string
		table          string
		invoke         func() error
		candidates     []string
		extraIndexes   []string
		extraNoSeqScan []string
	}{
		{
			label: "posture_account_browse",
			table: "cloud_vulnerability_posture_current",
			invoke: func() error {
				_, err := postureReader.List(ctx, cloudposture.PostureFilter{AccountID: "100000000042", Limit: 20})
				return err
			},
			candidates: []string{"cloud_vulnerability_posture_current_account_browse_idx"},
		},
		{
			label: "posture_account_count",
			table: "cloud_vulnerability_posture_current",
			invoke: func() error {
				_, err := postureReader.Count(ctx, cloudposture.PostureFilter{AccountID: "100000000042"})
				return err
			},
			candidates: []string{"cloud_vulnerability_posture_current_account_browse_idx"},
		},
		{
			label: "posture_account_rollup_env",
			table: "cloud_vulnerability_posture_current",
			invoke: func() error {
				buckets, err := postureReader.Rollup(ctx, cloudposture.PostureFilter{AccountID: "100000000042"}, "env", 20)
				if err != nil {
					return err
				}
				if len(buckets) != 1 || buckets[0].Key != "PROD" || buckets[0].ResourceCount == 0 {
					return fmt.Errorf("unexpected env rollup buckets = %+v, want single PROD bucket", buckets)
				}
				return nil
			},
			candidates:     []string{"cloud_vulnerability_posture_current_account_browse_idx"},
			extraIndexes:   []string{"cloud_account_metadata_current_account_idx"},
			extraNoSeqScan: []string{"cloud_account_metadata_current"},
		},
		{
			label: "posture_account_list_env",
			table: "cloud_vulnerability_posture_current",
			invoke: func() error {
				rows, err := postureReader.List(ctx, cloudposture.PostureFilter{
					AccountID:   "100000000042",
					Environment: "PROD",
					Limit:       20,
				})
				if err != nil {
					return err
				}
				if len(rows) == 0 {
					return fmt.Errorf("expected non-empty PROD rows for 100000000042")
				}
				return nil
			},
			candidates:     []string{"cloud_vulnerability_posture_current_account_browse_idx"},
			extraIndexes:   []string{"cloud_account_metadata_current_account_idx"},
			extraNoSeqScan: []string{"cloud_account_metadata_current"},
		},
		{
			label: "posture_account_count_env",
			table: "cloud_vulnerability_posture_current",
			invoke: func() error {
				n, err := postureReader.Count(ctx, cloudposture.PostureFilter{
					AccountID:   "100000000042",
					Environment: "PROD",
				})
				if err != nil {
					return err
				}
				if n.TotalResources == 0 {
					return fmt.Errorf("expected non-zero PROD count for 100000000042")
				}
				return nil
			},
			candidates:     []string{"cloud_vulnerability_posture_current_account_browse_idx"},
			extraIndexes:   []string{"cloud_account_metadata_current_account_idx"},
			extraNoSeqScan: []string{"cloud_account_metadata_current"},
		},
		{
			label: "posture_account_list_extended",
			table: "cloud_vulnerability_posture_current",
			invoke: func() error {
				yes := true
				_, err := postureReader.List(ctx, cloudposture.PostureFilter{
					AccountID:        "100000000042",
					Environment:      "PROD",
					EOLOnly:          true,
					HasPublicExploit: &yes,
					FixAvailable:     &yes,
					Limit:            20,
				})
				return err
			},
			candidates:     []string{"cloud_vulnerability_posture_current_account_browse_idx"},
			extraIndexes:   []string{"cloud_account_metadata_current_account_idx"},
			extraNoSeqScan: []string{"cloud_account_metadata_current"},
		},
		{
			label: "posture_image_digest",
			table: "cloud_vulnerability_posture_current",
			invoke: func() error {
				_, err := postureReader.List(ctx, cloudposture.PostureFilter{ImageDigest: "sha256:digest00123", Limit: 20})
				return err
			},
			candidates: []string{"cloud_vulnerability_posture_current_image_digest_idx"},
		},
		{
			label: "posture_platform_partial",
			table: "cloud_vulnerability_posture_current",
			invoke: func() error {
				_, err := postureReader.List(ctx, cloudposture.PostureFilter{Platform: "CENTOS_7_EOL", Limit: 20})
				return err
			},
			candidates: []string{"cloud_vulnerability_posture_current_platform_idx"},
		},
		{
			label: "posture_exposure_tier_partial",
			table: "cloud_vulnerability_posture_current",
			invoke: func() error {
				_, err := postureReader.List(ctx, cloudposture.PostureFilter{ExposureTier: "public_dmz", Limit: 20})
				return err
			},
			candidates: []string{"cloud_vulnerability_posture_current_exposure_tier_idx"},
		},
		{
			label: "snapshots_date_account",
			table: "cloud_vulnerability_snapshots",
			invoke: func() error {
				_, err := snapshotReader.ListByDate(ctx, cloudposture.SnapshotFilter{SnapshotDate: day, AccountID: "100000000042", Limit: 50})
				return err
			},
			candidates: []string{"cloud_vulnerability_snapshots_date_account_idx"},
		},
		{
			label: "snapshots_cve_partial",
			table: "cloud_vulnerability_snapshots",
			invoke: func() error {
				_, err := snapshotReader.ListByDate(ctx, cloudposture.SnapshotFilter{CVEID: "CVE-2026-00042", Limit: 20})
				return err
			},
			candidates: []string{"cloud_vulnerability_snapshots_cve_date_idx"},
		},
		{
			label: "findings_cve_partial",
			table: "cloud_vulnerability_findings",
			invoke: func() error {
				_, err := findingReader.List(ctx, cloudposture.FindingFilter{CVEID: "CVE-2026-00042", RecordState: "ACTIVE", Limit: 20})
				return err
			},
			candidates: []string{"cloud_vulnerability_findings_cve_idx"},
		},
		{
			label: "findings_image_digest_partial",
			table: "cloud_vulnerability_findings",
			invoke: func() error {
				_, err := findingReader.List(ctx, cloudposture.FindingFilter{ImageDigest: "sha256:digest00123", RecordState: "ACTIVE", Limit: 20})
				return err
			},
			candidates: []string{"cloud_vulnerability_findings_image_digest_idx"},
		},
		{
			label: "findings_resource_partial",
			table: "cloud_vulnerability_findings",
			invoke: func() error {
				_, err := findingReader.List(ctx, cloudposture.FindingFilter{
					AccountID: "100000000123", Region: "us-east-1", ResourceType: "aws_ec2_instance", ResourceID: "res-00123", Limit: 20,
				})
				return err
			},
			candidates: []string{"cloud_vulnerability_findings_resource_idx"},
		},
		{
			label: "findings_package_partial",
			table: "cloud_vulnerability_findings",
			invoke: func() error {
				_, err := findingReader.List(ctx, cloudposture.FindingFilter{PackageName: "pkg-0042", Limit: 20})
				return err
			},
			candidates: []string{"cloud_vulnerability_findings_package_idx"},
		},
		{
			label: "ta_checks_account_status",
			table: "cloud_trusted_advisor_checks_current",
			invoke: func() error {
				_, err := taReader.ListChecks(ctx, cloudposture.TrustedAdvisorCheckFilter{AccountID: "100000000042", Status: "ERROR", Category: "security", Limit: 20})
				return err
			},
			candidates: []string{"cloud_ta_checks_current_account_status_idx"},
		},
		{
			label: "ta_checks_account_count_ungrouped",
			table: "cloud_trusted_advisor_checks_current",
			invoke: func() error {
				_, err := taReader.CountChecks(ctx, cloudposture.TrustedAdvisorCheckFilter{AccountID: "100000000042", Status: "ERROR"}, "", 0)
				return err
			},
			candidates: []string{"cloud_ta_checks_current_account_status_idx"},
		},
		{
			label: "ta_checks_account_count_grouped",
			table: "cloud_trusted_advisor_checks_current",
			invoke: func() error {
				_, err := taReader.CountChecks(ctx, cloudposture.TrustedAdvisorCheckFilter{AccountID: "100000000042", Status: "ERROR"}, "category", 10)
				return err
			},
			candidates: []string{"cloud_ta_checks_current_account_status_idx"},
		},
		{
			label: "ta_resources_target_count",
			table: "cloud_trusted_advisor_resources_current",
			invoke: func() error {
				_, err := taReader.CountResources(ctx, cloudposture.TrustedAdvisorResourceFilter{TargetResourceID: "target-res-00123"})
				return err
			},
			candidates: []string{"cloud_ta_resources_current_target_idx"},
		},
		{
			label: "ta_checks_aws_service_partial",
			table: "cloud_trusted_advisor_checks_current",
			invoke: func() error {
				_, err := taReader.ListChecks(ctx, cloudposture.TrustedAdvisorCheckFilter{AWSService: "cloudfront_edge", Status: "ERROR", Limit: 20})
				return err
			},
			candidates: []string{"cloud_ta_checks_current_service_status_idx"},
		},
		{
			label: "ta_resources_target_partial",
			table: "cloud_trusted_advisor_resources_current",
			invoke: func() error {
				_, err := taReader.ListResources(ctx, cloudposture.TrustedAdvisorResourceFilter{TargetResourceID: "target-res-00123", Limit: 20})
				return err
			},
			candidates: []string{"cloud_ta_resources_current_target_idx"},
		},
		{
			label: "ta_resources_arn_partial",
			table: "cloud_trusted_advisor_resources_current",
			invoke: func() error {
				_, err := taReader.ListResources(ctx, cloudposture.TrustedAdvisorResourceFilter{
					ResourceARN: "arn:aws:ec2:us-east-1:100000000123:instance/res-00123", Limit: 20,
				})
				return err
			},
			candidates: []string{"cloud_ta_resources_current_arn_idx"},
		},
		{
			label: "account_metadata_get_by_account_id",
			table: "cloud_account_metadata_current",
			invoke: func() error {
				_, found, err := acctReader.GetByAccountID(ctx, []string{scopeID}, "aws", "200000000123")
				if err != nil {
					return err
				}
				if !found {
					return fmt.Errorf("expected seeded account 200000000123 to be found")
				}
				return nil
			},
			candidates: []string{"cloud_account_metadata_current_account_idx"},
		},
		{
			label: "account_metadata_org_unit_partial",
			table: "cloud_account_metadata_current",
			invoke: func() error {
				_, err := acctReader.List(ctx, cloudposture.AccountMetadataFilter{OrgUnitID: "ou-0042", Limit: 20})
				return err
			},
			candidates: []string{"cloud_account_metadata_current_org_unit_idx"},
		},
	}

	for i, tc := range planCases {
		capDB.lastQuery = ""
		capDB.lastArgs = nil
		if err := tc.invoke(); err != nil {
			t.Fatalf("%s store call failed: %v", tc.label, err)
		}
		if capDB.lastQuery == "" {
			t.Fatalf("%s did not capture shipped SQL", tc.label)
		}

		// 1. Default bound-parameter plan
		defPlan := explainCloudPostureJSON(ctx, t, database, tc.label+"[default]", capDB.lastQuery, capDB.lastArgs...)
		assertCloudPostureUsesIndex(t, tc.label+"[default]", defPlan, tc.candidates...)
		assertCloudPostureNoSeqScan(t, tc.label+"[default]", tc.table, defPlan)
		for _, idx := range tc.extraIndexes {
			assertCloudPostureUsesIndex(t, tc.label+"[default]", defPlan, idx)
		}
		for _, tbl := range tc.extraNoSeqScan {
			assertCloudPostureNoSeqScan(t, tc.label+"[default]", tbl, defPlan)
		}

		// 2. Prepared generic plan (SET LOCAL plan_cache_mode = force_generic_plan)
		stmtName := fmt.Sprintf("cp_plan_%d", i)
		genPlan := explainCloudPostureGenericJSON(ctx, t, database, stmtName, tc.label+"[force_generic_plan]", capDB.lastQuery, capDB.lastArgs)
		assertCloudPostureUsesIndex(t, tc.label+"[force_generic_plan]", genPlan, tc.candidates...)
		assertCloudPostureNoSeqScan(t, tc.label+"[force_generic_plan]", tc.table, genPlan)
		for _, idx := range tc.extraIndexes {
			assertCloudPostureUsesIndex(t, tc.label+"[force_generic_plan]", genPlan, idx)
		}
		for _, tbl := range tc.extraNoSeqScan {
			assertCloudPostureNoSeqScan(t, tc.label+"[force_generic_plan]", tbl, genPlan)
		}
	}
}

func openCloudPostureProofDB(t *testing.T) (context.Context, *sql.DB) {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("ESHU_CLOUD_POSTURE_STORE_PROOF_DSN"))
	optIn := strings.TrimSpace(os.Getenv("ESHU_CLOUD_POSTURE_STORE_PROOF_DISPOSABLE"))
	if dsn == "" {
		dsn = strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	}
	if optIn == "" {
		optIn = strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DISPOSABLE"))
	}
	if dsn != "" {
		var err error
		dsn, err = postgresproof.WithDatabase(dsn, "postgres")
		if err != nil {
			t.Fatalf("retarget cloudposture proof DSN to postgres: %v", err)
		}
	}
	template := postgresproof.OpenBootstrapTemplate(t, dsn, optIn, 5*time.Minute,
		postgresproof.FlavourPublicBootstrap,
		func(ctx context.Context, database *sql.DB) error {
			return postgres.ApplyBootstrap(ctx, postgres.SQLDB{DB: database})
		})
	return postgresproof.OpenBootstrapTemplateClone(t, dsn, optIn, 5*time.Minute, template)
}

func mustExecCloudPostureSQL(ctx context.Context, t *testing.T, database *sql.DB, label, stmt string, args ...any) {
	t.Helper()
	if _, err := database.ExecContext(ctx, stmt, args...); err != nil {
		t.Fatalf("%s: %v", label, err)
	}
}

func seedCloudPostureScope(ctx context.Context, t *testing.T, database *sql.DB, scopeID, genID, activeGen string, observedAt time.Time) {
	t.Helper()
	mustExecCloudPostureSQL(ctx, t, database, "upsert scope "+scopeID, `
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id, payload)
VALUES ($1, 'cloud_account', 'aws', $1, 'aws_cloud', $1, $2, $2, 'active', NULLIF($3, ''), '{}'::jsonb)
ON CONFLICT (scope_id) DO UPDATE SET active_generation_id = NULLIF($3, ''), status = 'active'`,
		scopeID, observedAt, activeGen)
	mustExecCloudPostureSQL(ctx, t, database, "supersede prior generations "+scopeID,
		`UPDATE scope_generations SET status = 'superseded' WHERE scope_id = $1 AND status = 'active' AND generation_id <> $2`,
		scopeID, genID)
	mustExecCloudPostureSQL(ctx, t, database, "insert generation "+genID, `
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, activated_at, status, payload)
VALUES ($1, $2, 'sync', $3, $3, $3, 'active', '{}'::jsonb)
ON CONFLICT (generation_id) DO NOTHING`,
		genID, scopeID, observedAt)
}

func explainCloudPostureJSON(ctx context.Context, t *testing.T, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, label, query string, args ...any,
) map[string]any {
	t.Helper()
	var raw json.RawMessage
	if err := q.QueryRowContext(ctx, "EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) "+query, args...).Scan(&raw); err != nil {
		t.Fatalf("%s EXPLAIN failed: %v\nSQL: %s", label, err, query)
	}
	return decodeExplainCloudPosturePlan(t, label, raw)
}

func explainCloudPostureGenericJSON(ctx context.Context, t *testing.T, database *sql.DB, stmtName, label, query string, args []any) map[string]any {
	t.Helper()
	return explainCloudPostureGenericPlan(ctx, t, database, true, stmtName, label, query, args)
}

// explainCloudPostureGenericPlan runs EXPLAIN ANALYZE on a force_generic_plan
// prepared statement inside a transaction that is always rolled back.
// readOnly=false is for a mutating statement such as an UPDATE, whose effects
// the rollback discards.
func explainCloudPostureGenericPlan(ctx context.Context, t *testing.T, database *sql.DB, readOnly bool, stmtName, label, query string, args []any) map[string]any {
	t.Helper()
	tx, err := database.BeginTx(ctx, &sql.TxOptions{ReadOnly: readOnly})
	if err != nil {
		t.Fatalf("%s begin tx: %v", label, err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, "SET LOCAL plan_cache_mode = force_generic_plan"); err != nil {
		t.Fatalf("%s SET LOCAL plan_cache_mode: %v", label, err)
	}
	if _, err := tx.ExecContext(ctx, "PREPARE "+stmtName+" AS "+query); err != nil {
		t.Fatalf("%s PREPARE failed: %v\nSQL: %s", label, err, query)
	}
	defer func() {
		_, _ = tx.ExecContext(ctx, "DEALLOCATE "+stmtName)
	}()

	litArgs := make([]string, len(args))
	for i, arg := range args {
		lit, err := formatCloudPostureSQLLiteral(arg)
		if err != nil {
			t.Fatalf("%s format arg[%d]: %v", label, i, err)
		}
		litArgs[i] = lit
	}
	execSQL := fmt.Sprintf("EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) EXECUTE %s(%s)", stmtName, strings.Join(litArgs, ", "))
	var raw json.RawMessage
	if err := tx.QueryRowContext(ctx, execSQL).Scan(&raw); err != nil {
		t.Fatalf("%s EXPLAIN EXECUTE failed: %v\nSQL: %s\nEXEC: %s", label, err, query, execSQL)
	}
	return decodeExplainCloudPosturePlan(t, label, raw)
}

func formatCloudPostureSQLLiteral(arg any) (string, error) {
	quote := func(s string) string {
		return "'" + strings.ReplaceAll(s, "'", "''") + "'"
	}
	switch v := arg.(type) {
	case string:
		return quote(v), nil
	case int:
		return strconv.Itoa(v), nil
	case int64:
		return strconv.FormatInt(v, 10), nil
	case array.StringArray:
		quoted := make([]string, len(v))
		for i, item := range v {
			quoted[i] = quote(item)
		}
		return "ARRAY[" + strings.Join(quoted, ", ") + "]::text[]", nil
	case []string:
		quoted := make([]string, len(v))
		for i, item := range v {
			quoted[i] = quote(item)
		}
		return "ARRAY[" + strings.Join(quoted, ", ") + "]::text[]", nil
	default:
		return "", fmt.Errorf("unsupported EXPLAIN arg type %T", arg)
	}
}

func decodeExplainCloudPosturePlan(t *testing.T, label string, raw json.RawMessage) map[string]any {
	t.Helper()
	var docs []map[string]any
	if err := json.Unmarshal(raw, &docs); err != nil || len(docs) != 1 {
		t.Fatalf("%s decode EXPLAIN JSON: %v", label, err)
	}
	plan, _ := docs[0]["Plan"].(map[string]any)
	if plan == nil {
		t.Fatalf("%s EXPLAIN JSON missing Plan", label)
	}
	execMs, _ := docs[0]["Execution Time"].(float64)
	t.Logf("PG EXPLAIN [%s]: exec_ms=%.3f root_node=%v", label, execMs, plan["Node Type"])
	return plan
}

func walkCloudPosturePlan(node map[string]any, visit func(map[string]any)) {
	visit(node)
	plans, _ := node["Plans"].([]any)
	for _, p := range plans {
		if m, ok := p.(map[string]any); ok {
			walkCloudPosturePlan(m, visit)
		}
	}
}

func assertCloudPostureUsesIndex(t *testing.T, label string, plan map[string]any, candidates ...string) {
	t.Helper()
	var seen []string
	found := false
	walkCloudPosturePlan(plan, func(node map[string]any) {
		if idx, _ := node["Index Name"].(string); idx != "" {
			seen = append(seen, idx)
			if slices.Contains(candidates, idx) {
				found = true
			}
		}
	})
	if !found {
		raw, _ := json.Marshal(plan)
		t.Errorf("%s used none of %v; seen=%v\nplan=%s", label, candidates, seen, raw)
	}
}

func assertCloudPostureNoSeqScan(t *testing.T, label, table string, plan map[string]any) {
	t.Helper()
	walkCloudPosturePlan(plan, func(node map[string]any) {
		if node["Node Type"] == "Seq Scan" && node["Relation Name"] == table {
			raw, _ := json.Marshal(plan)
			t.Errorf("%s Seq Scans %s: %s", label, table, raw)
		}
	})
}
