// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package finding

import (
	"context"
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	secfinding "github.com/eshu-hq/eshu/go/internal/security/finding"
)

type stubFactLoader struct {
	envelopes []facts.Envelope
}

func (l stubFactLoader) ListFacts(
	_ context.Context,
	scopeID, generationID string,
) ([]facts.Envelope, error) {
	var out []facts.Envelope
	for _, env := range l.envelopes {
		if (env.ScopeID == "" || env.ScopeID == scopeID) &&
			(env.GenerationID == "" || env.GenerationID == generationID) {
			out = append(out, env)
		}
	}
	return out, nil
}

func (l stubFactLoader) LoadFactsByScopeGeneration(
	_ context.Context,
	scopeID, generationID string,
	factKinds []string,
) ([]facts.Envelope, error) {
	var out []facts.Envelope
	for _, env := range l.envelopes {
		if (env.ScopeID == "" || env.ScopeID == scopeID) &&
			(env.GenerationID == "" || env.GenerationID == generationID) &&
			slices.Contains(factKinds, env.FactKind) {
			out = append(out, env)
		}
	}
	return out, nil
}

type stubResourceLookup struct {
	resources []ResolvedResource
}

func (l stubResourceLookup) ResolveResources(_ context.Context, query ResourceQuery) ([]ResolvedResource, error) {
	var out []ResolvedResource
	for _, r := range l.resources {
		if r.AccountID != query.AccountID {
			continue
		}
		if slices.Contains(query.ARNs, r.ARN) ||
			slices.Contains(query.ResourceIDs, r.ResourceID) ||
			slices.Contains(query.UIDs, r.UID) {
			out = append(out, r)
		}
	}
	return out, nil
}

type retractCall struct {
	scopeIDs      []string
	accountIDs    []string
	sourceService string
	generationID  string
	activeUIDs    []string
}

type recordingGraphWriter struct {
	writes   [][]secfinding.Row
	retracts []retractCall
}

func (w *recordingGraphWriter) WriteCloudSecurityFindings(
	_ context.Context,
	rows []secfinding.Row,
	_, _ string,
) error {
	cp := make([]secfinding.Row, len(rows))
	copy(cp, rows)
	w.writes = append(w.writes, cp)
	return nil
}

func (w *recordingGraphWriter) RetractSourceRecords(
	_ context.Context,
	scopeIDs []string,
	accountIDs []string,
	sourceService string,
	generationID string,
	activeUIDs []string,
) error {
	w.retracts = append(w.retracts, retractCall{
		scopeIDs:      slices.Clone(scopeIDs),
		accountIDs:    slices.Clone(accountIDs),
		sourceService: sourceService,
		generationID:  generationID,
		activeUIDs:    slices.Clone(activeUIDs),
	})
	return nil
}

func baseFindingPayload(findingID, dedupKey, sourceService, severity, state string, affected []map[string]any) map[string]any {
	return map[string]any{
		"provider":           "aws",
		"source_service":     sourceService,
		"account_id":         "123456789012",
		"region":             "us-east-1",
		"finding_id":         findingID,
		"dedup_key":          dedupKey,
		"finding_type":       "UnauthorizedAccess:IAMUser/InstanceCredentialExfiltration.OutsideAWS",
		"severity_label":     severity,
		"record_state":       state,
		"affected_resources": affected,
	}
}

