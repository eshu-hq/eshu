// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package finding

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func TestRetractSourceRecordsNoOpAndNilGuards(t *testing.T) {
	t.Parallel()

	exec := &recordingExecutor{}
	writer := NewGraphWriter(exec, nil, 0)
	if err := writer.WriteCloudSecurityFindings(context.Background(), nil, "s", "g"); err != nil {
		t.Fatalf("WriteCloudSecurityFindings(nil) error = %v", err)
	}
	if err := writer.RetractSourceRecords(context.Background(), nil, nil, "guardduty", "g", nil); err != nil {
		t.Fatalf("RetractSourceRecords(nil) error = %v", err)
	}

	nilWriter := NewGraphWriter(nil, nil, 0)
	if err := nilWriter.WriteCloudSecurityFindings(context.Background(), []Row{{UID: "u1", DedupKey: "d1"}}, "s", "g"); err == nil {
		t.Fatal("expected error writing with nil executor")
	}
	if err := nilWriter.RetractSourceRecords(context.Background(), []string{"s"}, nil, "guardduty", "g", nil); err == nil {
		t.Fatal("expected error retracting with nil executor")
	}

	// Verify reader==nil retract emits scoped fallback DETACH DELETE naming source_service.
	if err := writer.RetractSourceRecords(context.Background(), []string{"scope-a"}, nil, "guardduty", "gen-2", nil); err != nil {
		t.Fatalf("RetractSourceRecords(no reader) error = %v", err)
	}
	if len(exec.execCalls) != 2 {
		t.Fatalf("fallback retract execCalls = %d, want 2 (edge + node)", len(exec.execCalls))
	}
	nodeRetract := exec.execCalls[1]
	for _, want := range []string{
		"MATCH (f:CloudSecurityFinding)",
		"f.scope_id IN $scope_ids",
		"f.source_service = $source_service",
		"f.evidence_source = $evidence_source",
		"coalesce(f.generation_id, '') <> $generation_id",
		"DETACH DELETE f",
	} {
		if !strings.Contains(nodeRetract.Cypher, want) {
			t.Fatalf("node retract missing %q:\n%s", want, nodeRetract.Cypher)
		}
	}
}

func TestRetractSourceRecordsCleansStaleEdgesOnSurvivingFindings(t *testing.T) {
	t.Parallel()

	gdScope := "aws:123456789012:us-east-1:guardduty"
	shScope := "aws:123456789012:us-east-1:securityhub"
	survivingUID := "cloud_security_finding:surviving"
	otherSourceUID := "cloud_security_finding:sh-only"

	gdContrib, _ := json.Marshal(map[string]Contribution{
		ContributionKey(gdScope, "guardduty"): {
			ScopeID:       gdScope,
			SourceService: "guardduty",
			GenerationID:  "gen-2",
			Provider:      "aws",
			AccountID:     "123456789012",
			Region:        "us-east-1",
			FindingID:     "gd-surviving",
			DedupKey:      "d-surv",
			FindingType:   "Recon:EC2/Portscan",
			SeverityLabel: "MEDIUM",
			RecordState:   "ACTIVE",
		},
	})
	shContrib, _ := json.Marshal(map[string]Contribution{
		ContributionKey(shScope, "securityhub"): {
			ScopeID:       shScope,
			SourceService: "securityhub",
			GenerationID:  "gen-1",
			Provider:      "aws",
			AccountID:     "123456789012",
			Region:        "us-east-1",
			FindingID:     "sh-other",
			DedupKey:      "d-sh",
			FindingType:   "SoftwareChecks",
			SeverityLabel: "LOW",
			RecordState:   "ACTIVE",
		},
	})

	reader := &stubReader{
		results: map[string][]map[string]any{
			"f.scope_id IN $scope_ids": {
				{
					"uid":                       survivingUID,
					"scope_id":                  gdScope,
					"source_service":            "guardduty",
					"generation_id":             "gen-2",
					"source_contributions_json": string(gdContrib),
				},
				{
					"uid":                       otherSourceUID,
					"scope_id":                  shScope,
					"source_service":            "securityhub",
					"generation_id":             "gen-1",
					"source_contributions_json": string(shContrib),
				},
			},
		},
	}

	exec := &recordingExecutor{}
	writer := NewGraphWriter(exec, reader, 10)
	if err := writer.RetractSourceRecords(
		context.Background(),
		[]string{gdScope},
		[]string{"123456789012"},
		"guardduty",
		"gen-2",
		[]string{survivingUID},
	); err != nil {
		t.Fatalf("RetractSourceRecords() error = %v", err)
	}
	if len(exec.execCalls) != 1 {
		t.Fatalf("execCalls = %d, want 1 edge cleanup call for surviving finding; got %+v", len(exec.execCalls), exec.execCalls)
	}
	edgeCall := exec.execCalls[0]
	if !strings.Contains(edgeCall.Cypher, "DELETE rel") {
		t.Fatalf("expected DELETE rel statement, got:\n%s", edgeCall.Cypher)
	}
	uids := edgeCall.Parameters["uids"].([]string)
	if !slices.Equal(uids, []string{survivingUID}) {
		t.Fatalf("edge cleanup uids = %v, want [%s]", uids, survivingUID)
	}
}

