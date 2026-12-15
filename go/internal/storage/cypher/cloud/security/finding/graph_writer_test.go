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

func mustContribJSON(t *testing.T, m map[string]Contribution) string {
	t.Helper()
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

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
	if got["last_seen_at"] != "2026-12-08T17:30:00.000000000Z" {
		t.Fatalf("last_seen_at = %v, want latest 2026-12-08T17:30:00.000000000Z", got["last_seen_at"])
	}
	if got["first_seen_at"] != "2026-12-08T16:00:00.000000000Z" {
		t.Fatalf("first_seen_at = %v, want earliest 2026-12-08T16:00:00.000000000Z", got["first_seen_at"])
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
					"source_contributions_json": mustContribJSON(t, map[string]Contribution{"scope-aws|guardduty": gdContrib}),
				},
				{
					"uid":                       sharedUID,
					"scope_id":                  "scope-aws",
					"source_service":            "guardduty",
					"generation_id":             "gen-gd-1",
					"source_contributions_json": mustContribJSON(t, map[string]Contribution{"scope-aws|guardduty": gdContrib, "scope-aws|securityhub": shContrib}),
				},
				{
					"uid":                       shOnlyUID,
					"scope_id":                  "scope-aws",
					"source_service":            "securityhub",
					"generation_id":             "gen-sh-1",
					"source_contributions_json": mustContribJSON(t, map[string]Contribution{"scope-aws|securityhub": shContrib}),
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

func TestCrossSourceCoalescePreservesPerEdgeSourceProvenanceAndDropsStaleEdges(t *testing.T) {
	t.Parallel()

	findingUID := "cloud_security_finding:aws:123456789012:us-east-1:shared"
	gdScope := "aws:123456789012:us-east-1:guardduty"
	shScope := "aws:123456789012:us-east-1:securityhub"
	r1 := ResourceEdge{ResourceUID: "r-1", ResourceType: "aws_ec2_instance", ResourceARN: "arn:aws:ec2:us-east-1:123456789012:instance/i-1", ResourceID: "i-1"}
	r2 := ResourceEdge{ResourceUID: "r-2", ResourceType: "aws_iam_role", ResourceARN: "arn:aws:iam::123456789012:role/role-2", ResourceID: "role-2"}
	r3 := ResourceEdge{ResourceUID: "r-3-dropped", ResourceType: "aws_s3_bucket", ResourceARN: "arn:aws:s3:::old-bkt", ResourceID: "old-bkt"}

	gdExisting := Contribution{
		ScopeID: gdScope, SourceService: "guardduty", GenerationID: "gen-gd-1",
		Provider: "aws", AccountID: "123456789012", Region: "us-east-1",
		FindingID: "gd-1", DedupKey: "k-shared", FindingType: "Recon:EC2/Portscan",
		SeverityLabel: "CRITICAL", RecordState: "ACTIVE",
		AffectedResourceEdges: []ResourceEdge{r1, r3},
	}

	reader := &stubReader{
		results: map[string][]map[string]any{
			"UNWIND $uids AS finding_uid": {
				{
					"uid":                       findingUID,
					"scope_id":                  gdScope,
					"source_service":            "guardduty",
					"generation_id":             "gen-gd-1",
					"source_contributions_json": mustContribJSON(t, map[string]Contribution{ContributionKey(gdScope, "guardduty"): gdExisting}),
				},
			},
		},
	}

	exec := &recordingExecutor{}
	writer := NewGraphWriter(exec, reader, 10)
	// Security Hub contributes ONLY r2 (while GuardDuty contribution already on node drops r3 only when GD updates;
	// here r1+r3 exist from GD, SH adds r2 -> provenance must be r1=guardduty, r2=securityhub!).
	shIncoming := Row{
		UID: findingUID, ScopeID: shScope, SourceService: "securityhub", GenerationID: "gen-sh-1",
		Provider: "aws", AccountID: "123456789012", Region: "us-east-1",
		FindingID: "sh-1", DedupKey: "k-shared", FindingType: "Recon:EC2/Portscan",
		SeverityLabel: "HIGH", RecordState: "ACTIVE",
		AffectedResourceEdges: []ResourceEdge{r2},
	}
	if err := writer.WriteCloudSecurityFindings(context.Background(), []Row{shIncoming}, shScope, "gen-sh-1"); err != nil {
		t.Fatalf("WriteCloudSecurityFindings() error = %v", err)
	}
	if len(exec.groupCalls) != 1 || len(exec.groupCalls[0]) < 2 {
		t.Fatalf("groupCalls = %+v", exec.groupCalls)
	}
	edgeStmt := exec.groupCalls[0][1]
	edgeRows := edgeStmt.Parameters["rows"].([]map[string]any)
	sourceByRes := make(map[string]string, len(edgeRows))
	scopeByRes := make(map[string]string, len(edgeRows))
	for _, er := range edgeRows {
		resUID := er["resource_uid"].(string)
		sourceByRes[resUID] = er["source_service"].(string)
		scopeByRes[resUID] = er["scope_id"].(string)
	}
	if sourceByRes["r-1"] != "guardduty" || scopeByRes["r-1"] != gdScope {
		t.Fatalf("r-1 provenance = (%q, %q), want (guardduty, %q)", sourceByRes["r-1"], scopeByRes["r-1"], gdScope)
	}
	if sourceByRes["r-2"] != "securityhub" || scopeByRes["r-2"] != shScope {
		t.Fatalf("r-2 provenance = (%q, %q), want (securityhub, %q)", sourceByRes["r-2"], scopeByRes["r-2"], shScope)
	}

	// Now GuardDuty updates to keep only r1 (dropping r3) -> r3 stale edge must be deleted via dispatchRetract!
	exec2 := &recordingExecutor{}
	writer2 := NewGraphWriter(exec2, reader, 10)
	gdUpdate := Row{
		UID: findingUID, ScopeID: gdScope, SourceService: "guardduty", GenerationID: "gen-gd-2",
		Provider: "aws", AccountID: "123456789012", Region: "us-east-1",
		FindingID: "gd-1", DedupKey: "k-shared", FindingType: "Recon:EC2/Portscan",
		SeverityLabel: "CRITICAL", RecordState: "ACTIVE",
		AffectedResourceEdges: []ResourceEdge{r1},
	}
	if err := writer2.WriteCloudSecurityFindings(context.Background(), []Row{gdUpdate}, gdScope, "gen-gd-2"); err != nil {
		t.Fatalf("WriteCloudSecurityFindings(drop r3) error = %v", err)
	}
	var deletedR3 bool
	for _, s := range exec2.execCalls {
		if strings.Contains(s.Cypher, "DELETE rel") {
			rows := s.Parameters["rows"].([]map[string]any)
			for _, pr := range rows {
				if pr["finding_uid"] == findingUID && pr["resource_uid"] == "r-3-dropped" {
					deletedR3 = true
				}
			}
		}
	}
	if !deletedR3 {
		t.Fatalf("expected stale edge r-3-dropped to be deleted on update; execCalls=%+v", exec2.execCalls)
	}
}

func TestRetractSourceRecordsModeASharedEdgeSurvivesAndModeBOrphanEdgeDeleted(t *testing.T) {
	t.Parallel()

	gdScope := "aws:123456789012:us-east-1:guardduty"
	shScope := "aws:123456789012:us-east-1:securityhub"
	r1 := ResourceEdge{ResourceUID: "r-1", ResourceType: "aws_ec2_instance", ResourceARN: "arn:aws:ec2:us-east-1:123456789012:instance/i-1", ResourceID: "i-1"}
	r2 := ResourceEdge{ResourceUID: "r-2", ResourceType: "aws_iam_role", ResourceARN: "arn:aws:iam::123456789012:role/role-2", ResourceID: "role-2"}

	// Mode A: Both GuardDuty and Security Hub assert r1 on findingA. GuardDuty retracts.
	// Node must downgrade to Security Hub AND r1 must survive with Security Hub edge provenance!
	t.Run("Mode A shared edge survives under surviving contributor", func(t *testing.T) {
		t.Parallel()
		findingA := "cloud_security_finding:aws:123456789012:us-east-1:mode-a"
		gdA := Contribution{
			ScopeID: gdScope, SourceService: "guardduty", GenerationID: "gen-gd-1",
			Provider: "aws", AccountID: "123456789012", Region: "us-east-1",
			FindingID: "gd-a", DedupKey: "k-a", FindingType: "Recon:EC2/Portscan",
			SeverityLabel: "CRITICAL", RecordState: "ACTIVE",
			AffectedResourceEdges: []ResourceEdge{r1},
		}
		shA := Contribution{
			ScopeID: shScope, SourceService: "securityhub", GenerationID: "gen-sh-1",
			Provider: "aws", AccountID: "123456789012", Region: "us-east-1",
			FindingID: "sh-a", DedupKey: "k-a", FindingType: "Recon:EC2/Portscan",
			SeverityLabel: "HIGH", RecordState: "ACTIVE",
			AffectedResourceEdges: []ResourceEdge{r1},
		}
		reader := &stubReader{
			results: map[string][]map[string]any{
				"f.scope_id IN $scope_ids": {{
					"uid": findingA, "scope_id": gdScope, "source_service": "guardduty", "generation_id": "gen-gd-1",
					"source_contributions_json": mustContribJSON(t, map[string]Contribution{
						ContributionKey(gdScope, "guardduty"):   gdA,
						ContributionKey(shScope, "securityhub"): shA,
					}),
				}},
			},
		}
		exec := &recordingExecutor{}
		writer := NewGraphWriter(exec, reader, 10)
		if err := writer.RetractSourceRecords(context.Background(), []string{gdScope}, []string{"123456789012"}, "guardduty", "gen-gd-2", nil); err != nil {
			t.Fatalf("RetractSourceRecords(Mode A) error = %v", err)
		}

		// Ensure r1 was NOT blindly deleted (either preserved in keepkeys or re-upserted under securityhub),
		// AND AffectsEdgeUpsertCypher upserted r1 under surviving securityhub provenance.
		var upsertedR1UnderSH bool
		var blindDeletedR1 bool
		for _, s := range exec.execCalls {
			if strings.Contains(s.Cypher, "DELETE rel") {
				if kk, hasKK := s.Parameters["keepkeys"].([]string); !hasKK || !slices.Contains(kk, findingA+"|r-1") {
					blindDeletedR1 = true
				}
			}
			if strings.Contains(s.Cypher, "MERGE (f)-[rel:AFFECTS]->(r)") {
				for _, row := range s.Parameters["rows"].([]map[string]any) {
					if row["finding_uid"] == findingA && row["resource_uid"] == "r-1" &&
						row["source_service"] == "securityhub" && row["scope_id"] == shScope {
						upsertedR1UnderSH = true
					}
				}
			}
		}
		if blindDeletedR1 || !upsertedR1UnderSH {
			t.Fatalf("Mode A failed: blindDeletedR1=%v upsertedR1UnderSH=%v execCalls=%+v", blindDeletedR1, upsertedR1UnderSH, exec.execCalls)
		}
	})

	// Mode B: GuardDuty asserts r1, Security Hub asserts r2 on findingB. Security Hub retracts.
	// Node must downgrade to GuardDuty, r1 must survive, and r2 must be deleted!
	t.Run("Mode B retracted contributor edge r2 deleted while surviving edge r1 stays", func(t *testing.T) {
		t.Parallel()
		findingB := "cloud_security_finding:aws:123456789012:us-east-1:mode-b"
		gdB := Contribution{
			ScopeID: gdScope, SourceService: "guardduty", GenerationID: "gen-gd-1",
			Provider: "aws", AccountID: "123456789012", Region: "us-east-1",
			FindingID: "gd-b", DedupKey: "k-b", FindingType: "Recon:EC2/Portscan",
			SeverityLabel: "CRITICAL", RecordState: "ACTIVE",
			AffectedResourceEdges: []ResourceEdge{r1},
		}
		shB := Contribution{
			ScopeID: shScope, SourceService: "securityhub", GenerationID: "gen-sh-1",
			Provider: "aws", AccountID: "123456789012", Region: "us-east-1",
			FindingID: "sh-b", DedupKey: "k-b", FindingType: "Recon:EC2/Portscan",
			SeverityLabel: "HIGH", RecordState: "ACTIVE",
			AffectedResourceEdges: []ResourceEdge{r2},
		}
		reader := &stubReader{
			results: map[string][]map[string]any{
				"f.scope_id IN $scope_ids": {{
					"uid": findingB, "scope_id": gdScope, "source_service": "guardduty", "generation_id": "gen-gd-1",
					"source_contributions_json": mustContribJSON(t, map[string]Contribution{
						ContributionKey(gdScope, "guardduty"):   gdB,
						ContributionKey(shScope, "securityhub"): shB,
					}),
				}},
			},
		}
		exec := &recordingExecutor{}
		writer := NewGraphWriter(exec, reader, 10)
		if err := writer.RetractSourceRecords(context.Background(), []string{shScope}, []string{"123456789012"}, "securityhub", "gen-sh-2", nil); err != nil {
			t.Fatalf("RetractSourceRecords(Mode B) error = %v", err)
		}

		var staleDeleteScopedToKeepKeys, upsertedR1UnderGD, leakedR2 bool
		for _, s := range exec.execCalls {
			if strings.Contains(s.Cypher, "DELETE rel") {
				if kk, hasKK := s.Parameters["keepkeys"].([]string); hasKK && slices.Contains(kk, findingB+"|r-1") && !slices.Contains(kk, findingB+"|r-2") {
					staleDeleteScopedToKeepKeys = true
				}
			}
			if strings.Contains(s.Cypher, "MERGE (f)-[rel:AFFECTS]->(r)") {
				for _, row := range s.Parameters["rows"].([]map[string]any) {
					if row["finding_uid"] == findingB && row["resource_uid"] == "r-1" && row["source_service"] == "guardduty" {
						upsertedR1UnderGD = true
					}
					if row["resource_uid"] == "r-2" {
						leakedR2 = true
					}
				}
			}
		}
		if !staleDeleteScopedToKeepKeys || !upsertedR1UnderGD || leakedR2 {
			t.Fatalf("Mode B failed: staleDeleteScopedToKeepKeys=%v upsertedR1UnderGD=%v leakedR2=%v execCalls=%+v",
				staleDeleteScopedToKeepKeys, upsertedR1UnderGD, leakedR2, exec.execCalls)
		}
	})
}
