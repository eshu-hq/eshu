// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package finding

import (
	"context"
	"io"
	"log/slog"
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
	testlogging "github.com/eshu-hq/eshu/go/internal/testutil/logging"
)

func captureDelegatedAdminLogs(t *testing.T) func() []map[string]any {
	t.Helper()
	capture := &captureLogHandler{}
	_ = testlogging.CaptureSlogDefault(t, func(_ io.Writer) slog.Handler { return capture })
	return func() []map[string]any {
		capture.mu.Lock()
		defer capture.mu.Unlock()
		var out []map[string]any
		for _, rec := range capture.records {
			if rec.msg != "delegated cloud security findings admitted" {
				continue
			}
			out = append(out, rec.attrs)
		}
		capture.records = nil
		return out
	}
}

func TestDelegatedAdminFindingAdmitsMemberResourceAndEdgeLessMember(t *testing.T) {
	logs := captureDelegatedAdminLogs(t)

	const (
		adminAcct    = "111111111111"
		member1Acct  = "222222222222"
		member2Acct  = "444444444444"
		thirdAcct    = "333333333333"
		adminScope   = "aws:111111111111:us-east-1:guardduty"
		member1Scope = "aws:222222222222:us-east-1"
		thirdScope   = "aws:333333333333:us-east-1"
	)

	member1ARN := "arn:aws:ec2:us-east-1:222222222222:instance/i-member1"
	thirdARN := "arn:aws:ec2:us-east-1:333333333333:instance/i-third"
	missingMember2ARN := "arn:aws:ec2:us-east-1:444444444444:instance/i-no-activation"

	pAdmin := baseFindingPayload("gd-admin", "dk-admin", "guardduty", "MEDIUM", "ACTIVE", nil)
	pAdmin["account_id"] = adminAcct

	pMember1 := baseFindingPayload("gd-m1", "dk-m1", "guardduty", "CRITICAL", "ACTIVE", []map[string]any{
		{"resource_type": "aws_ec2_instance", "resource_arn": member1ARN, "resource_id": "i-member1"},
		// Attempt to reference a third-account resource ARN inside member1's finding.
		{"resource_type": "aws_ec2_instance", "resource_arn": thirdARN, "resource_id": "i-third"},
	})
	pMember1["account_id"] = member1Acct

	pMember1Second := baseFindingPayload("gd-m1-b", "dk-m1-b", "guardduty", "HIGH", "ACTIVE", nil)
	pMember1Second["account_id"] = member1Acct

	pMember2EdgeLess := baseFindingPayload("gd-m2", "dk-m2", "guardduty", "HIGH", "ACTIVE", []map[string]any{
		{"resource_type": "aws_ec2_instance", "resource_arn": missingMember2ARN, "resource_id": "i-no-activation"},
	})
	pMember2EdgeLess["account_id"] = member2Acct

	writer := &recordingGraphWriter{}
	handler := Handler{
		FactLoader: stubFactLoader{envelopes: []facts.Envelope{
			{FactID: "f-admin", FactKind: cloud.SecurityFindingFactKind, SchemaVersion: "1.0.0", ScopeID: adminScope, GenerationID: "gen-1", Payload: pAdmin},
			{FactID: "f-m1", FactKind: cloud.SecurityFindingFactKind, SchemaVersion: "1.0.0", ScopeID: adminScope, GenerationID: "gen-1", Payload: pMember1},
			{FactID: "f-m1-b", FactKind: cloud.SecurityFindingFactKind, SchemaVersion: "1.0.0", ScopeID: adminScope, GenerationID: "gen-1", Payload: pMember1Second},
			{FactID: "f-m2", FactKind: cloud.SecurityFindingFactKind, SchemaVersion: "1.0.0", ScopeID: adminScope, GenerationID: "gen-1", Payload: pMember2EdgeLess},
		}},
		ResourceLookup: stubResourceLookup{resources: []ResolvedResource{
			{
				UID: "aws:222222222222:us-east-1:aws_ec2_instance:i-member1", ARN: member1ARN,
				ResourceID: "i-member1", ResourceType: "aws_ec2_instance",
				AccountID: member1Acct, ScopeID: member1Scope,
			},
			// Spoofed/mis-scoped resource claiming member1Acct but sitting in thirdAcct's AWS scope: MUST NOT match!
			{
				UID: "aws:222222222222:us-east-1:aws_ec2_instance:i-third-scope", ARN: thirdARN,
				ResourceID: "i-third", ResourceType: "aws_ec2_instance",
				AccountID: member1Acct, ScopeID: thirdScope,
			},
			// Third-account resource: MUST NOT match!
			{
				UID: "aws:333333333333:us-east-1:aws_ec2_instance:i-third", ARN: thirdARN,
				ResourceID: "i-third", ResourceType: "aws_ec2_instance",
				AccountID: thirdAcct, ScopeID: thirdScope,
			},
			// Synthetic tenant resource: MUST NOT match AWS intent!
			{
				UID: "aws:444444444444:us-east-1:aws_ec2_instance:i-no-activation", ARN: missingMember2ARN,
				ResourceID: "i-no-activation", ResourceType: "aws_ec2_instance",
				AccountID: member2Acct, ScopeID: "scope-tenant-other",
			},
		}},
		GraphWriter:            writer,
		DelegatedAdminAccounts: map[string]struct{}{adminAcct: {}},
	}

	res, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID: "i-delegated", Domain: reducercontract.DomainCloudSecurityFindingMaterialization,
		ScopeID: adminScope, GenerationID: "gen-1",
	})
	if err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if got := res.SubSignals["input_invalid_facts"]; got != 0 {
		t.Fatalf("SubSignals[input_invalid_facts] = %v, want 0 (delegated findings admitted)", got)
	}
	if len(writer.writes) != 1 {
		t.Fatalf("write batches = %d, want 1", len(writer.writes))
	}
	if len(writer.writes[0]) != 4 {
		t.Fatalf("written rows = %d, want 4", len(writer.writes[0]))
	}

	byDedup := make(map[string]int, len(writer.writes[0]))
	for i, r := range writer.writes[0] {
		byDedup[r.DedupKey] = i
	}
	m1Row := writer.writes[0][byDedup["dk-m1"]]
	if m1Row.AccountID != member1Acct {
		t.Fatalf("member1 row AccountID = %q, want %q", m1Row.AccountID, member1Acct)
	}
	if !slices.Contains(m1Row.ScopeIDs, adminScope) {
		t.Fatalf("member1 row ScopeIDs = %v, want to contain %q", m1Row.ScopeIDs, adminScope)
	}
	if len(m1Row.AffectedResourceEdges) != 1 || m1Row.AffectedResourceEdges[0].ResourceUID != "aws:222222222222:us-east-1:aws_ec2_instance:i-member1" {
		t.Fatalf("member1 edges = %+v, want only member1's own-partition resource", m1Row.AffectedResourceEdges)
	}
	// Verify UID matches what member1's own scope would compute so they coalesce!
	wantSharedUID := ComputeUID(member1Scope+":guardduty", member1Acct, "us-east-1", "dk-m1")
	if m1Row.UID != wantSharedUID {
		t.Fatalf("delegated UID = %q, want %q (coalesce with member scope)", m1Row.UID, wantSharedUID)
	}

	m2Row := writer.writes[0][byDedup["dk-m2"]]
	if m2Row.AccountID != member2Acct {
		t.Fatalf("member2 row AccountID = %q, want %q", m2Row.AccountID, member2Acct)
	}
	if len(m2Row.AffectedResourceEdges) != 0 {
		t.Fatalf("edge-less member2 edges = %+v, want 0 (no fabricated or cross-partition edge)", m2Row.AffectedResourceEdges)
	}

	// Verify exactly one structured telemetry record for delegated findings.
	gotLogs := logs()
	if len(gotLogs) != 1 {
		t.Fatalf("delegated admission logs = %v, want 1", gotLogs)
	}
	rec := gotLogs[0]
	if rec["scope_id"] != adminScope || rec["generation_id"] != "gen-1" {
		t.Fatalf("log scope/gen = %v", rec)
	}
	if rec["delegated_member_accounts"] != int64(2) || rec["delegated_findings"] != int64(3) {
		t.Fatalf("log counts = accounts:%v findings:%v, want 2 and 3",
			rec["delegated_member_accounts"], rec["delegated_findings"])
	}
}

