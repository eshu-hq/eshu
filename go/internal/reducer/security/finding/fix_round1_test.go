// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package finding

import (
	"context"
	"io"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/cloudposture"
	testlogging "github.com/eshu-hq/eshu/go/internal/testutil/logging"
)

func TestTrustedAdvisorCollector89SecurityHubDedupRegionAndCrossScopeIsolation(t *testing.T) {
	t.Parallel()

	const (
		scopeA    = "aws:123456789012:us-east-1:trustedadvisor"
		scopeB    = "scope-tenant-b"
		shFindARN = "arn:aws:securityhub:us-east-1:123456789012:subscription/aws-foundational-security-best-practices/v/1.0.0/S3.8/finding/11111111-2222-3333-4444-555555555555"
		shWestARN = "arn:aws:securityhub:us-west-2:123456789012:subscription/aws-foundational-security-best-practices/v/1.0.0/S3.8/finding/99999999-2222-3333-4444-555555555555"
	)

	// 1. ComputeTrustedAdvisorCheckUID must NOT split on optional region, AND must isolate distinct scopes!
	uidScopeA := ComputeTrustedAdvisorCheckUID(scopeA, "aws", "aws:securityhub:123456789012:control:S3.8")
	uidScopeB := ComputeTrustedAdvisorCheckUID(scopeB, "aws", "aws:securityhub:123456789012:control:S3.8")
	if uidScopeA == uidScopeB {
		t.Fatalf("distinct scopes collided on TrustedAdvisorCheck UID %q", uidScopeA)
	}

	shEastUID := "cloud_security_finding:sh-east-1"
	shWestUID := "cloud_security_finding:sh-west-2"

	// 2. Collector #89 format:
	//    - check.dedup_key = "aws:securityhub:<acct>:control:S3.8" (does NOT equal finding ARN)
	//    - flagged resource.dedup_key = EXACT Security Hub finding ARN!
	//    - Duplicate check: one from ta_check with BLANK region, one from security_hub with "us-east-1" -> coalesce into 1 node & 1 Postgres row!
	lookup := extendedStubLookup{
		shFindings: []ResolvedSecurityHubFinding{
			// Two candidates for same dedup key in different regions -> region match must pick us-east-1 deterministically!
			{UID: shWestUID, DedupKey: shFindARN, AccountID: "123456789012", Region: "us-west-2"},
			{UID: shEastUID, DedupKey: shFindARN, AccountID: "123456789012", Region: "us-east-1"},
			{UID: "cloud_security_finding:sh-excluded", DedupKey: shWestARN, AccountID: "123456789012", Region: "us-west-2"},
		},
	}

	envelopes := []facts.Envelope{
		{
			FactID: "ta-chk-blank-region", FactKind: cloud.TrustedAdvisorCheckFactKind, SchemaVersion: "1.0.0",
			ScopeID: scopeA, GenerationID: "gen-1", ObservedAt: time.Date(2026, 12, 10, 14, 0, 0, 0, time.UTC),
			Payload: map[string]any{
				"provider": "aws", "account_id": "123456789012",
				"check_id": "chk-s3-8", "dedup_key": "aws:securityhub:123456789012:control:S3.8",
				"name": "S3 Block Public Access", "status": "WARNING", "source": "ta_check",
				"error_count": int64(1), "warning_count": int64(0), "ok_count": int64(0), "suppressed_count": int64(0),
			},
		},
		{
			FactID: "ta-chk-populated-region", FactKind: cloud.TrustedAdvisorCheckFactKind, SchemaVersion: "1.0.0",
			ScopeID: scopeA, GenerationID: "gen-1", ObservedAt: time.Date(2026, 12, 10, 14, 1, 0, 0, time.UTC),
			Payload: map[string]any{
				"provider": "aws", "account_id": "123456789012", "region": "us-east-1",
				"check_id": "chk-s3-8", "dedup_key": "aws:securityhub:123456789012:control:S3.8",
				"name": "S3 Block Public Access", "status": "ERROR", "source": "security_hub",
				"error_count": int64(2), "warning_count": int64(0), "ok_count": int64(0), "suppressed_count": int64(0),
			},
		},
		{
			FactID: "ta-res-sh-arn", FactKind: cloud.TrustedAdvisorResourceFactKind, SchemaVersion: "1.0.0",
			ScopeID: scopeA, GenerationID: "gen-1", ObservedAt: time.Date(2026, 12, 10, 14, 0, 0, 0, time.UTC),
			Payload: map[string]any{
				"provider": "aws", "account_id": "123456789012", "region": "us-east-1",
				"check_id": "chk-s3-8", "resource_id": "res-1", "dedup_key": shFindARN,
				"status": "ERROR", "is_excluded": false,
			},
		},
		// Separate check whose only SH-matching resource is excluded -> must NOT mark deduplicated!
		{
			FactID: "ta-chk-excl", FactKind: cloud.TrustedAdvisorCheckFactKind, SchemaVersion: "1.0.0",
			ScopeID: scopeA, GenerationID: "gen-1", ObservedAt: time.Date(2026, 12, 10, 14, 0, 0, 0, time.UTC),
			Payload: map[string]any{
				"provider": "aws", "account_id": "123456789012", "region": "us-west-2",
				"check_id": "chk-excl", "dedup_key": "aws:securityhub:123456789012:control:EC2.1",
				"name": "Excluded Check", "status": "OK", "source": "security_hub",
				"error_count": int64(0), "warning_count": int64(0), "ok_count": int64(1), "suppressed_count": int64(1),
			},
		},
		{
			FactID: "ta-res-excl", FactKind: cloud.TrustedAdvisorResourceFactKind, SchemaVersion: "1.0.0",
			ScopeID: scopeA, GenerationID: "gen-1", ObservedAt: time.Date(2026, 12, 10, 14, 0, 0, 0, time.UTC),
			Payload: map[string]any{
				"provider": "aws", "account_id": "123456789012", "region": "us-west-2",
				"check_id": "chk-excl", "resource_id": "res-2", "dedup_key": shWestARN,
				"status": "ERROR", "is_excluded": true,
			},
		},
	}

	writer := &extendedRecordingGraphWriter{}
	checksStore := &stubTAChecksStore{}
	handler := Handler{
		FactLoader:                stubFactLoader{envelopes: envelopes},
		ResourceLookup:            lookup,
		GraphWriter:               writer,
		TrustedAdvisorChecksStore: checksStore,
	}

	if _, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID: "ta-89", Domain: reducercontract.DomainCloudSecurityFindingMaterialization,
		ScopeID: scopeA, GenerationID: "gen-1",
	}); err != nil {
		t.Fatalf("Handle() error = %v", err)
	}

	if len(writer.taWrites) != 1 || len(writer.taWrites[0]) != 2 {
		t.Fatalf("expected 2 checks (blank+populated region coalesced into 1, plus chk-excl), got %+v", writer.taWrites)
	}
	if len(checksStore.writes) != 1 || len(checksStore.writes[0].Rows) != 2 {
		t.Fatalf("expected 2 Postgres check rows, got %+v", checksStore.writes)
	}
	for _, row := range writer.taWrites[0] {
		switch row.CheckID {
		case "chk-s3-8":
			if row.UID != uidScopeA {
				t.Fatalf("chk-s3-8 UID = %q, want %q", row.UID, uidScopeA)
			}
			if !row.DeduplicatedAgainstSecurityHub || row.CanonicalFindingUID != shEastUID {
				t.Fatalf("chk-s3-8 must link to region-matched SH finding %q via flagged resource ARN; got (%v, %q)", shEastUID, row.DeduplicatedAgainstSecurityHub, row.CanonicalFindingUID)
			}
		case "chk-excl":
			if row.DeduplicatedAgainstSecurityHub || row.CanonicalFindingUID != "" {
				t.Fatalf("excluded resource must not mark chk-excl deduplicated: (%v, %q)", row.DeduplicatedAgainstSecurityHub, row.CanonicalFindingUID)
			}
		}
	}
}