func TestPositiveResourceCorrelationAcrossEC2IAMAndS3(t *testing.T) {
	t.Parallel()

	const (
		scopeID = "aws:123456789012:us-east-1"
		genID   = "gen-1"
	)

	ec2ARN := "arn:aws:ec2:us-east-1:123456789012:instance/i-0abc123"
	iamARN := "arn:aws:iam::123456789012:role/app-role"
	s3ARN := "arn:aws:s3:::prod-audit-bucket"

	ec2UID := "aws:123456789012:us-east-1:aws_ec2_instance:i-0abc123"
	iamUID := "aws:123456789012:global:aws_iam_role:app-role"
	s3UID := "aws:123456789012:us-east-1:aws_s3_bucket:prod-audit-bucket"

	envelopes := []facts.Envelope{
		{
			FactID: "f-ec2", FactKind: cloud.SecurityFindingFactKind, SchemaVersion: "1.0.0",
			ScopeID: scopeID, GenerationID: genID,
			Payload: baseFindingPayload("gd-1", "dk-ec2", "guardduty", "HIGH", "ACTIVE", []map[string]any{
				{"resource_type": "aws_ec2_instance", "resource_id": "i-0abc123", "resource_arn": ec2ARN},
			}),
		},
		{
			FactID: "f-iam", FactKind: cloud.SecurityFindingFactKind, SchemaVersion: "1.0.0",
			ScopeID: scopeID, GenerationID: genID,
			Payload: baseFindingPayload("gd-2", "dk-iam", "guardduty", "CRITICAL", "ACTIVE", []map[string]any{
				{"resource_type": "aws_iam_role", "resource_arn": iamARN, "correlation_anchors": []string{iamARN}},
			}),
		},
		{
			FactID: "f-s3", FactKind: cloud.SecurityFindingFactKind, SchemaVersion: "1.0.0",
			ScopeID: scopeID, GenerationID: genID,
			Payload: baseFindingPayload("cfg-1", "dk-s3", "config", "MEDIUM", "ACTIVE", []map[string]any{
				{"resource_type": "aws_s3_bucket", "resource_id": "prod-audit-bucket"},
			}),
		},
	}

	writer := &recordingGraphWriter{}
	handler := Handler{
		FactLoader: stubFactLoader{envelopes: envelopes},
		ResourceLookup: stubResourceLookup{resources: []ResolvedResource{
			{UID: ec2UID, ARN: ec2ARN, ResourceID: "i-0abc123", ResourceType: "aws_ec2_instance", AccountID: "123456789012", ScopeID: scopeID},
			{UID: iamUID, ARN: iamARN, ResourceID: "app-role", ResourceType: "aws_iam_role", AccountID: "123456789012", ScopeID: "aws:123456789012:global"},
			{UID: s3UID, ARN: s3ARN, ResourceID: "prod-audit-bucket", ResourceType: "aws_s3_bucket", AccountID: "123456789012", ScopeID: scopeID},
		}},
		GraphWriter: writer,
	}

	res, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID: "i-pos", Domain: reducercontract.DomainCloudSecurityFindingMaterialization,
		ScopeID: scopeID, GenerationID: genID,
	})
	if err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if res.Status != reducercontract.ResultStatusSucceeded {
		t.Fatalf("Status = %s, want succeeded", res.Status)
	}
	if len(writer.writes) != 1 || len(writer.writes[0]) != 3 {
		t.Fatalf("writes = %+v, want 1 batch of 3 findings", writer.writes)
	}
	edgesByDedup := make(map[string][]string)
	for _, r := range writer.writes[0] {
		for _, e := range r.AffectedResourceEdges {
			edgesByDedup[r.DedupKey] = append(edgesByDedup[r.DedupKey], e.ResourceUID)
		}
	}
	if !slices.Equal(edgesByDedup["dk-ec2"], []string{ec2UID}) {
		t.Fatalf("dk-ec2 edges = %v, want [%s]", edgesByDedup["dk-ec2"], ec2UID)
	}
	if !slices.Equal(edgesByDedup["dk-iam"], []string{iamUID}) {
		t.Fatalf("dk-iam edges = %v, want [%s]", edgesByDedup["dk-iam"], iamUID)
	}
	if !slices.Equal(edgesByDedup["dk-s3"], []string{s3UID}) {
		t.Fatalf("dk-s3 edges = %v, want [%s]", edgesByDedup["dk-s3"], s3UID)
	}
}