func TestDelegatedAdminTelemetrySilentForSameAccountAndNonAWSScopes(t *testing.T) {
	logs := captureDelegatedAdminLogs(t)

	for _, tc := range []struct {
		name      string
		scopeID   string
		accountID string
	}{
		{"same account AWS scope", "aws:111111111111:us-east-1:guardduty", "111111111111"},
		{"non-AWS synthetic scope", "scope-tenant-a", "222222222222"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := baseFindingPayload("gd-1", "dk-1", "guardduty", "LOW", "ACTIVE", nil)
			p["account_id"] = tc.accountID
			handler := Handler{
				FactLoader: stubFactLoader{envelopes: []facts.Envelope{
					{FactID: "f-1", FactKind: cloud.SecurityFindingFactKind, SchemaVersion: "1.0.0", ScopeID: tc.scopeID, GenerationID: "gen-1", Payload: p},
				}},
				GraphWriter: &recordingGraphWriter{},
			}
			if _, err := handler.Handle(context.Background(), reducercontract.Intent{
				IntentID: "i-1", Domain: reducercontract.DomainCloudSecurityFindingMaterialization,
				ScopeID: tc.scopeID, GenerationID: "gen-1",
			}); err != nil {
				t.Fatalf("Handle() error = %v", err)
			}
			if got := logs(); len(got) != 0 {
				t.Fatalf("expected 0 delegated logs for %s, got %v", tc.name, got)
			}
		})
	}
}

