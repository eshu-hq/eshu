// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package finding

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
)

type recordingExecutor struct {
	execCalls  []sourcecypher.Statement
	groupCalls [][]sourcecypher.Statement
	execErr    error
	groupErr   error
}

func (e *recordingExecutor) Execute(_ context.Context, stmt sourcecypher.Statement) error {
	if e.execErr != nil {
		return e.execErr
	}
	e.execCalls = append(e.execCalls, stmt)
	return nil
}

func (e *recordingExecutor) ExecuteGroup(_ context.Context, stmts []sourcecypher.Statement) error {
	if e.groupErr != nil {
		return e.groupErr
	}
	e.groupCalls = append(e.groupCalls, stmts)
	return nil
}

type stubReader struct {
	results    map[string][]map[string]any
	errOn      string
	calls      []string
	callParams []map[string]any
}

func (r *stubReader) Run(_ context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
	r.calls = append(r.calls, cypher)
	cp := make(map[string]any, len(params))
	for k, v := range params {
		cp[k] = v
	}
	r.callParams = append(r.callParams, cp)
	if r.errOn != "" && strings.Contains(cypher, r.errOn) {
		return nil, errors.New("boom reader")
	}
	for needle, rows := range r.results {
		if strings.Contains(cypher, needle) {
			return rows, nil
		}
	}
	return nil, nil
}

func strPtr(s string) *string   { return &s }
func f64Ptr(v float64) *float64 { return &v }
func i64Ptr(v int64) *int64     { return &v }
func boolPtr(b bool) *bool      { return &b }

func TestWriteRecordsCypherContractAndAffectsEdges(t *testing.T) {
	t.Parallel()

	exec := &recordingExecutor{}
	writer := NewGraphWriter(exec, nil, 10)

	rows := []Row{
		{
			UID:           "cloud_security_finding:aws:123456789012:us-east-1:u1",
			Provider:      "aws",
			SourceService: "guardduty",
			AccountID:     "123456789012",
			Region:        "us-east-1",
			FindingID:     "gd-1",
			DedupKey:      "dedup-1",
			FindingType:   "UnauthorizedAccess:EC2/TorIPCaller",
			SeverityLabel: "HIGH",
			RecordState:   "ACTIVE",
			Category:      strPtr("threat"),
			Title:         strPtr("EC2 instance communicated with Tor IP"),
			SeverityScore: f64Ptr(80.0),
			LastSeenAt:    strPtr("2026-12-08T17:30:00Z"),
			ScopeID:       "aws:123456789012:us-east-1",
			GenerationID:  "gen-1",
			AffectedResourceEdges: []ResourceEdge{
				{
					ResourceUID:  "aws:123456789012:us-east-1:aws_ec2_instance:i-1",
					ResourceType: "aws_ec2_instance",
					ResourceARN:  "arn:aws:ec2:us-east-1:123456789012:instance/i-1",
					ResourceID:   "i-1",
				},
			},
		},
	}

	if err := writer.WriteCloudSecurityFindings(context.Background(), rows, "aws:123456789012:us-east-1", "gen-1"); err != nil {
		t.Fatalf("WriteCloudSecurityFindings() error = %v", err)
	}
	if len(exec.groupCalls) != 1 || len(exec.groupCalls[0]) != 2 {
		t.Fatalf("groupCalls = %+v, want 1 group of 2 statements (node + edge)", exec.groupCalls)
	}
	nodeStmt := exec.groupCalls[0][0]
	for _, want := range []string{
		"UNWIND $rows AS row",
		"MERGE (f:CloudSecurityFinding {uid: row.uid})",
		"f.source_contributions_json = row.source_contributions_json",
		"f.scope_ids = row.scope_ids",
		"f.source_services = row.source_services",
	} {
		if !strings.Contains(nodeStmt.Cypher, want) {
			t.Fatalf("node upsert missing %q:\n%s", want, nodeStmt.Cypher)
		}
	}
	edgeStmt := exec.groupCalls[0][1]
	for _, want := range []string{
		"UNWIND $rows AS row",
		"MATCH (f:CloudSecurityFinding {uid: row.finding_uid})",
		"MATCH (r:CloudResource {uid: row.resource_uid})",
		"MERGE (f)-[rel:AFFECTS]->(r)",
	} {
		if !strings.Contains(edgeStmt.Cypher, want) {
			t.Fatalf("edge upsert missing %q:\n%s", want, edgeStmt.Cypher)
		}
	}
	if strings.Contains(edgeStmt.Cypher, "MERGE (r:CloudResource") || strings.Contains(edgeStmt.Cypher, "MERGE (f:CloudSecurityFinding") {
		t.Fatalf("edge statement must MATCH existing endpoints, never fabricate nodes:\n%s", edgeStmt.Cypher)
	}
}