func TestCrossSourceDedupAndTenantIsolation(t *testing.T) {
	t.Parallel()

	gdPayload := baseFindingPayload("gd-1", "shared-gd-arn", "guardduty", "CRITICAL", "ACTIVE", []map[string]any{
		{"resource_type": "aws_ec2_instance", "resource_id": "i-shared"},
	})
	gdPayload["last_seen_at"] = "2026-12-08T18:00:00Z"
	gdPayload["first_seen_at"] = "2026-12-08T16:00:00Z"
	gdPayload["actor_summary"] = map[string]any{"remote_ip": "198.51.100.7"}

	shPayload := baseFindingPayload("sh-1", "shared-gd-arn", "securityhub", "HIGH", "ACTIVE", []map[string]any{
		{"resource_type": "aws_iam_role", "resource_id": "role-extra"},
	})
	shPayload["last_seen_at"] = "2026-12-08T17:15:00Z"
	shPayload["first_seen_at"] = "2026-12-08T17:00:00Z"
	shPayload["title"] = "ASFF normalized title"

	writer := &recordingGraphWriter{}
	handler := Handler{
		FactLoader: stubFactLoader{envelopes: []facts.Envelope{
			{FactID: "f-gd", FactKind: cloud.SecurityFindingFactKind, SchemaVersion: "1.0.0", Payload: gdPayload},
			{FactID: "f-sh", FactKind: cloud.SecurityFindingFactKind, SchemaVersion: "1.0.0", Payload: shPayload},
		}},
		GraphWriter: writer,
	}

	if _, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID: "i-dedup", Domain: reducercontract.DomainCloudSecurityFindingMaterialization,
		ScopeID: "aws:123456789012:us-east-1", GenerationID: "gen-dedup",
	}); err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if len(writer.writes) != 1 || len(writer.writes[0]) != 1 {
		t.Fatalf("coalesced writes = %+v, want single finding node for GuardDuty + Security Hub", writer.writes)
	}
	merged := writer.writes[0][0]
	if merged.SourceService != "guardduty" {
		t.Fatalf("primary SourceService = %q, want guardduty", merged.SourceService)
	}
	if !slices.Equal(merged.SourceServices, []string{"guardduty", "securityhub"}) {
		t.Fatalf("SourceServices = %v, want [guardduty securityhub]", merged.SourceServices)
	}
	if merged.Title == nil || *merged.Title != "ASFF normalized title" {
		t.Fatalf("Title = %v, want fallback adopted ASFF title", merged.Title)
	}
	if merged.ActorSummary == nil || merged.ActorSummary.RemoteIP == nil || *merged.ActorSummary.RemoteIP != "198.51.100.7" {
		t.Fatalf("ActorSummary = %+v, want preserved GuardDuty remote IP", merged.ActorSummary)
	}
	if merged.LastSeenAt == nil || *merged.LastSeenAt != "2026-12-08T18:00:00Z" {
		t.Fatalf("LastSeenAt = %v, want latest 2026-12-08T18:00:00Z", merged.LastSeenAt)
	}

	// Cross-slice AWS scopes share UID; distinct synthetic tenant scopes do NOT collide.
	gdSliceUID := ComputeUID("aws:123456789012:us-east-1:guardduty", "123456789012", "us-east-1", "shared-gd-arn")
	shSliceUID := ComputeUID("aws:123456789012:us-east-1:securityhub", "123456789012", "us-east-1", "shared-gd-arn")
	if gdSliceUID != shSliceUID {
		t.Fatalf("AWS slice scopes produced distinct UIDs (%q != %q); want coalesced UID", gdSliceUID, shSliceUID)
	}
	tenantAUID := ComputeUID("scope-tenant-a", "123456789012", "us-east-1", "shared-gd-arn")
	tenantBUID := ComputeUID("scope-tenant-b", "123456789012", "us-east-1", "shared-gd-arn")
	if tenantAUID == tenantBUID {
		t.Fatalf("distinct tenant scopes collided on UID %q", tenantAUID)
	}
}