func TestForeignAccountPostureWarningAttemptControlPlaneAndTAStayQuarantined(t *testing.T) {
	t.Parallel()

	const (
		adminScope = "aws:111111111111:us-east-1"
		memberAcct = "222222222222"
	)
	foreignPosture := postureFactEnvelope("p-foreign", "i-m", false)
	foreignPosture.ScopeID = adminScope
	foreignPosture.GenerationID = "gen-1"
	foreignPosture.Payload["account_id"] = memberAcct

	envelopes := []facts.Envelope{
		foreignPosture,
		{
			FactID: "w-foreign", FactKind: cloud.AWSWarningFactKind, SchemaVersion: "1.0.0",
			ScopeID: adminScope, GenerationID: "gen-1",
			Payload: map[string]any{
				"account_id": memberAcct, "region": "us-east-1", "service_kind": "guardduty",
				"warning_kind": "loader_failed", "error_class": "access_denied",
			},
		},
		{
			FactID: "a-foreign", FactKind: cloud.AWSServiceAttemptFactKind, SchemaVersion: "1.0.0",
			ScopeID: adminScope, GenerationID: "gen-1",
			Payload: map[string]any{
				"account_id": memberAcct, "region": "us-east-1", "service_kind": "guardduty",
				"outcome": "succeeded",
			},
		},
		{
			FactID: "cp-foreign", FactKind: cloud.AWSResourceFactKind, SchemaVersion: "1.0.0",
			ScopeID: adminScope, GenerationID: "gen-1",
			Payload: map[string]any{
				"account_id": memberAcct, "region": "us-east-1", "resource_type": "aws_guardduty_detector",
				"resource_id": "det-member",
			},
		},
		{
			FactID: "ta-chk-foreign", FactKind: cloud.TrustedAdvisorCheckFactKind, SchemaVersion: "1.0.0",
			ScopeID: adminScope, GenerationID: "gen-1",
			Payload: map[string]any{
				"provider": "aws", "account_id": memberAcct, "check_id": "chk-m",
				"dedup_key": "dk-chk-m", "name": "Check", "status": "WARNING", "source": "ta_check",
				"error_count": int64(0), "warning_count": int64(1), "ok_count": int64(0), "suppressed_count": int64(0),
			},
		},
		{
			FactID: "ta-res-foreign", FactKind: cloud.TrustedAdvisorResourceFactKind, SchemaVersion: "1.0.0",
			ScopeID: adminScope, GenerationID: "gen-1",
			Payload: map[string]any{
				"provider": "aws", "account_id": memberAcct, "check_id": "chk-m",
				"dedup_key": "dk-res-m", "resource_id": "r-m", "status": "WARNING",
			},
		},
	}

	qWriter := &recordingQuarantineWriter{}
	ctx := factdecode.WithQuarantineWriter(context.Background(), qWriter)
	writer := &extendedRecordingGraphWriter{}
	handler := Handler{
		FactLoader:  stubFactLoader{envelopes: envelopes},
		GraphWriter: writer,
	}
	res, err := handler.Handle(ctx, reducercontract.Intent{
		IntentID: "i-foreign-nonfinding", Domain: reducercontract.DomainCloudSecurityFindingMaterialization,
		ScopeID: adminScope, GenerationID: "gen-1",
	})
	if err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if got := res.SubSignals["input_invalid_facts"]; got != 6 {
		t.Fatalf("SubSignals[input_invalid_facts] = %v, want 6 (all non-finding foreign facts quarantined)", got)
	}
	if len(qWriter.records) != 6 {
		t.Fatalf("quarantine records = %d, want 6: %+v", len(qWriter.records), qWriter.records)
	}
	for _, rec := range qWriter.records {
		if rec.MissingField != "account_id" {
			t.Fatalf("quarantined fact %s missing_field = %q, want account_id", rec.FactID, rec.MissingField)
		}
	}
	var totalFindingRows int
	for _, batch := range writer.writes {
		totalFindingRows += len(batch)
	}
	if totalFindingRows != 0 || len(writer.postureWrites) != 0 || len(writer.taWrites) != 0 {
		t.Fatalf("unexpected writes for foreign non-finding facts: findings=%d postures=%d ta=%d",
			totalFindingRows, len(writer.postureWrites), len(writer.taWrites))
	}
}