type stubGraphRunnerFn func(cypher string, params map[string]any) ([]map[string]any, error)

func (f stubGraphRunnerFn) Run(_ context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
	return f(cypher, params)
}

func TestGraphResourceLookupDeterministicOrder(t *testing.T) {
	t.Parallel()

	lookup := GraphResourceLookup{
		Graph: stubGraphRunnerFn(func(_ string, _ map[string]any) ([]map[string]any, error) {
			return []map[string]any{
				{"uid": "uid-z", "dedup_key": "dk-1", "region": "us-east-1"},
				{"uid": "uid-a", "dedup_key": "dk-1", "region": "us-east-1"},
				{"uid": "uid-m", "dedup_key": "dk-1", "region": "us-west-2"},
			}, nil
		}),
	}
	for range 10 {
		got, err := lookup.ResolveSecurityHubFindingsByDedupKeys(context.Background(), "123456789012", []string{"dk-1"})
		if err != nil {
			t.Fatalf("ResolveSecurityHubFindingsByDedupKeys() error = %v", err)
		}
		if len(got) != 3 || got[0].UID != "uid-a" || got[1].UID != "uid-m" || got[2].UID != "uid-z" {
			t.Fatalf("non-deterministic order: %+v", got)
		}
	}
}

type resultReturningFindingStore struct {
	writes []cloudposture.FindingGenerationWrite
	result cloudposture.WriteResult
}