func TestNegativeCrossAccountCrossScopeMissingAndAmbiguousResources(t *testing.T) {
	t.Parallel()

	foreignAcctARN := "arn:aws:ec2:us-east-1:999988887777:instance/i-foreign"
	tenantBARN := "arn:aws:ec2:us-east-1:123456789012:instance/i-tenantb"
	missingARN := "arn:aws:ec2:us-east-1:123456789012:instance/i-missing"

	envelopes := []facts.Envelope{
		{
			FactID: "f-neg", FactKind: cloud.SecurityFindingFactKind, SchemaVersion: "1.0.0",
			Payload: baseFindingPayload("gd-neg", "dk-neg", "guardduty", "HIGH", "ACTIVE", []map[string]any{
				{"resource_type": "aws_ec2_instance", "resource_arn": foreignAcctARN},
				{"resource_type": "aws_ec2_instance", "resource_arn": tenantBARN},
				{"resource_type": "aws_ec2_instance", "resource_arn": missingARN},
				{"resource_type": "aws_ec2_instance", "resource_id": "dup-id"},
			}),
		},
	}

	writer := &recordingGraphWriter{}
	handler := Handler{
		FactLoader: stubFactLoader{envelopes: envelopes},
		ResourceLookup: stubResourceLookup{resources: []ResolvedResource{
			{UID: "aws:999988887777:us-east-1:aws_ec2_instance:i-foreign", ARN: foreignAcctARN, ResourceID: "i-foreign", AccountID: "999988887777", ScopeID: "scope-tenant-a"},
			{UID: "aws:123456789012:us-east-1:aws_ec2_instance:i-tenantb", ARN: tenantBARN, ResourceID: "i-tenantb", AccountID: "123456789012", ScopeID: "scope-tenant-b"},
			{UID: "aws:123456789012:us-east-1:aws_ec2_instance:dup-id", ARN: "arn:1", ResourceID: "dup-id", AccountID: "123456789012", ScopeID: "scope-tenant-a"},
			{UID: "aws:123456789012:us-west-2:aws_ec2_instance:dup-id", ARN: "arn:2", ResourceID: "dup-id", AccountID: "123456789012", ScopeID: "scope-tenant-a"},
		}},
		GraphWriter: writer,
	}

	if _, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID: "i-neg", Domain: reducercontract.DomainCloudSecurityFindingMaterialization,
		ScopeID: "scope-tenant-a", GenerationID: "gen-neg",
	}); err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if len(writer.writes) != 1 || len(writer.writes[0]) != 1 {
		t.Fatalf("writes = %+v, want 1 finding row", writer.writes)
	}
	if len(writer.writes[0][0].AffectedResourceEdges) != 0 {
		t.Fatalf("expected ZERO false AFFECTS edges across foreign-account, foreign-scope, missing, and ambiguous anchors; got %+v", writer.writes[0][0].AffectedResourceEdges)
	}
}

func TestMalformedPayloadsQuarantineWithoutPoisoningValidAndRetractPerSource(t *testing.T) {
	t.Parallel()

	invalidPayload := map[string]any{
		"provider":       "aws",
		"source_service": "guardduty",
		"account_id":     "123456789012",
		"region":         "us-east-1",
		"finding_id":     "bad-1",
		"dedup_key":      "dk-bad",
		"finding_type":   "Recon:EC2/Portscan",
		"severity_label": "INVALID_ENUM",
		"record_state":   "ACTIVE",
	}
	archivedPayload := baseFindingPayload("gd-arch", "dk-archived", "guardduty", "LOW", "ARCHIVED", nil)
	activePayload := baseFindingPayload("gd-act", "dk-active", "guardduty", "HIGH", "ACTIVE", nil)

	writer := &recordingGraphWriter{}
	handler := Handler{
		FactLoader: stubFactLoader{envelopes: []facts.Envelope{
			{FactID: "f-bad", FactKind: cloud.SecurityFindingFactKind, SchemaVersion: "1.0.0", Payload: invalidPayload},
			{FactID: "f-arch", FactKind: cloud.SecurityFindingFactKind, SchemaVersion: "1.0.0", Payload: archivedPayload},
			{FactID: "f-act", FactKind: cloud.SecurityFindingFactKind, SchemaVersion: "1.0.0", Payload: activePayload},
		}},
		GraphWriter: writer,
	}

	res, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID: "i-mix", Domain: reducercontract.DomainCloudSecurityFindingMaterialization,
		ScopeID: "aws:123456789012:us-east-1", GenerationID: "gen-2",
	})
	if err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if got := res.SubSignals["input_invalid_facts"]; got != 1 {
		t.Fatalf("SubSignals[input_invalid_facts] = %v, want 1", got)
	}
	if len(writer.writes) != 1 || len(writer.writes[0]) != 1 {
		t.Fatalf("writes = %+v, want only the 1 ACTIVE valid finding written", writer.writes)
	}
	if writer.writes[0][0].DedupKey != "dk-active" {
		t.Fatalf("written DedupKey = %q, want dk-active", writer.writes[0][0].DedupKey)
	}
	if len(writer.retracts) != 1 {
		t.Fatalf("retracts = %+v, want 1 source-scoped retract call for guardduty", writer.retracts)
	}
	rc := writer.retracts[0]
	if rc.sourceService != "guardduty" || rc.generationID != "gen-2" {
		t.Fatalf("retract = %+v, want source=guardduty gen=gen-2", rc)
	}
	if !slices.Equal(rc.activeUIDs, []string{writer.writes[0][0].UID}) {
		t.Fatalf("retract activeUIDs = %v, want [%s] (excluding archived finding so it retracts!)", rc.activeUIDs, writer.writes[0][0].UID)
	}
}