func TestSharesScopePartitionAndPostureTASameAccountRegression(t *testing.T) {
	t.Parallel()

	const (
		adminAcct    = "111111111111"
		memberAcct   = "222222222222"
		thirdAcct    = "333333333333"
		adminScope   = "aws:111111111111:us-east-1:guardduty"
		adminSibling = "aws:111111111111:us-west-2:core"
		memberScope  = "aws:222222222222:us-east-1"
		thirdScope   = "aws:333333333333:us-east-1"
	)

	// Same-account callers (posture/TA/same-account findings): bit-for-bit identical.
	for _, tc := range []struct {
		name     string
		resScope string
		intent   string
		finding  string
		want     bool
	}{
		{"same-acct empty resource scope", "", adminScope, adminAcct, true},
		{"same-acct exact intent scope", adminScope, adminScope, adminAcct, true},
		{"same-acct sibling AWS scope", adminSibling, adminScope, adminAcct, true},
		{"same-acct foreign AWS scope rejected", memberScope, adminScope, adminAcct, false},
		{"same-acct synthetic scope rejected", "scope-tenant-a", adminScope, adminAcct, false},
		{"delegated member AWS scope admitted", memberScope, adminScope, memberAcct, true},
		{"delegated member empty scope admitted", "", adminScope, memberAcct, true},
		{"delegated empty finding account rejected", memberScope, adminScope, "", false},
		{"delegated member third-account scope rejected", thirdScope, adminScope, memberAcct, false},
		{"delegated member synthetic scope rejected", "scope-tenant-a", adminScope, memberAcct, false},
		{"non-AWS intent exact match admitted", "scope-tenant-a", "scope-tenant-a", memberAcct, true},
		{"non-AWS intent empty resource scope rejected", "", "scope-tenant-a", memberAcct, false},
		{"non-AWS intent other scope rejected", "scope-tenant-b", "scope-tenant-a", memberAcct, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := sharesScopePartition(tc.resScope, tc.intent, tc.finding); got != tc.want {
				t.Fatalf("sharesScopePartition(%q, %q, %q) = %v, want %v",
					tc.resScope, tc.intent, tc.finding, got, tc.want)
			}
		})
	}

	// Pin posture and TA same-account resolution via materializePostureRows / materializeTrustedAdvisorRows.
	arnOwn := "arn:aws:ec2:us-east-1:111111111111:instance/i-own"
	arnBadScope := "arn:aws:ec2:us-east-1:111111111111:instance/i-bad-scope"
	resolved := map[string][]ResolvedResource{
		adminAcct: {
			{UID: "r-own", ARN: arnOwn, ResourceID: "i-own", ResourceType: "aws_ec2_instance", AccountID: adminAcct, ScopeID: adminSibling},
			{UID: "r-bad", ARN: arnBadScope, ResourceID: "i-bad-scope", ResourceType: "aws_ec2_instance", AccountID: adminAcct, ScopeID: memberScope},
		},
	}
	pOwn := postureFactEnvelope("p-own", "i-own", false)
	pOwn.Payload["account_id"] = adminAcct
	pOwn.Payload["resource_arn"] = arnOwn
	pBad := postureFactEnvelope("p-bad", "i-bad-scope", false)
	pBad.Payload["account_id"] = adminAcct
	pBad.Payload["resource_arn"] = arnBadScope
	postureEnvs, postureQ, err := decodePostureEnvelopes(adminScope, []facts.Envelope{pOwn, pBad})
	if err != nil || len(postureQ) != 0 {
		t.Fatalf("decodePostureEnvelopes() err=%v quarantined=%+v", err, postureQ)
	}
	pRows, _, _, pMatched, pUnres := materializePostureRows(adminScope, "gen-1", postureEnvs, resolved, containerImageIndex{}, generationFence{})
	if len(pRows) != 2 || pMatched != 1 || pUnres != 1 {
		t.Fatalf("posture resolution: rows=%d matched=%d unres=%d, want 2/1/1", len(pRows), pMatched, pUnres)
	}

	taChecks, taRes, taQ, err := decodeTrustedAdvisorEnvelopes(adminScope, []facts.Envelope{
		{
			FactID: "ta-c", FactKind: cloud.TrustedAdvisorCheckFactKind, SchemaVersion: "1.0.0",
			Payload: map[string]any{
				"provider": "aws", "account_id": adminAcct, "check_id": "chk-1",
				"dedup_key": "dk-1", "name": "Check", "status": "WARNING", "source": "ta_check",
				"error_count": int64(0), "warning_count": int64(1), "ok_count": int64(0), "suppressed_count": int64(0),
			},
		},
		{
			FactID: "ta-r-own", FactKind: cloud.TrustedAdvisorResourceFactKind, SchemaVersion: "1.0.0",
			Payload: map[string]any{
				"provider": "aws", "account_id": adminAcct, "check_id": "chk-1",
				"dedup_key": "dk-r-own", "resource_id": "i-own", "resource_arn": arnOwn, "status": "WARNING",
			},
		},
		{
			FactID: "ta-r-bad", FactKind: cloud.TrustedAdvisorResourceFactKind, SchemaVersion: "1.0.0",
			Payload: map[string]any{
				"provider": "aws", "account_id": adminAcct, "check_id": "chk-1",
				"dedup_key": "dk-r-bad", "resource_id": "i-bad-scope", "resource_arn": arnBadScope, "status": "WARNING",
			},
		},
	})
	if err != nil || len(taQ) != 0 {
		t.Fatalf("decodeTrustedAdvisorEnvelopes() err=%v quarantined=%+v", err, taQ)
	}
	taRows, _, _, taMatched, taUnres := materializeTrustedAdvisorRows(adminScope, "gen-1", taChecks, taRes, resolved, securityHubDedupIndex{}, generationFence{})
	if len(taRows) != 1 || taMatched != 1 || taUnres != 1 {
		t.Fatalf("TA resolution: rows=%d matched=%d unres=%d, want 1/1/1", len(taRows), taMatched, taUnres)
	}
}