func (s *resultReturningFindingStore) ReplaceScopeGeneration(_ context.Context, write cloudposture.FindingGenerationWrite) (cloudposture.WriteResult, error) {
	s.writes = append(s.writes, write)
	return s.result, nil
}

func TestPostgresFencingTokenEnvelopeObservedAtZeroPruneWatermarkAndWriteResultLogging(t *testing.T) {
	capHandler := &captureLogHandler{}
	_ = testlogging.CaptureSlogDefault(t, func(_ io.Writer) slog.Handler { return capHandler })

	const scopeID = "aws:123456789012:us-east-1:inspector2"
	envObsGen2 := time.Date(2026, 12, 10, 15, 0, 0, 0, time.UTC)
	olderAWSLastSeen := "2026-12-01T00:00:00Z" // strictly older than gen-1!

	findingPayload := baseFindingPayload("insp-1", "dk-1", "inspector2", "HIGH", "ACTIVE", nil)
	findingPayload["last_seen_at"] = olderAWSLastSeen

	envelopes := []facts.Envelope{
		{
			FactID: "f-1", FactKind: cloud.SecurityFindingFactKind, SchemaVersion: "1.0.0",
			ScopeID: scopeID, GenerationID: "gen-2", FencingToken: 105, ObservedAt: envObsGen2,
			Payload: findingPayload,
		},
		{
			FactID: "p-1", FactKind: cloud.ResourceVulnerabilityPostureFactKind, SchemaVersion: "1.0.0",
			ScopeID: scopeID, GenerationID: "gen-2", FencingToken: 110, ObservedAt: envObsGen2,
			Payload: map[string]any{
				"provider": "aws", "source_service": "inspector2", "account_id": "123456789012",
				"region": "us-east-1", "resource_type": "aws_ec2_instance", "resource_id": "i-1",
				"scan_status": "ACTIVE", "observed_at": olderAWSLastSeen,
				"critical_count": int64(0), "high_count": int64(1), "medium_count": int64(0),
				"low_count": int64(0), "informational_count": int64(0), "total_findings_count": int64(1),
				"public_exploit_count": int64(0), "critical_with_exploit_and_fix_count": int64(0),
				"fix_os_update": int64(0), "fix_kernel_reboot": int64(0), "fix_app_dep": int64(0), "no_fix_yet": int64(1),
			},
		},
		{
			FactID: "ta-chk", FactKind: cloud.TrustedAdvisorCheckFactKind, SchemaVersion: "1.0.0",
			ScopeID: scopeID, GenerationID: "gen-2", FencingToken: 102, ObservedAt: envObsGen2,
			Payload: map[string]any{
				"provider": "aws", "account_id": "123456789012", "check_id": "c1", "dedup_key": "dk-c1",
				"name": "Check 1", "status": "WARNING", "source": "ta_check",
				"last_updated_at": olderAWSLastSeen,
				"error_count":     int64(0), "warning_count": int64(1), "ok_count": int64(0), "suppressed_count": int64(0),
			},
		},
		{
			FactID: "ta-res", FactKind: cloud.TrustedAdvisorResourceFactKind, SchemaVersion: "1.0.0",
			ScopeID: scopeID, GenerationID: "gen-2", FencingToken: 102, ObservedAt: envObsGen2,
			Payload: map[string]any{
				"provider": "aws", "account_id": "123456789012", "check_id": "c1", "resource_id": "r1",
				"dedup_key": "dk-r1", "status": "WARNING", "last_updated_at": olderAWSLastSeen,
			},
		},
		{
			FactID: "org-1", FactKind: cloud.AWSResourceFactKind, SchemaVersion: "1.0.0",
			ScopeID: scopeID, GenerationID: "gen-2", FencingToken: 108, ObservedAt: envObsGen2,
			Payload: map[string]any{
				"account_id": "123456789012", "region": "us-east-1",
				"resource_type": "aws_organizations_account", "resource_id": "123456789012",
				"name": "payments-prod",
			},
		},
	}

	postureStore := &stubPostureStore{}
	findingStore := &resultReturningFindingStore{
		result: cloudposture.WriteResult{
			Upserted:         1,
			StaleSkipped:     2,
			Pruned:           3,
			Superseded:       false,
			PruneStatus:      cloudposture.PruneStatusApplied,
			PruneFenceSource: cloudposture.PruneFenceSourceBatch,
		},
	}
	checksStore := &stubTAChecksStore{}
	resStore := &stubTAResourcesStore{}
	acctStore := &stubAccountMetadataStore{}

	handler := Handler{
		FactLoader:                   stubFactLoader{envelopes: envelopes},
		GraphWriter:                  &extendedRecordingGraphWriter{},
		PostureStore:                 postureStore,
		FindingStore:                 findingStore,
		TrustedAdvisorChecksStore:    checksStore,
		TrustedAdvisorResourcesStore: resStore,
		AccountMetadataStore:         acctStore,
	}

	if _, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID: "fence-1", Domain: reducercontract.DomainCloudSecurityFindingMaterialization,
		ScopeID: scopeID, GenerationID: "gen-2",
	}); err != nil {
		t.Fatalf("Handle() error = %v", err)
	}

	// Max positive FencingToken across envelopes is 110; PruneWatermark MUST be zero on EVERY write!
	if len(postureStore.writes) != 1 || postureStore.writes[0].FencingToken != 110 || !postureStore.writes[0].HasFencingToken || !postureStore.writes[0].PruneWatermark.IsZero() {
		t.Fatalf("posture write fence mismatch: %+v", postureStore.writes)
	}
	if !postureStore.writes[0].Rows[0].ObservedAt.Equal(envObsGen2) || postureStore.writes[0].Rows[0].FencingToken != 110 {
		t.Fatalf("posture row must stamp envelope ObservedAt (%v) and FencingToken 110, got %+v", envObsGen2, postureStore.writes[0].Rows[0])
	}
	if len(findingStore.writes) != 1 || findingStore.writes[0].FencingToken != 110 || !findingStore.writes[0].HasFencingToken || !findingStore.writes[0].PruneWatermark.IsZero() {
		t.Fatalf("finding write fence mismatch: %+v", findingStore.writes)
	}
	fRow := findingStore.writes[0].Rows[0]
	if !fRow.ObservedAt.Equal(envObsGen2) || fRow.FencingToken != 110 {
		t.Fatalf("finding row must stamp envelope ObservedAt (%v) instead of older AWS LastSeenAt, got %+v", envObsGen2, fRow)
	}
	if fRow.LastSeenAt == nil || fRow.LastSeenAt.Format(time.RFC3339) != olderAWSLastSeen {
		t.Fatalf("finding row must preserve upstream LastSeenAt=%q, got %v", olderAWSLastSeen, fRow.LastSeenAt)
	}
	if len(checksStore.writes) != 1 || checksStore.writes[0].FencingToken != 110 || !checksStore.writes[0].HasFencingToken || !checksStore.writes[0].PruneWatermark.IsZero() || !checksStore.writes[0].Rows[0].ObservedAt.Equal(envObsGen2) {
		t.Fatalf("TA checks write fence/ObservedAt mismatch: %+v", checksStore.writes)
	}
	if len(resStore.writes) != 1 || resStore.writes[0].FencingToken != 110 || !resStore.writes[0].HasFencingToken || !resStore.writes[0].PruneWatermark.IsZero() || !resStore.writes[0].Rows[0].ObservedAt.Equal(envObsGen2) {
		t.Fatalf("TA resources write fence/ObservedAt mismatch: %+v", resStore.writes)
	}
	if len(acctStore.writes) != 1 || acctStore.writes[0].FencingToken != 110 || !acctStore.writes[0].HasFencingToken || !acctStore.writes[0].PruneWatermark.IsZero() || !acctStore.writes[0].Rows[0].ObservedAt.Equal(envObsGen2) {
		t.Fatalf("account metadata write fence/ObservedAt mismatch: %+v", acctStore.writes)
	}

	// Verify WriteResult was logged (WARN for StaleSkipped > 0 on finding store, INFO on others).
	capHandler.mu.Lock()
	defer capHandler.mu.Unlock()
	var sawFindingWarn, sawPostureInfo bool
	for _, rec := range capHandler.records {
		if rec.attrs["store"] == "finding" && rec.level == slog.LevelWarn && rec.attrs["stale_skipped"] == int64(2) && rec.attrs["pruned"] == int64(3) {
			sawFindingWarn = true
		}
		if rec.attrs["store"] == "posture" && rec.level == slog.LevelInfo && rec.attrs["upserted"] == int64(1) {
			sawPostureInfo = true
		}
	}
	if !sawFindingWarn || !sawPostureInfo {
		t.Fatalf("expected WriteResult logs (finding WARN, posture INFO), got records=%+v", capHandler.records)
	}
}