func TestNodeUpsertCypherAndParamsPromoteActorAndSampleProperties(t *testing.T) {
	t.Parallel()

	for _, want := range []string{
		"f.actor_remote_ip = row.actor_remote_ip",
		"f.actor_principal_arn = row.actor_principal_arn",
		"f.actor_access_key_id = row.actor_access_key_id",
		"f.actor_role_session_name = row.actor_role_session_name",
		"f.is_sample = row.is_sample",
		"f.actor_summary_json = row.actor_summary_json",
	} {
		if !strings.Contains(NodeUpsertCypher, want) {
			t.Fatalf("NodeUpsertCypher missing %q:\n%s", want, NodeUpsertCypher)
		}
	}

	sPtr := func(s string) *string { return &s }
	bPtr := func(b bool) *bool { return &b }

	populated, err := buildNodeRowParams(Row{
		UID:           "csf:1",
		Provider:      "aws",
		SourceService: "guardduty",
		AccountID:     "123456789012",
		Region:        "us-east-1",
		FindingID:     "f-1",
		DedupKey:      "d-1",
		FindingType:   "UnauthorizedAccess:IAMUser/MaliciousIPCaller",
		SeverityLabel: "HIGH",
		SeverityRank:  4,
		RecordState:   "ACTIVE",
		IsSample:      bPtr(true),
		ActorSummary: &ActorSummary{
			PrincipalARN:    sPtr("arn:aws:sts::123456789012:assumed-role/app/alice@example.com"),
			PrincipalType:   sPtr("AssumedRole"),
			PrincipalID:     sPtr("AROAEXAMPLE:alice@example.com"),
			RoleSessionName: sPtr("alice@example.com"),
			UserName:        sPtr("app"),
			AccessKeyID:     sPtr("ASIAEXAMPLEKEY1234"),
			RemoteIP:        sPtr("198.51.100.42"),
		},
	})
	if err != nil {
		t.Fatalf("buildNodeRowParams(populated) error = %v", err)
	}
	if populated["actor_remote_ip"] != "198.51.100.42" ||
		populated["actor_principal_arn"] != "arn:aws:sts::123456789012:assumed-role/app/alice@example.com" ||
		populated["actor_access_key_id"] != "ASIAEXAMPLEKEY1234" ||
		populated["actor_role_session_name"] != "alice@example.com" ||
		populated["is_sample"] != true {
		t.Fatalf("promoted params = %#v", populated)
	}
	rawActorJSON, ok := populated["actor_summary_json"].(string)
	if !ok || rawActorJSON == "" {
		t.Fatalf("actor_summary_json = %#v", populated["actor_summary_json"])
	}
	var decoded ActorSummary
	if err := json.Unmarshal([]byte(rawActorJSON), &decoded); err != nil {
		t.Fatalf("unmarshal actor_summary_json: %v", err)
	}
	if decoded.PrincipalID == nil || *decoded.PrincipalID != "AROAEXAMPLE:alice@example.com" ||
		decoded.RoleSessionName == nil || *decoded.RoleSessionName != "alice@example.com" ||
		decoded.UserName == nil || *decoded.UserName != "app" {
		t.Fatalf("actor_summary_json decoded = %+v", decoded)
	}

	unset, err := buildNodeRowParams(Row{UID: "csf:2"})
	if err != nil {
		t.Fatalf("buildNodeRowParams(unset) error = %v", err)
	}
	for _, k := range []string{
		"actor_remote_ip", "actor_principal_arn", "actor_access_key_id", "actor_role_session_name", "is_sample",
	} {
		if unset[k] != nil {
			t.Fatalf("unset[%q] = %#v, want nil", k, unset[k])
		}
	}
}