func TestForeignAccountAWSFindingFormatAndProviderNarrowing(t *testing.T) {
	t.Parallel()

	const adminScope = "aws:111111111111:us-east-1:guardduty"

	for _, tc := range []struct {
		name           string
		scopeID        string
		provider       string
		accountID      string
		wantQuarantine bool
	}{
		{"foreign garbage account quarantined", adminScope, "aws", "not-an-account", true},
		{"foreign short account quarantined", adminScope, "aws", "12345", true},
		{"foreign 13-digit account quarantined", adminScope, "aws", "1234567890123", true},
		{"foreign all-zero account quarantined", adminScope, "aws", "000000000000", true},
		{"foreign non-AWS provider quarantined", adminScope, "gcp", "222222222222", true},
		{"foreign uppercase AWS provider valid 12-digit admitted", adminScope, "AWS", "222222222222", false},
		{"foreign leading-zero 12-digit AWS account admitted", adminScope, "aws", "000000000001", false},
		{"same account non-12-digit AWS scope unchanged", "aws:acct-custom:us-east-1:guardduty", "aws", "acct-custom", false},
		{"non-AWS scope foreign arbitrary account unchanged", "scope-tenant-a", "gcp", "proj-other", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			p := baseFindingPayload("gd-1", "dk-1", "guardduty", "HIGH", "ACTIVE", nil)
			p["provider"] = tc.provider
			p["account_id"] = tc.accountID

			qWriter := &recordingQuarantineWriter{}
			ctx := factdecode.WithQuarantineWriter(context.Background(), qWriter)
			writer := &recordingGraphWriter{}
			handler := Handler{
				FactLoader: stubFactLoader{envelopes: []facts.Envelope{
					{
						FactID: "f-1", FactKind: cloud.SecurityFindingFactKind, SchemaVersion: "1.0.0",
						ScopeID: tc.scopeID, GenerationID: "gen-1", Payload: p,
					},
				}},
				GraphWriter:            writer,
				DelegatedAdminAccounts: map[string]struct{}{"111111111111": {}},
			}
			res, err := handler.Handle(ctx, reducercontract.Intent{
				IntentID: "i-narrow", Domain: reducercontract.DomainCloudSecurityFindingMaterialization,
				ScopeID: tc.scopeID, GenerationID: "gen-1",
			})
			if err != nil {
				t.Fatalf("Handle() error = %v", err)
			}
			var written int
			for _, batch := range writer.writes {
				written += len(batch)
			}
			if tc.wantQuarantine {
				if got := res.SubSignals["input_invalid_facts"]; got != 1 {
					t.Fatalf("SubSignals[input_invalid_facts] = %v, want 1", got)
				}
				if len(qWriter.records) != 1 || qWriter.records[0].MissingField != "account_id" {
					t.Fatalf("quarantine records = %+v, want 1 with missing_field=account_id", qWriter.records)
				}
				if written != 0 {
					t.Fatalf("written rows = %d, want 0 for quarantined foreign finding", written)
				}
			} else {
				if got := res.SubSignals["input_invalid_facts"]; got != 0 {
					t.Fatalf("SubSignals[input_invalid_facts] = %v, want 0", got)
				}
				if len(qWriter.records) != 0 {
					t.Fatalf("quarantine records = %+v, want 0", qWriter.records)
				}
				if written != 1 {
					t.Fatalf("written rows = %d, want 1", written)
				}
			}
		})
	}
}