func TestCrossServicePruningSafetyTAResourceGuardAndZeroRowPruning(t *testing.T) {
	t.Parallel()

	// 1a. Unsliced complete scope receiving GuardDuty findings (other services absent/expired) -> FindingStore Complete=true and Neo4j retracts all listed services in parity (carry-forward contract).
	t.Run("unsliced scope aligns Complete=true with Neo4j vanished-source retraction", func(t *testing.T) {
		t.Parallel()
		const sharedScope = "aws:123456789012:us-east-1"
		writer := &extendedRecordingGraphWriter{listedScopeSources: []string{"guardduty", "inspector2", "securityhub"}}
		fStore := &stubFindingStore{}
		h := Handler{
			FactLoader: stubFactLoader{envelopes: []facts.Envelope{
				{
					FactID: "gd-1", FactKind: cloud.SecurityFindingFactKind, SchemaVersion: "1.0.0",
					ScopeID: sharedScope, GenerationID: "g1",
					Payload: baseFindingPayload("gd-id", "gd-dk", "guardduty", "HIGH", "ACTIVE", nil),
				},
			}},
			GraphWriter:  writer,
			FindingStore: fStore,
		}
		if _, err := h.Handle(context.Background(), reducercontract.Intent{
			IntentID: "i1", Domain: reducercontract.DomainCloudSecurityFindingMaterialization,
			ScopeID: sharedScope, GenerationID: "g1",
		}); err != nil {
			t.Fatalf("Handle() error = %v", err)
		}
		if len(fStore.writes) != 1 || !fStore.writes[0].Complete {
			t.Fatalf("unsliced complete scope must pass Complete=true to FindingStore in parity with Neo4j retraction, got %+v", fStore.writes)
		}
		if len(writer.retracts) != 3 {
			t.Fatalf("unsliced scope must retract all 3 listed services (carry-forward expiry contract), got %+v", writer.retracts)
		}
	})

	// 1b. Dedicated single-service slice isolates both Neo4j retraction and Postgres scope-partitioned Complete=true writes.
	t.Run("dedicated guardduty slice isolates Neo4j retraction and Postgres writes", func(t *testing.T) {
		t.Parallel()
		const slicedScope = "aws:123456789012:us-east-1:guardduty"
		writer := &extendedRecordingGraphWriter{listedScopeSources: []string{"guardduty", "inspector2", "securityhub"}}
		fStore := &stubFindingStore{}
		h := Handler{
			FactLoader: stubFactLoader{envelopes: []facts.Envelope{
				{
					FactID: "gd-slice-1", FactKind: cloud.SecurityFindingFactKind, SchemaVersion: "1.0.0",
					ScopeID: slicedScope, GenerationID: "g-slice-1",
					Payload: baseFindingPayload("gd-id", "gd-dk", "guardduty", "HIGH", "ACTIVE", nil),
				},
			}},
			GraphWriter:  writer,
			FindingStore: fStore,
		}
		if _, err := h.Handle(context.Background(), reducercontract.Intent{
			IntentID: "i-slice-1", Domain: reducercontract.DomainCloudSecurityFindingMaterialization,
			ScopeID: slicedScope, GenerationID: "g-slice-1",
		}); err != nil {
			t.Fatalf("Handle() error = %v", err)
		}
		if len(fStore.writes) != 1 || !fStore.writes[0].Complete || fStore.writes[0].ScopeID != slicedScope {
			t.Fatalf("sliced scope must pass Complete=true scoped strictly to %s, got %+v", slicedScope, fStore.writes)
		}
		if len(writer.retracts) != 1 || writer.retracts[0].sourceService != "guardduty" {
			t.Fatalf("sliced scope must retract only guardduty in Neo4j, got %+v", writer.retracts)
		}
	})

	// 2. TA-resource-only generation must NEVER wipe active CloudSecurityFinding nodes!
	t.Run("ta-resource-only generation does not retract findings", func(t *testing.T) {
		t.Parallel()
		const sharedScope = "aws:123456789012:us-east-1"
		writer := &extendedRecordingGraphWriter{listedScopeSources: []string{"guardduty", "securityhub"}}
		fStore := &stubFindingStore{}
		h := Handler{
			FactLoader: stubFactLoader{envelopes: []facts.Envelope{
				{
					FactID: "ta-r-only", FactKind: cloud.TrustedAdvisorResourceFactKind, SchemaVersion: "1.0.0",
					ScopeID: sharedScope, GenerationID: "g-ta-res",
					Payload: map[string]any{
						"provider": "aws", "account_id": "123456789012", "check_id": "c1",
						"resource_id": "r1", "dedup_key": "dk-r1", "status": "WARNING",
					},
				},
			}},
			GraphWriter:  writer,
			FindingStore: fStore,
		}
		if _, err := h.Handle(context.Background(), reducercontract.Intent{
			IntentID: "i2", Domain: reducercontract.DomainCloudSecurityFindingMaterialization,
			ScopeID: sharedScope, GenerationID: "g-ta-res",
		}); err != nil {
			t.Fatalf("Handle() error = %v", err)
		}
		if len(writer.retracts) != 0 || len(fStore.writes) != 0 {
			t.Fatalf("TA-resource-only batch must NOT retract findings: retracts=%+v fStore=%+v", writer.retracts, fStore.writes)
		}
	})

	// 3. Zero-row pruning alignment:
	//    (a) TA check present with 0 flagged resources -> prunes TrustedAdvisorResourcesStore (Complete=true, Rows=nil).
	//    (b) organizations slice with 0 accounts -> prunes AccountMetadataStore (Complete=true, Rows=nil).
	//    (c) inspector2 slice with posture facts & 0 findings -> prunes FindingStore (Complete=true, Rows=nil) & retracts inspector2 in Neo4j.
	t.Run("zero-row pruning alignment across TA, Organizations, and Inspector2", func(t *testing.T) {
		t.Parallel()

		// (a) TA check with 0 resources
		taResStore := &stubTAResourcesStore{}
		hTA := Handler{
			FactLoader: stubFactLoader{envelopes: []facts.Envelope{{
				FactID: "ta-ok", FactKind: cloud.TrustedAdvisorCheckFactKind, SchemaVersion: "1.0.0",
				ScopeID: "aws:123456789012:us-east-1:trustedadvisor", GenerationID: "g-ok",
				Payload: map[string]any{
					"provider": "aws", "account_id": "123456789012", "check_id": "c-ok",
					"dedup_key": "dk-ok", "name": "All Good", "status": "OK", "source": "ta_check",
					"error_count": int64(0), "warning_count": int64(0), "ok_count": int64(5), "suppressed_count": int64(0),
				},
			}}},
			GraphWriter:                  &extendedRecordingGraphWriter{},
			TrustedAdvisorResourcesStore: taResStore,
		}
		if _, err := hTA.Handle(context.Background(), reducercontract.Intent{
			IntentID: "i-ta-zero", Domain: reducercontract.DomainCloudSecurityFindingMaterialization,
			ScopeID: "aws:123456789012:us-east-1:trustedadvisor", GenerationID: "g-ok",
		}); err != nil {
			t.Fatalf("hTA.Handle() error = %v", err)
		}
		if len(taResStore.writes) != 1 || !taResStore.writes[0].Complete || len(taResStore.writes[0].Rows) != 0 {
			t.Fatalf("expected TrustedAdvisorResourcesStore Complete=true zero-row prune, got %+v", taResStore.writes)
		}

		// (b) organizations slice with 0 accounts
		acctStore := &stubAccountMetadataStore{}
		hOrg := Handler{
			FactLoader:           stubFactLoader{envelopes: nil},
			GraphWriter:          &extendedRecordingGraphWriter{},
			AccountMetadataStore: acctStore,
		}
		if _, err := hOrg.Handle(context.Background(), reducercontract.Intent{
			IntentID: "i-org-zero", Domain: reducercontract.DomainCloudSecurityFindingMaterialization,
			ScopeID: "aws:123456789012:us-east-1:organizations", GenerationID: "g-org-0",
		}); err != nil {
			t.Fatalf("hOrg.Handle() error = %v", err)
		}
		if len(acctStore.writes) != 1 || !acctStore.writes[0].Complete || len(acctStore.writes[0].Rows) != 0 {
			t.Fatalf("expected AccountMetadataStore Complete=true zero-row prune on organizations slice, got %+v", acctStore.writes)
		}

		// (c) inspector2 slice with posture facts & 0 findings
		inspWriter := &extendedRecordingGraphWriter{listedScopeSources: []string{"inspector2"}}
		inspFindingStore := &stubFindingStore{}
		hInsp := Handler{
			FactLoader: stubFactLoader{envelopes: []facts.Envelope{{
				FactID: "p-zero", FactKind: cloud.ResourceVulnerabilityPostureFactKind, SchemaVersion: "1.0.0",
				ScopeID: "aws:123456789012:us-east-1:inspector2", GenerationID: "g-insp-0",
				Payload: map[string]any{
					"provider": "aws", "source_service": "inspector2", "account_id": "123456789012",
					"region": "us-east-1", "resource_type": "aws_ec2_instance", "resource_id": "i-clean",
					"scan_status":    "ACTIVE",
					"critical_count": int64(0), "high_count": int64(0), "medium_count": int64(0),
					"low_count": int64(0), "informational_count": int64(0), "total_findings_count": int64(0),
					"public_exploit_count": int64(0), "critical_with_exploit_and_fix_count": int64(0),
					"fix_os_update": int64(0), "fix_kernel_reboot": int64(0), "fix_app_dep": int64(0), "no_fix_yet": int64(0),
				},
			}}},
			GraphWriter:  inspWriter,
			FindingStore: inspFindingStore,
		}
		if _, err := hInsp.Handle(context.Background(), reducercontract.Intent{
			IntentID: "i-insp-zero", Domain: reducercontract.DomainCloudSecurityFindingMaterialization,
			ScopeID: "aws:123456789012:us-east-1:inspector2", GenerationID: "g-insp-0",
		}); err != nil {
			t.Fatalf("hInsp.Handle() error = %v", err)
		}
		if len(inspFindingStore.writes) != 1 || !inspFindingStore.writes[0].Complete || len(inspFindingStore.writes[0].Rows) != 0 {
			t.Fatalf("expected Inspector2 zero-finding Postgres prune Complete=true, got %+v", inspFindingStore.writes)
		}
		// The slice also retracts the legacy inspector token (#12543).
		if len(inspWriter.retracts) != 2 ||
			inspWriter.retracts[0].sourceService != "inspector" || len(inspWriter.retracts[0].activeUIDs) != 0 ||
			inspWriter.retracts[1].sourceService != "inspector2" || len(inspWriter.retracts[1].activeUIDs) != 0 {
			t.Fatalf("expected Inspector2 zero-finding Neo4j retract, got %+v", inspWriter.retracts)
		}
	})
}