func TestNodeParamsCanonicalizeTimestampsForLexicographicalOrder(t *testing.T) {
	t.Parallel()

	sPtr := func(s string) *string { return &s }

	for _, tc := range []struct {
		name      string
		firstSeen *string
		lastSeen  *string
		wantFirst any
		wantLast  any
	}{
		{
			name:      "whole-second UTC padded to 9 fractional digits",
			firstSeen: sPtr("2026-12-15T12:00:00Z"),
			lastSeen:  sPtr("2026-12-15T12:00:00.123Z"),
			wantFirst: "2026-12-15T12:00:00.000000000Z",
			wantLast:  "2026-12-15T12:00:00.123000000Z",
		},
		{
			name:      "non-UTC offset converted to UTC fixed-width nanoseconds",
			firstSeen: sPtr("2026-12-08T10:00:00+02:00"),
			lastSeen:  sPtr("2026-12-08T09:00:00Z"),
			wantFirst: "2026-12-08T08:00:00.000000000Z",
			wantLast:  "2026-12-08T09:00:00.000000000Z",
		},
		{
			name:      "non-parseable legacy and empty strings preserved untouched",
			firstSeen: sPtr("legacy-unparseable-ts"),
			lastSeen:  sPtr(""),
			wantFirst: "legacy-unparseable-ts",
			wantLast:  "",
		},
		{
			name:      "nil pointers stay nil",
			firstSeen: nil,
			lastSeen:  nil,
			wantFirst: nil,
			wantLast:  nil,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			params, err := buildNodeRowParams(Row{
				UID:         "csf:ts",
				FirstSeenAt: tc.firstSeen,
				LastSeenAt:  tc.lastSeen,
			})
			if err != nil {
				t.Fatalf("buildNodeRowParams() error = %v", err)
			}
			if params["first_seen_at"] != tc.wantFirst {
				t.Fatalf("first_seen_at = %#v, want %#v", params["first_seen_at"], tc.wantFirst)
			}
			if params["last_seen_at"] != tc.wantLast {
				t.Fatalf("last_seen_at = %#v, want %#v", params["last_seen_at"], tc.wantLast)
			}
		})
	}
}

func TestNoReaderFallbackRetractCypherKeepsNodeDeletesPrimaryScopedAndWidensEdges(t *testing.T) {
	t.Parallel()

	const wantEdgePredicate = "(f.scope_id IN $scope_ids OR any(s IN coalesce(f.scope_ids, []) WHERE s IN $scope_ids))"
	if !strings.Contains(RetractAffectsEdgesCypher, wantEdgePredicate) {
		t.Fatalf("RetractAffectsEdgesCypher missing contributing-scope predicate %q:\n%s", wantEdgePredicate, RetractAffectsEdgesCypher)
	}
	if !strings.Contains(RetractAffectsEdgesCypher, "AND rel.scope_id IN $scope_ids") {
		t.Fatalf("RetractAffectsEdgesCypher must preserve rel.scope_id IN $scope_ids guard:\n%s", RetractAffectsEdgesCypher)
	}

	const wantRetractFindings = `MATCH (f:CloudSecurityFinding)
WHERE f.scope_id IN $scope_ids
  AND f.source_service = $source_service
  AND f.evidence_source = $evidence_source
  AND coalesce(f.generation_id, '') <> $generation_id
DETACH DELETE f`
	if RetractFindingsCypher != wantRetractFindings {
		t.Fatalf("RetractFindingsCypher mismatch:\ngot:\n%s\nwant:\n%s", RetractFindingsCypher, wantRetractFindings)
	}
	const wantRetractScopeFindings = `MATCH (f:CloudSecurityFinding)
WHERE f.scope_id IN $scope_ids
  AND f.source_service = $source_service
  AND f.evidence_source = $evidence_source
DETACH DELETE f`
	if RetractScopeFindingsCypher != wantRetractScopeFindings {
		t.Fatalf("RetractScopeFindingsCypher mismatch:\ngot:\n%s\nwant:\n%s", RetractScopeFindingsCypher, wantRetractScopeFindings)
	}
	for name, cypher := range map[string]string{
		"RetractFindingsCypher":      RetractFindingsCypher,
		"RetractScopeFindingsCypher": RetractScopeFindingsCypher,
	} {
		if strings.Contains(cypher, "any(") {
			t.Fatalf("%s must stay primary-scope-only (fail-safe stale, never DETACH DELETE coalesced foreign-primary nodes):\n%s", name, cypher)
		}
	}
}