func TestDelegatedAdminDefaultDenyQuarantinesForeignAWSFinding(t *testing.T) {
	t.Parallel()

	const (
		adminScope     = "aws:111111111111:us-east-1:guardduty"
		memberAcct     = "222222222222"
		otherAdminAcct = "333333333333"
	)

	for _, tc := range []struct {
		name      string
		allowlist map[string]struct{}
	}{
		{"nil allowlist quarantines foreign AWS finding", nil},
		{"empty allowlist quarantines foreign AWS finding", map[string]struct{}{}},
		{"different allowlisted admin account quarantines unlisted scope", map[string]struct{}{otherAdminAcct: {}}},
		{"allowlisting payload account instead of scope account still quarantines", map[string]struct{}{memberAcct: {}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			p := baseFindingPayload("gd-foreign-denied", "dk-foreign-denied", "guardduty", "HIGH", "ACTIVE", nil)
			p["account_id"] = memberAcct

			qWriter := &recordingQuarantineWriter{}
			ctx := factdecode.WithQuarantineWriter(context.Background(), qWriter)
			writer := &recordingGraphWriter{}
			handler := Handler{
				FactLoader: stubFactLoader{envelopes: []facts.Envelope{
					{
						FactID: "f-foreign-denied", FactKind: cloud.SecurityFindingFactKind, SchemaVersion: "1.0.0",
						ScopeID: adminScope, GenerationID: "gen-1", Payload: p,
					},
				}},
				GraphWriter:            writer,
				DelegatedAdminAccounts: tc.allowlist,
			}

			res, err := handler.Handle(ctx, reducercontract.Intent{
				IntentID: "i-default-deny", Domain: reducercontract.DomainCloudSecurityFindingMaterialization,
				ScopeID: adminScope, GenerationID: "gen-1",
			})
			if err != nil {
				t.Fatalf("Handle() error = %v", err)
			}
			if got := res.SubSignals["input_invalid_facts"]; got != 1 {
				t.Fatalf("SubSignals[input_invalid_facts] = %v, want 1", got)
			}
			if len(qWriter.records) != 1 || qWriter.records[0].MissingField != "account_id" {
				t.Fatalf("quarantine records = %+v, want 1 with missing_field=account_id", qWriter.records)
			}
			var written int
			for _, batch := range writer.writes {
				written += len(batch)
			}
			if written != 0 {
				t.Fatalf("written rows = %d, want 0 for quarantined foreign finding", written)
			}
		})
	}
}