func TestBuildFindingStoreRowsMultiResourceAndCoalescingAndPostureDedup(t *testing.T) {
	t.Parallel()

	digest := "sha256:" + strings.Repeat("e", 64)
	p1 := baseFindingPayload("f-1", "dk-dup", "inspector2", "MEDIUM", "ACTIVE", []map[string]any{
		{"resource_type": "aws_ec2_instance", "resource_id": "i-first"},
		{
			"resource_type":   "aws_ecr_image",
			"platform":        "LINUX_ARM64",
			"image_digest":    digest,
			"repository_name": "billing",
			"image_tags":      []string{"v3.1"},
		},
	})
	p1["archived_count"] = int64(2)
	p1["epss_score"] = 0.25

	p2 := baseFindingPayload("f-2", "dk-dup", "inspector2", "CRITICAL", "ACTIVE", nil)
	p2["archived_count"] = int64(7)
	p2["epss_score"] = 0.91

	now := time.Date(2026, 12, 10, 16, 0, 0, 0, time.UTC)
	decoded, _, err := decodeFindingEnvelopes("aws:123456789012:us-east-1:inspector2", nil, []facts.Envelope{
		{FactID: "f-1", FactKind: cloud.SecurityFindingFactKind, SchemaVersion: "1.0.0", ObservedAt: now, Payload: p1},
		{FactID: "f-2", FactKind: cloud.SecurityFindingFactKind, SchemaVersion: "1.0.0", ObservedAt: now, Payload: p2},
	})
	if err != nil {
		t.Fatalf("decodeFindingEnvelopes() error = %v", err)
	}
	pgRows, snapRows := buildFindingStoreRows("aws:123456789012:us-east-1:inspector2", "g1", decoded, generationFence{observedAt: now, fencingToken: 9})
	if len(pgRows) != 1 || len(snapRows) != 1 {
		t.Fatalf("expected 1 coalesced finding row and 1 snapshot row, got pg=%d snap=%d", len(pgRows), len(snapRows))
	}
	r := pgRows[0]
	if r.Platform != "LINUX_ARM64" || r.ImageDigest != digest || r.RepositoryName != "billing" || !slices.Equal(r.ImageTags, []string{"v3.1"}) {
		t.Fatalf("AffectedResources[1] image fields were lost: %+v", r)
	}
	if r.SeverityLabel != "CRITICAL" || r.ArchivedCount != 7 || r.EPSSScore == nil || *r.EPSSScore != 0.91 {
		t.Fatalf("duplicate finding coalescing did not keep max severity/archived_count/epss_score: %+v", r)
	}

	// Duplicate posture facts for same UID must deduplicate graphRows, pgRows, and snapRows cleanly (keeping latest).
	posturePayload := func(crit int64) map[string]any {
		return map[string]any{
			"provider": "aws", "source_service": "inspector2", "account_id": "123456789012",
			"region": "us-east-1", "resource_type": "aws_ec2_instance", "resource_id": "i-dup",
			"scan_status": "ACTIVE", "critical_count": crit, "high_count": int64(0),
			"medium_count": int64(0), "low_count": int64(0), "informational_count": int64(0),
			"total_findings_count": crit, "public_exploit_count": int64(0),
			"critical_with_exploit_and_fix_count": int64(0), "fix_os_update": int64(0),
			"fix_kernel_reboot": int64(0), "fix_app_dep": int64(0), "no_fix_yet": crit,
		}
	}
	decodedPostures, _, err := decodePostureEnvelopes("aws:123456789012:us-east-1:inspector2", []facts.Envelope{
		{FactID: "p-old", FactKind: cloud.ResourceVulnerabilityPostureFactKind, SchemaVersion: "1.0.0", ObservedAt: now, Payload: posturePayload(1)},
		{FactID: "p-new", FactKind: cloud.ResourceVulnerabilityPostureFactKind, SchemaVersion: "1.0.0", ObservedAt: now.Add(time.Minute), Payload: posturePayload(4)},
	})
	if err != nil {
		t.Fatalf("decodePostureEnvelopes() error = %v", err)
	}
	gRows, pRows, pSnaps, _, _ := materializePostureRows("aws:123456789012:us-east-1:inspector2", "g1", decodedPostures, nil, containerImageIndex{}, generationFence{observedAt: now})
	if len(gRows) != 1 || len(pRows) != 1 || len(pSnaps) != 1 || gRows[0].CriticalCount != 4 || pRows[0].CriticalCount != 4 {
		t.Fatalf("duplicate posture rows not deduplicated to latest: g=%+v p=%+v s=%+v", gRows, pRows, pSnaps)
	}
}