func TestAWSDelegatedAdminFindingAdmitsMemberAccountWithOwnPartitionEdge(t *testing.T) {
	t.Parallel()

	memberARN := "arn:aws:ec2:us-east-1:999988887777:instance/i-member"
	memberPayload := baseFindingPayload("gd-cross-acct", "dk-cross-acct", "guardduty", "CRITICAL", "ACTIVE", []map[string]any{
		{"resource_type": "aws_ec2_instance", "resource_arn": memberARN, "resource_id": "i-member"},
	})
	memberPayload["account_id"] = "999988887777"

	writer := &recordingGraphWriter{}
	handler := Handler{
		FactLoader: stubFactLoader{envelopes: []facts.Envelope{
			{
				FactID:        "f-cross-acct",
				FactKind:      cloud.SecurityFindingFactKind,
				SchemaVersion: "1.0.0",
				ScopeID:       "aws:111122223333:us-east-1:guardduty",
				GenerationID:  "gen-cross",
				Payload:       memberPayload,
			},
		}},
		ResourceLookup: stubResourceLookup{resources: []ResolvedResource{
			{
				UID:          "aws:999988887777:us-east-1:aws_ec2_instance:i-member",
				ARN:          memberARN,
				ResourceID:   "i-member",
				ResourceType: "aws_ec2_instance",
				AccountID:    "999988887777",
				ScopeID:      "",
			},
		}},
		GraphWriter:            writer,
		DelegatedAdminAccounts: map[string]struct{}{"111122223333": {}},
	}

	res, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "i-cross-acct",
		Domain:       reducercontract.DomainCloudSecurityFindingMaterialization,
		ScopeID:      "aws:111122223333:us-east-1:guardduty",
		GenerationID: "gen-cross",
	})
	if err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if got := res.SubSignals["input_invalid_facts"]; got != 0 {
		t.Fatalf("SubSignals[input_invalid_facts] = %v, want 0 (delegated-admin finding admitted)", got)
	}
	if len(writer.writes) != 1 || len(writer.writes[0]) != 1 {
		t.Fatalf("writes = %+v, want 1 materialized delegated finding", writer.writes)
	}
	got := writer.writes[0][0]
	if got.AccountID != "999988887777" || len(got.AffectedResourceEdges) != 1 || got.AffectedResourceEdges[0].ResourceUID != "aws:999988887777:us-east-1:aws_ec2_instance:i-member" {
		t.Fatalf("got delegated finding = %+v, want account 999988887777 with member edge", got)
	}
}