func TestWriteRecordsCoalescesCrossSourceContributionsPreservingFidelity(t *testing.T) {
	t.Parallel()

	uid := "cloud_security_finding:aws:123456789012:us-east-1:shared"
	existingContribs := map[string]Contribution{
		"aws:123456789012:us-east-1:guardduty|guardduty": {
			ScopeID:       "aws:123456789012:us-east-1:guardduty",
			SourceService: "guardduty",
			GenerationID:  "gen-gd-1",
			Provider:      "aws",
			AccountID:     "123456789012",
			Region:        "us-east-1",
			FindingID:     "gd-1",
			DedupKey:      "shared-dedup-key",
			FindingType:   "UnauthorizedAccess:IAMUser/InstanceCredentialExfiltration.OutsideAWS",
			SeverityLabel: "CRITICAL",
			RecordState:   "ACTIVE",
			Category:      strPtr("threat"),
			SeverityScore: f64Ptr(92.0),
			FirstSeenAt:   strPtr("2026-12-08T16:00:00Z"),
			LastSeenAt:    strPtr("2026-12-08T17:30:00Z"),
			EventCount:    i64Ptr(5),
			ActionType:    strPtr("AWS_API_CALL"),
			ActionSummary: &ActionSummary{
				ServiceName: strPtr("s3"),
				Operation:   strPtr("ListBuckets"),
				Blocked:     boolPtr(false),
			},
			ActorSummary: &ActorSummary{
				PrincipalARN: strPtr("arn:aws:iam::123456789012:role/app"),
				RemoteIP:     strPtr("198.51.100.42"),
			},
			AffectedResourceEdges: []ResourceEdge{
				{
					ResourceUID:  "aws:123456789012:us-east-1:aws_ec2_instance:i-1",
					ResourceType: "aws_ec2_instance",
					ResourceARN:  "arn:aws:ec2:us-east-1:123456789012:instance/i-1",
					ResourceID:   "i-1",
				},
			},
		},
	}
	contribBytes, err := json.Marshal(existingContribs)
	if err != nil {
		t.Fatal(err)
	}

	reader := &stubReader{
		results: map[string][]map[string]any{
			"MATCH (f:CloudSecurityFinding {uid: finding_uid})": {
				{
					"uid":                       uid,
					"scope_id":                  "aws:123456789012:us-east-1:guardduty",
					"source_service":            "guardduty",
					"generation_id":             "gen-gd-1",
					"source_contributions_json": string(contribBytes),
				},
			},
		},
	}
	exec := &recordingExecutor{}
	writer := NewGraphWriter(exec, reader, 10)

	// Later Security Hub ASFF emission with the SAME dedup_key, sparser detail, earlier last_seen_at,
	// plus an additional title field that GuardDuty lacked.
	incoming := []Row{
		{
			UID:            uid,
			Provider:       "aws",
			SourceService:  "securityhub",
			AccountID:      "123456789012",
			Region:         "us-east-1",
			FindingID:      "sh-asff-1",
			DedupKey:       "shared-dedup-key",
			FindingType:    "TTPs/Initial Access",
			SeverityLabel:  "HIGH",
			RecordState:    "ACTIVE",
			Title:          strPtr("Security Hub correlated title"),
			SeverityScore:  f64Ptr(70.0),
			WorkflowStatus: strPtr("NEW"),
			FirstSeenAt:    strPtr("2026-12-08T16:30:00Z"),
			LastSeenAt:     strPtr("2026-12-08T17:10:00Z"),
			ScopeID:        "aws:123456789012:us-east-1:securityhub",
			GenerationID:   "gen-sh-1",
			AffectedResourceEdges: []ResourceEdge{
				{
					ResourceUID:  "aws:123456789012:global:aws_iam_role:role-1",
					ResourceType: "aws_iam_role",
					ResourceARN:  "arn:aws:iam::123456789012:role/role-1",
					ResourceID:   "role-1",
				},
			},
		},
	}

	if err := writer.WriteCloudSecurityFindings(context.Background(), incoming, "aws:123456789012:us-east-1:securityhub", "gen-sh-1"); err != nil {
		t.Fatalf("WriteCloudSecurityFindings() error = %v", err)
	}
	if len(exec.groupCalls) != 1 || len(exec.groupCalls[0]) < 1 {
		t.Fatalf("expected node upsert group, got %+v", exec.groupCalls)
	}
	rowsParam := exec.groupCalls[0][0].Parameters["rows"].([]map[string]any)
	if len(rowsParam) != 1 {
		t.Fatalf("upserted node rows = %d, want 1", len(rowsParam))
	}
	got := rowsParam[0]
	if got["source_service"] != "guardduty" {
		t.Fatalf("primary source_service = %v, want guardduty (highest fidelity preserved)", got["source_service"])
	}
	if got["severity_label"] != "CRITICAL" {
		t.Fatalf("severity_label = %v, want CRITICAL", got["severity_label"])
	}
	if got["last_seen_at"] != "2026-12-08T17:30:00Z" {
		t.Fatalf("last_seen_at = %v, want latest 2026-12-08T17:30:00Z", got["last_seen_at"])
	}
	if got["first_seen_at"] != "2026-12-08T16:00:00Z" {
		t.Fatalf("first_seen_at = %v, want earliest 2026-12-08T16:00:00Z", got["first_seen_at"])
	}
	if got["title"] != "Security Hub correlated title" {
		t.Fatalf("title = %v, want fallback adopted title from Security Hub", got["title"])
	}
	if !strings.Contains(got["actor_summary_json"].(string), "198.51.100.42") {
		t.Fatalf("actor_summary_json = %v, want preserved GuardDuty remote IP", got["actor_summary_json"])
	}
	sourceServices := got["source_services"].([]string)
	if !slices.Equal(sourceServices, []string{"guardduty", "securityhub"}) {
		t.Fatalf("source_services = %v, want [guardduty securityhub]", sourceServices)
	}
	scopeIDs := got["scope_ids"].([]string)
	if !slices.Equal(scopeIDs, []string{"aws:123456789012:us-east-1:guardduty", "aws:123456789012:us-east-1:securityhub"}) {
		t.Fatalf("scope_ids = %v, want both contributing scopes", scopeIDs)
	}
}