func TestUnwiredContainerImageLookupFailsClosed(t *testing.T) {
	t.Parallel()

	digest := "sha256:" + strings.Repeat("f", 64)
	if edge, ok := resolveContainerImageByDigest(digest, "payments", "LINUX_AMD64", []string{"v1"}, containerImageIndex{hasProbe: false}); ok || edge.ImageUID != "" {
		t.Fatalf("unwired ContainerImageLookup must fail closed, got (%+v, %v)", edge, ok)
	}

	// Handler without ContainerImageLookup must emit 0 image edges and not count matchedEdges.
	payload := baseFindingPayload("f-img", "dk-img", "inspector2", "HIGH", "ACTIVE", []map[string]any{
		{"resource_type": "aws_ecr_image", "image_digest": digest, "repository_name": "payments"},
	})
	writer := &recordingGraphWriter{}
	h := Handler{
		FactLoader: stubFactLoader{envelopes: []facts.Envelope{{
			FactID: "f-img", FactKind: cloud.SecurityFindingFactKind, SchemaVersion: "1.0.0",
			ScopeID: "aws:123456789012:us-east-1:inspector2", GenerationID: "g1", Payload: payload,
		}}},
		ResourceLookup: stubResourceLookup{}, // does NOT implement ContainerImageLookup!
		GraphWriter:    writer,
	}
	res, err := h.Handle(context.Background(), reducercontract.Intent{
		IntentID: "i-unwired", Domain: reducercontract.DomainCloudSecurityFindingMaterialization,
		ScopeID: "aws:123456789012:us-east-1:inspector2", GenerationID: "g1",
	})
	if err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if len(writer.writes) != 1 || len(writer.writes[0]) != 1 || len(writer.writes[0][0].AffectedImageEdges) != 0 {
		t.Fatalf("expected 0 image edges when ContainerImageLookup is unwired, got %+v", writer.writes)
	}
	if res.CanonicalWrites != 1 {
		t.Fatalf("CanonicalWrites = %d, want 1 (node only, 0 over-counted image edges)", res.CanonicalWrites)
	}
}