func TestSyntheticScopeRejectsUnscopedCloudResourcesWhileAWSScopeAllowsUnscopedSameAccount(t *testing.T) {
	t.Parallel()

	unscopedARN := "arn:aws:ec2:us-east-1:123456789012:instance/i-unscoped"
	resources := []ResolvedResource{
		{
			UID:          "aws:123456789012:us-east-1:aws_ec2_instance:i-unscoped",
			ARN:          unscopedARN,
			ResourceID:   "i-unscoped",
			ResourceType: "aws_ec2_instance",
			AccountID:    "123456789012",
			ScopeID:      "",
		},
	}

	payload := baseFindingPayload("gd-1", "dk-unscoped", "guardduty", "HIGH", "ACTIVE", []map[string]any{
		{"resource_type": "aws_ec2_instance", "resource_arn": unscopedARN, "resource_id": "i-unscoped"},
	})

	syntheticWriter := &recordingGraphWriter{}
	syntheticHandler := Handler{
		FactLoader: stubFactLoader{envelopes: []facts.Envelope{{
			FactID: "f-syn", FactKind: cloud.SecurityFindingFactKind, SchemaVersion: "1.0.0",
			ScopeID: "scope-tenant-a", GenerationID: "gen-syn", Payload: payload,
		}}},
		ResourceLookup: stubResourceLookup{resources: resources},
		GraphWriter:    syntheticWriter,
	}
	if _, err := syntheticHandler.Handle(context.Background(), reducercontract.Intent{
		IntentID: "i-syn", Domain: reducercontract.DomainCloudSecurityFindingMaterialization,
		ScopeID: "scope-tenant-a", GenerationID: "gen-syn",
	}); err != nil {
		t.Fatalf("synthetic Handle() error = %v", err)
	}
	if len(syntheticWriter.writes) != 1 || len(syntheticWriter.writes[0]) != 1 {
		t.Fatalf("synthetic writes = %+v", syntheticWriter.writes)
	}
	if len(syntheticWriter.writes[0][0].AffectedResourceEdges) != 0 {
		t.Fatalf("synthetic scope must NOT attach to unscoped ScopeID==\"\" resource; got %+v",
			syntheticWriter.writes[0][0].AffectedResourceEdges)
	}

	awsWriter := &recordingGraphWriter{}
	awsHandler := Handler{
		FactLoader: stubFactLoader{envelopes: []facts.Envelope{{
			FactID: "f-aws", FactKind: cloud.SecurityFindingFactKind, SchemaVersion: "1.0.0",
			ScopeID: "aws:123456789012:us-east-1:guardduty", GenerationID: "gen-aws", Payload: payload,
		}}},
		ResourceLookup: stubResourceLookup{resources: resources},
		GraphWriter:    awsWriter,
	}
	if _, err := awsHandler.Handle(context.Background(), reducercontract.Intent{
		IntentID: "i-aws", Domain: reducercontract.DomainCloudSecurityFindingMaterialization,
		ScopeID: "aws:123456789012:us-east-1:guardduty", GenerationID: "gen-aws",
	}); err != nil {
		t.Fatalf("aws Handle() error = %v", err)
	}
	if len(awsWriter.writes) != 1 || len(awsWriter.writes[0]) != 1 || len(awsWriter.writes[0][0].AffectedResourceEdges) != 1 {
		t.Fatalf("AWS scope should attach to same-account unscoped resource; got %+v", awsWriter.writes)
	}
}

func TestAmbiguousARNAndResourceIDFailsClosedWithoutFallback(t *testing.T) {
	t.Parallel()

	dupARN := "arn:aws:ec2:us-east-1:123456789012:instance/i-ambig"
	payload := baseFindingPayload("gd-ambig", "dk-ambig", "guardduty", "HIGH", "ACTIVE", []map[string]any{
		{
			"resource_type":       "aws_ec2_instance",
			"resource_arn":        dupARN,
			"resource_id":         "i-unique-fallback",
			"correlation_anchors": []string{"i-unique-fallback"},
		},
		{
			"resource_type":       "aws_ec2_instance",
			"resource_id":         "i-dup-id",
			"correlation_anchors": []string{"i-unique-fallback"},
		},
	})

	writer := &recordingGraphWriter{}
	handler := Handler{
		FactLoader: stubFactLoader{envelopes: []facts.Envelope{{
			FactID: "f-ambig", FactKind: cloud.SecurityFindingFactKind, SchemaVersion: "1.0.0",
			ScopeID: "aws:123456789012:us-east-1", GenerationID: "gen-ambig", Payload: payload,
		}}},
		ResourceLookup: stubResourceLookup{resources: []ResolvedResource{
			{UID: "uid-ambig-1", ARN: dupARN, ResourceID: "i-unique-fallback", AccountID: "123456789012"},
			{UID: "uid-ambig-2", ARN: dupARN, ResourceID: "i-other", AccountID: "123456789012"},
			{UID: "uid-dup-id-1", ARN: "arn:1", ResourceID: "i-dup-id", AccountID: "123456789012"},
			{UID: "uid-dup-id-2", ARN: "arn:2", ResourceID: "i-dup-id", AccountID: "123456789012"},
		}},
		GraphWriter: writer,
	}

	if _, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID: "i-ambig", Domain: reducercontract.DomainCloudSecurityFindingMaterialization,
		ScopeID: "aws:123456789012:us-east-1", GenerationID: "gen-ambig",
	}); err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if len(writer.writes) != 1 || len(writer.writes[0]) != 1 {
		t.Fatalf("writes = %+v", writer.writes)
	}
	if len(writer.writes[0][0].AffectedResourceEdges) != 0 {
		t.Fatalf("ambiguous primary ARN/resource_id must fail closed without secondary fallback; got %+v",
			writer.writes[0][0].AffectedResourceEdges)
	}
}