func TestRetractSourceRecordsIsolatesSourcesAndDowngradesSharedNodes(t *testing.T) {
	t.Parallel()

	gdOnlyUID := "cloud_security_finding:aws:123456789012:us-east-1:gd-only"
	sharedUID := "cloud_security_finding:aws:123456789012:us-east-1:shared"
	shOnlyUID := "cloud_security_finding:aws:123456789012:us-east-1:sh-only"

	mustJSON := func(m map[string]Contribution) string {
		b, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}

	gdContrib := Contribution{
		ScopeID: "scope-aws", SourceService: "guardduty", GenerationID: "gen-gd-1",
		Provider: "aws", AccountID: "123456789012", Region: "us-east-1",
		FindingID: "gd-f", DedupKey: "k-shared", FindingType: "Recon:EC2/Portscan",
		SeverityLabel: "CRITICAL", RecordState: "ACTIVE",
		ActorSummary: &ActorSummary{RemoteIP: strPtr("198.51.100.42")},
	}
	shContrib := Contribution{
		ScopeID: "scope-aws", SourceService: "securityhub", GenerationID: "gen-sh-1",
		Provider: "aws", AccountID: "123456789012", Region: "us-east-1",
		FindingID: "sh-f", DedupKey: "k-shared", FindingType: "Recon:EC2/Portscan",
		SeverityLabel: "HIGH", RecordState: "ACTIVE",
		Title: strPtr("Security Hub still active"),
	}

	reader := &stubReader{
		results: map[string][]map[string]any{
			"f.scope_id IN $scope_ids": {
				{
					"uid":                       gdOnlyUID,
					"scope_id":                  "scope-aws",
					"source_service":            "guardduty",
					"generation_id":             "gen-gd-1",
					"source_contributions_json": mustJSON(map[string]Contribution{"scope-aws|guardduty": gdContrib}),
				},
				{
					"uid":                       sharedUID,
					"scope_id":                  "scope-aws",
					"source_service":            "guardduty",
					"generation_id":             "gen-gd-1",
					"source_contributions_json": mustJSON(map[string]Contribution{"scope-aws|guardduty": gdContrib, "scope-aws|securityhub": shContrib}),
				},
				{
					"uid":                       shOnlyUID,
					"scope_id":                  "scope-aws",
					"source_service":            "securityhub",
					"generation_id":             "gen-sh-1",
					"source_contributions_json": mustJSON(map[string]Contribution{"scope-aws|securityhub": shContrib}),
				},
			},
		},
	}
	exec := &recordingExecutor{}
	writer := NewGraphWriter(exec, reader, 10)

	err := writer.RetractSourceRecords(context.Background(), []string{"scope-aws"}, nil, "guardduty", "gen-gd-2", nil)
	if err != nil {
		t.Fatalf("RetractSourceRecords() error = %v", err)
	}
	if len(exec.groupCalls) != 0 {
		t.Fatalf("retract must run sequentially through Execute, never ExecuteGroup; got %d groups", len(exec.groupCalls))
	}
	if len(exec.execCalls) < 3 {
		t.Fatalf("expected >= 3 sequential statements (edge delete, shared node downgrade, delete dead UID), got %d: %+v", len(exec.execCalls), exec.execCalls)
	}

	// Verify edge retract targets only guardduty.
	edgeRetract := exec.execCalls[0]
	if edgeRetract.Parameters["source_service"] != "guardduty" {
		t.Fatalf("edge retract source_service = %v, want guardduty", edgeRetract.Parameters["source_service"])
	}
	// Verify shared node downgraded to securityhub only (not deleted!).
	var downgradedShared, deletedGDOnly bool
	for _, stmt := range exec.execCalls[1:] {
		if strings.Contains(stmt.Cypher, "MERGE (f:CloudSecurityFinding") {
			rows := stmt.Parameters["rows"].([]map[string]any)
			for _, r := range rows {
				if r["uid"] == sharedUID {
					downgradedShared = true
					if r["source_service"] != "securityhub" {
						t.Fatalf("downgraded shared source_service = %v, want securityhub", r["source_service"])
					}
					if !slices.Equal(r["source_services"].([]string), []string{"securityhub"}) {
						t.Fatalf("downgraded source_services = %v, want [securityhub]", r["source_services"])
					}
				}
			}
		}
		if strings.Contains(stmt.Cypher, "DETACH DELETE") {
			uids := stmt.Parameters["uids"].([]string)
			if slices.Contains(uids, sharedUID) || slices.Contains(uids, shOnlyUID) {
				t.Fatalf("must NOT DETACH DELETE active shared or other-source findings; uids=%v", uids)
			}
			if slices.Equal(uids, []string{gdOnlyUID}) {
				deletedGDOnly = true
			}
		}
	}
	if !downgradedShared || !deletedGDOnly {
		t.Fatalf("downgradedShared=%v deletedGDOnly=%v, want both true", downgradedShared, deletedGDOnly)
	}
}