func TestRetractAndListScopeSourceServicesProbeContributingScopeIDsForDelegatedMembers(t *testing.T) {
	t.Parallel()

	const (
		adminAcct   = "111111111111"
		memberAcct  = "222222222222"
		adminScope  = "aws:111111111111:us-east-1:guardduty"
		memberScope = "aws:222222222222:us-east-1:guardduty"
		sharedUID   = "cloud_security_finding:aws:222222222222:us-east-1:shared"
		adminOnlyID = "cloud_security_finding:aws:222222222222:us-east-1:admin-only"
	)

	memberRes := ResourceEdge{
		ResourceUID:  "aws:222222222222:us-east-1:aws_ec2_instance:i-member",
		ResourceType: "aws_ec2_instance",
		ResourceARN:  "arn:aws:ec2:us-east-1:222222222222:instance/i-member",
		ResourceID:   "i-member",
	}
	adminContrib := Contribution{
		ScopeID: adminScope, SourceService: "guardduty", GenerationID: "gen-admin-1",
		Provider: "aws", AccountID: memberAcct, Region: "us-east-1",
		FindingID: "gd-member", DedupKey: "dk-shared", FindingType: "Recon:EC2/Portscan",
		SeverityLabel: "HIGH", RecordState: "ACTIVE",
		AffectedResourceEdges: []ResourceEdge{memberRes},
	}
	memberContrib := Contribution{
		ScopeID: memberScope, SourceService: "guardduty", GenerationID: "gen-member-1",
		Provider: "aws", AccountID: memberAcct, Region: "us-east-1",
		FindingID: "gd-member", DedupKey: "dk-shared", FindingType: "Recon:EC2/Portscan",
		SeverityLabel: "HIGH", RecordState: "ACTIVE",
		AffectedResourceEdges: []ResourceEdge{memberRes},
	}
	adminOnlyContrib := Contribution{
		ScopeID: adminScope, SourceService: "guardduty", GenerationID: "gen-admin-1",
		Provider: "aws", AccountID: memberAcct, Region: "us-east-1",
		FindingID: "gd-only", DedupKey: "dk-only", FindingType: "Recon:EC2/Portscan",
		SeverityLabel: "MEDIUM", RecordState: "ACTIVE",
	}

	// Candidate nodes live under memberAcct; the shared node's primary scope_id
	// is memberScope. Neither f.scope_id IN [adminScope] nor
	// f.account_id IN [adminAcct] finds sharedUID, and account_id misses
	// adminOnlyID too when queried by adminAcct alone — only the f.scope_ids
	// probe surfaces both.
	reader := &stubReader{
		results: map[string][]map[string]any{
			"any(s IN coalesce(f.scope_ids, []) WHERE s IN $scope_ids)": {
				{
					"uid":            sharedUID,
					"scope_id":       memberScope,
					"source_service": "guardduty",
					"generation_id":  "gen-member-1",
					"source_contributions_json": mustContribJSON(t, map[string]Contribution{
						ContributionKey(adminScope, "guardduty"):  adminContrib,
						ContributionKey(memberScope, "guardduty"): memberContrib,
					}),
				},
				{
					"uid":            adminOnlyID,
					"scope_id":       adminScope,
					"source_service": "guardduty",
					"generation_id":  "gen-admin-1",
					"source_contributions_json": mustContribJSON(t, map[string]Contribution{
						ContributionKey(adminScope, "guardduty"): adminOnlyContrib,
					}),
				},
			},
		},
	}
	exec := &recordingExecutor{}
	writer := NewGraphWriter(exec, reader, 10)

	listed, err := writer.ListScopeSourceServices(context.Background(), []string{adminScope}, []string{adminAcct})
	if err != nil {
		t.Fatalf("ListScopeSourceServices() error = %v", err)
	}
	if !slices.Equal(listed, []string{"guardduty"}) {
		t.Fatalf("ListScopeSourceServices(adminScope) = %v, want [guardduty]", listed)
	}

	if err := writer.RetractSourceRecords(context.Background(), []string{adminScope}, []string{adminAcct}, "guardduty", "gen-admin-2", nil); err != nil {
		t.Fatalf("RetractSourceRecords(adminScope) error = %v", err)
	}

	var downgradedShared, deletedAdminOnly bool
	for _, stmt := range exec.execCalls {
		if stmt.Cypher == NodeUpsertCypher {
			for _, row := range stmt.Parameters["rows"].([]map[string]any) {
				if row["uid"] == sharedUID {
					downgradedShared = true
					if gotScopes := row["scope_ids"].([]string); !slices.Equal(gotScopes, []string{memberScope}) {
						t.Fatalf("downgraded shared scope_ids = %v, want [%s]", gotScopes, memberScope)
					}
					if row["scope_id"] != memberScope {
						t.Fatalf("downgraded shared scope_id = %v, want %s", row["scope_id"], memberScope)
					}
				}
			}
		}
		if stmt.Cypher == retractByUIDsCypher {
			uids := stmt.Parameters["uids"].([]string)
			if slices.Contains(uids, sharedUID) {
				t.Fatalf("must downgrade shared finding %s instead of deleting it", sharedUID)
			}
			if slices.Contains(uids, adminOnlyID) {
				deletedAdminOnly = true
			}
		}
	}
	if !downgradedShared || !deletedAdminOnly {
		t.Fatalf("downgradedShared=%v deletedAdminOnly=%v, want both true; execCalls=%+v",
			downgradedShared, deletedAdminOnly, exec.execCalls)
	}
}