func TestMaterializeExtractsActorSessionIdentityAndIsSample(t *testing.T) {
	t.Parallel()

	samplePayload := baseFindingPayload("gd-sample-1", "dk-sample-1", "guardduty", "HIGH", "ACTIVE", nil)
	samplePayload["is_sample"] = true
	samplePayload["actor_summary"] = map[string]any{
		"principal_arn":     "arn:aws:sts::123456789012:assumed-role/app-role/alice@example.com",
		"principal_type":    "AssumedRole",
		"principal_id":      "AROAEXAMPLE:alice@example.com",
		"role_session_name": "alice@example.com",
		"user_name":         "app-role",
		"access_key_id":     "ASIAEXAMPLEKEY1234",
		"remote_ip":         "198.51.100.42",
	}

	unsetPayload := baseFindingPayload("sh-unset-1", "dk-unset-1", "securityhub", "MEDIUM", "ACTIVE", nil)

	writer := &recordingGraphWriter{}
	handler := Handler{
		FactLoader: stubFactLoader{envelopes: []facts.Envelope{
			{
				FactID: "f-sample", FactKind: cloud.SecurityFindingFactKind, SchemaVersion: "1.0.0",
				ScopeID: "aws:123456789012:us-east-1", GenerationID: "gen-sample", Payload: samplePayload,
			},
			{
				FactID: "f-unset", FactKind: cloud.SecurityFindingFactKind, SchemaVersion: "1.0.0",
				ScopeID: "aws:123456789012:us-east-1", GenerationID: "gen-sample", Payload: unsetPayload,
			},
		}},
		GraphWriter: writer,
	}

	if _, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID: "i-sample", Domain: reducercontract.DomainCloudSecurityFindingMaterialization,
		ScopeID: "aws:123456789012:us-east-1", GenerationID: "gen-sample",
	}); err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if len(writer.writes) != 1 || len(writer.writes[0]) != 2 {
		t.Fatalf("writes = %+v, want 1 batch of 2 rows", writer.writes)
	}
	byID := make(map[string]secfinding.Row, 2)
	for _, r := range writer.writes[0] {
		byID[r.FindingID] = r
	}
	sampleRow := byID["gd-sample-1"]
	if sampleRow.IsSample == nil || !*sampleRow.IsSample {
		t.Fatalf("sampleRow.IsSample = %v, want true", sampleRow.IsSample)
	}
	if sampleRow.ActorSummary == nil {
		t.Fatal("sampleRow.ActorSummary = nil")
	}
	if derefPtr(sampleRow.ActorSummary.PrincipalID) != "AROAEXAMPLE:alice@example.com" ||
		derefPtr(sampleRow.ActorSummary.RoleSessionName) != "alice@example.com" ||
		derefPtr(sampleRow.ActorSummary.UserName) != "app-role" {
		t.Fatalf("sampleRow.ActorSummary = %+v", sampleRow.ActorSummary)
	}
	unsetRow := byID["sh-unset-1"]
	if unsetRow.IsSample != nil {
		t.Fatalf("unsetRow.IsSample = %v, want nil (never fabricate false)", *unsetRow.IsSample)
	}
}
