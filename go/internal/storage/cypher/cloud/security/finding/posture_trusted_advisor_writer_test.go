// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package finding

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestWriteCloudSecurityFindingsEnrichmentAndContainerImageEdges(t *testing.T) {
	t.Parallel()

	exec := &recordingExecutor{}
	writer := NewGraphWriter(exec, nil, 10)
	digest := "sha256:" + strings.Repeat("a", 64)

	rows := []Row{
		{
			UID:               "cloud_security_finding:aws:123456789012:us-east-1:cve1",
			Provider:          "aws",
			SourceService:     "inspector2",
			AccountID:         "123456789012",
			Region:            "us-east-1",
			FindingID:         "insp-1",
			DedupKey:          "dedup-cve-1",
			FindingType:       "PACKAGE_VULNERABILITY",
			SeverityLabel:     "CRITICAL",
			RecordState:       "ACTIVE",
			FixAvailable:      boolPtr(true),
			ExploitAvailable:  boolPtr(true),
			EPSSScore:         f64Ptr(0.91),
			CVEID:             strPtr("CVE-2026-12345"),
			PackageName:       strPtr("openssl"),
			InstalledVersion:  strPtr("3.0.1"),
			FixedVersion:      strPtr("3.0.2"),
			RemediationAction: strPtr("Upgrade openssl"),
			ArchivedCount:     i64Ptr(4),
			Platform:          strPtr("LINUX_AMD64"),
			ImageDigest:       strPtr(digest),
			ScopeID:           "aws:123456789012:us-east-1:inspector2",
			GenerationID:      "gen-1",
			AffectedResourceEdges: []ResourceEdge{
				{
					ResourceUID:  "aws:123456789012:us-east-1:aws_ecr_image:img-1",
					ResourceType: "aws_ecr_image",
					Platform:     "LINUX_AMD64",
					ImageDigest:  digest,
				},
			},
			AffectedImageEdges: []ImageEdge{
				{
					ImageDigest:    digest,
					ImageUID:       "oci:img:1",
					Platform:       "LINUX_AMD64",
					RepositoryName: "payments",
				},
			},
		},
	}

	if err := writer.WriteCloudSecurityFindings(context.Background(), rows, "aws:123456789012:us-east-1:inspector2", "gen-1"); err != nil {
		t.Fatalf("WriteCloudSecurityFindings() error = %v", err)
	}
	if len(exec.groupCalls) != 1 || len(exec.groupCalls[0]) != 3 {
		t.Fatalf("groupCalls = %+v, want 1 group with 3 statements (node + resource edge + image edge)", exec.groupCalls)
	}

	nodeStmt := exec.groupCalls[0][0]
	for _, want := range []string{
		"f.fix_available = row.fix_available",
		"f.exploit_available = row.exploit_available",
		"f.epss_score = row.epss_score",
		"f.cve_id = row.cve_id",
		"f.package_name = row.package_name",
		"f.installed_version = row.installed_version",
		"f.fixed_version = row.fixed_version",
		"f.remediation_action = row.remediation_action",
		"f.archived_count = row.archived_count",
		"f.platform = row.platform",
		"f.image_digest = row.image_digest",
	} {
		if !strings.Contains(nodeStmt.Cypher, want) {
			t.Fatalf("NodeUpsertCypher missing %q:\n%s", want, nodeStmt.Cypher)
		}
	}
	nodeRows := nodeStmt.Parameters["rows"].([]map[string]any)
	if nodeRows[0]["fix_available"] != true || nodeRows[0]["exploit_available"] != true ||
		nodeRows[0]["epss_score"] != 0.91 || nodeRows[0]["cve_id"] != "CVE-2026-12345" ||
		nodeRows[0]["archived_count"] != int64(4) || nodeRows[0]["image_digest"] != digest {
		t.Fatalf("unexpected node params: %#v", nodeRows[0])
	}

	imgStmt := exec.groupCalls[0][2]
	for _, want := range []string{
		"MATCH (f:CloudSecurityFinding {uid: row.finding_uid})",
		"MATCH (img:ContainerImage {uid: row.image_uid, digest: row.image_digest})",
		"MERGE (f)-[rel:AFFECTS]->(img)",
	} {
		if !strings.Contains(imgStmt.Cypher, want) {
			t.Fatalf("image edge cypher missing %q:\n%s", want, imgStmt.Cypher)
		}
	}
	if strings.Contains(imgStmt.Cypher, "row.image_uid = ''") {
		t.Fatalf("image edge cypher must NEVER allow empty image_uid wildcard:\n%s", imgStmt.Cypher)
	}
	if strings.Contains(imgStmt.Cypher, "MERGE (img:ContainerImage") {
		t.Fatalf("image edge cypher must NEVER fabricate ContainerImage nodes:\n%s", imgStmt.Cypher)
	}
}

func TestWriteAndRetractVulnerabilityPostures(t *testing.T) {
	t.Parallel()

	exec := &recordingExecutor{}
	writer := NewGraphWriter(exec, nil, 10)
	digest := "sha256:" + strings.Repeat("b", 64)

	if err := writer.WriteVulnerabilityPostures(context.Background(), nil, "s1", "g1"); err != nil {
		t.Fatalf("empty write error = %v", err)
	}
	if err := NewGraphWriter(nil, nil, 10).WriteVulnerabilityPostures(context.Background(), []PostureRow{{UID: "p1"}}, "s1", "g1"); err == nil {
		t.Fatal("expected error with nil executor")
	}

	rows := []PostureRow{
		{
			UID:                            "cloud_resource_vulnerability_posture:u1",
			Provider:                       "aws",
			SourceService:                  "inspector2",
			AccountID:                      "123456789012",
			Region:                         "us-east-1",
			ResourceType:                   "aws_ecr_image",
			ResourceID:                     "payments@" + digest,
			ImageDigest:                    strPtr(digest),
			ImageTags:                      []string{"v1.0.0"},
			Platform:                       strPtr("LINUX_AMD64"),
			ScanStatus:                     "ACTIVE",
			Truncated:                      boolPtr(false),
			CriticalCount:                  2,
			HighCount:                      5,
			TotalFindingsCount:             7,
			PublicExploitCount:             1,
			CriticalWithExploitAndFixCount: 1,
			FixOSUpdate:                    3,
			FixAppDep:                      2,
			NoFixYet:                       2,
			AffectedResourceEdges: []ResourceEdge{
				{ResourceUID: "res-ecr-1", ResourceType: "aws_ecr_image", ImageDigest: digest},
			},
			AffectedImageEdges: []ImageEdge{
				{ImageDigest: digest, ImageUID: "oci:img:2", Platform: "LINUX_AMD64", RepositoryName: "payments"},
			},
		},
	}

	if err := writer.WriteVulnerabilityPostures(context.Background(), rows, "scope-insp", "gen-1"); err != nil {
		t.Fatalf("WriteVulnerabilityPostures() error = %v", err)
	}
	if len(exec.groupCalls) != 1 || len(exec.groupCalls[0]) != 3 {
		t.Fatalf("groupCalls len = %d, stmts = %d, want 1 group of 3 statements", len(exec.groupCalls), len(exec.groupCalls[0]))
	}
	if !strings.Contains(exec.groupCalls[0][0].Cypher, "MERGE (p:ResourceVulnerabilityPosture {uid: row.uid})") {
		t.Fatalf("unexpected posture upsert cypher: %s", exec.groupCalls[0][0].Cypher)
	}
	if strings.Contains(exec.groupCalls[0][2].Cypher, "MERGE (img:ContainerImage") {
		t.Fatalf("posture image edge must not fabricate ContainerImage: %s", exec.groupCalls[0][2].Cypher)
	}
	if !strings.Contains(exec.groupCalls[0][2].Cypher, "MATCH (img:ContainerImage {uid: row.image_uid, digest: row.image_digest})") {
		t.Fatalf("posture image edge must MATCH by exact uid and digest: %s", exec.groupCalls[0][2].Cypher)
	}
	if strings.Contains(exec.groupCalls[0][2].Cypher, "row.image_uid = ''") {
		t.Fatalf("posture image edge must NEVER allow empty image_uid wildcard: %s", exec.groupCalls[0][2].Cypher)
	}
	// WriteVulnerabilityPostures emits same-generation edge reconcile statement first.
	if len(exec.execCalls) != 1 || !strings.Contains(exec.execCalls[0].Cypher, "NOT (p.uid + '|' + coalesce(target.uid, '')) IN $keepkeys") {
		t.Fatalf("expected same-generation posture edge reconcile statement, got %+v", exec.execCalls)
	}
	keepKeys := exec.execCalls[0].Parameters["keepkeys"].([]string)
	if len(keepKeys) != 2 || keepKeys[0] != "cloud_resource_vulnerability_posture:u1|oci:img:2" || keepKeys[1] != "cloud_resource_vulnerability_posture:u1|res-ecr-1" {
		t.Fatalf("reconcile keepkeys = %v, want sorted resource+image keepkeys", keepKeys)
	}

	if err := writer.RetractVulnerabilityPostures(context.Background(), []string{"scope-insp"}, "gen-2", []string{"cloud_resource_vulnerability_posture:u1"}); err != nil {
		t.Fatalf("RetractVulnerabilityPostures() error = %v", err)
	}
	if len(exec.execCalls) != 3 {
		t.Fatalf("retract execCalls = %d, want 3 (reconcile + edges + nodes)", len(exec.execCalls))
	}
	if !strings.Contains(exec.execCalls[2].Cypher, "DETACH DELETE p") || strings.Contains(exec.execCalls[2].Cypher, "generation_id") {
		t.Fatalf("retract node cypher must drop absent UIDs including same-gen refresh: %s", exec.execCalls[2].Cypher)
	}
}

func TestWriteAndRetractTrustedAdvisorChecks(t *testing.T) {
	t.Parallel()

	exec := &recordingExecutor{}
	writer := NewGraphWriter(exec, nil, 10)

	if err := writer.WriteTrustedAdvisorChecks(context.Background(), nil, "s1", "g1"); err != nil {
		t.Fatalf("empty write error = %v", err)
	}
	if err := NewGraphWriter(nil, nil, 10).WriteTrustedAdvisorChecks(context.Background(), []TrustedAdvisorCheckRow{{UID: "c1"}}, "s1", "g1"); err == nil {
		t.Fatal("expected error with nil executor")
	}

	rows := []TrustedAdvisorCheckRow{
		{
			UID:                            "cloud_trusted_advisor_check:c1",
			Provider:                       "aws",
			AccountID:                      "123456789012",
			Region:                         "us-east-1",
			CheckID:                        "ta-1",
			DedupKey:                       "dedup-ta-1",
			Name:                           "S3 Bucket Permissions",
			Status:                         "ERROR",
			Source:                         "ta_check",
			Sources:                        []string{"security_hub", "ta_check"},
			Pillars:                        []string{"security"},
			ErrorCount:                     2,
			CanonicalFindingUID:            "cloud_security_finding:sh-1",
			DeduplicatedAgainstSecurityHub: true,
			AffectedResourceEdges: []ResourceEdge{
				{ResourceUID: "res-s3-1", ResourceType: "aws_s3_bucket", ResourceID: "my-bucket"},
			},
		},
	}

	if err := writer.WriteTrustedAdvisorChecks(context.Background(), rows, "scope-ta", "gen-1"); err != nil {
		t.Fatalf("WriteTrustedAdvisorChecks() error = %v", err)
	}
	if len(exec.groupCalls) != 1 || len(exec.groupCalls[0]) != 2 {
		t.Fatalf("groupCalls = %+v, want 1 group of 2 statements", exec.groupCalls)
	}
	nodeParams := exec.groupCalls[0][0].Parameters["rows"].([]map[string]any)
	if nodeParams[0]["canonical_finding_uid"] != "cloud_security_finding:sh-1" || nodeParams[0]["deduplicated_against_security_hub"] != true {
		t.Fatalf("TA check dedup fields missing: %#v", nodeParams[0])
	}
	if strings.Contains(exec.groupCalls[0][1].Cypher, "MERGE (r:CloudResource") {
		t.Fatalf("TA edge must not fabricate CloudResource: %s", exec.groupCalls[0][1].Cypher)
	}
	if len(exec.execCalls) != 1 || !strings.Contains(exec.execCalls[0].Cypher, "NOT (c.uid + '|' + coalesce(target.uid, '')) IN $keepkeys") {
		t.Fatalf("expected same-generation TA edge reconcile statement, got %+v", exec.execCalls)
	}

	// Same-generation refresh with shrunk target list (0 flagged resources) reconciles keepkeys=[].
	rowsShrunk := []TrustedAdvisorCheckRow{rows[0]}
	rowsShrunk[0].AffectedResourceEdges = nil
	if err := writer.WriteTrustedAdvisorChecks(context.Background(), rowsShrunk, "scope-ta", "gen-1"); err != nil {
		t.Fatalf("WriteTrustedAdvisorChecks(shrunk) error = %v", err)
	}
	if len(exec.execCalls) != 2 || len(exec.execCalls[1].Parameters["keepkeys"].([]string)) != 0 {
		t.Fatalf("expected empty keepkeys on same-gen shrunk TA edge reconcile, got %+v", exec.execCalls)
	}

	if err := writer.RetractTrustedAdvisorChecks(context.Background(), []string{"scope-ta"}, "gen-2", nil); err != nil {
		t.Fatalf("RetractTrustedAdvisorChecks() error = %v", err)
	}
	if len(exec.execCalls) != 4 || !strings.Contains(exec.execCalls[3].Cypher, "DETACH DELETE c") || strings.Contains(exec.execCalls[3].Cypher, "generation_id") {
		t.Fatalf("unexpected TA retract calls: %+v", exec.execCalls)
	}
}

func TestWriteGuardDutyDetectorArchivedSummaries(t *testing.T) {
	t.Parallel()

	exec := &recordingExecutor{}
	writer := NewGraphWriter(exec, nil, 10)

	if err := writer.WriteGuardDutyDetectorArchivedSummaries(context.Background(), nil); err != nil {
		t.Fatalf("empty write error = %v", err)
	}
	if err := NewGraphWriter(nil, nil, 10).WriteGuardDutyDetectorArchivedSummaries(context.Background(), []DetectorArchivedSummary{{DetectorUID: "d1"}}); err == nil {
		t.Fatal("expected error with nil executor")
	}

	err := writer.WriteGuardDutyDetectorArchivedSummaries(context.Background(), []DetectorArchivedSummary{
		{
			DetectorUID:          "aws:123456789012:us-east-1:aws_guardduty_detector:det-1",
			GenerationID:         "gen-zero-findings",
			ArchivedFindingCount: 7,
			ArchivedCountsByType: []DetectorArchivedCount{
				{FindingType: "Recon:EC2/PortProbeUnprotectedPort", Count: 5},
				{FindingType: "Backdoor:EC2/C&CActivity.B", Count: 2},
			},
		},
	})
	if err != nil {
		t.Fatalf("WriteGuardDutyDetectorArchivedSummaries() error = %v", err)
	}
	if len(exec.groupCalls) != 1 || len(exec.groupCalls[0]) != 1 {
		t.Fatalf("groupCalls = %+v, want 1 statement", exec.groupCalls)
	}
	stmt := exec.groupCalls[0][0]
	if strings.Contains(stmt.Cypher, "MERGE (r:CloudResource") {
		t.Fatalf("detector archived summary must NEVER fabricate CloudResource:\n%s", stmt.Cypher)
	}
	row := stmt.Parameters["rows"].([]map[string]any)[0]
	if row["archived_finding_count"] != int64(7) {
		t.Fatalf("archived_finding_count = %v, want 7", row["archived_finding_count"])
	}
	var gotCounts []DetectorArchivedCount
	if err := json.Unmarshal([]byte(row["archived_counts_by_type_json"].(string)), &gotCounts); err != nil {
		t.Fatalf("unmarshal archived_counts_by_type_json: %v", err)
	}
	if len(gotCounts) != 2 || gotCounts[0].FindingType != "Backdoor:EC2/C&CActivity.B" || gotCounts[1].FindingType != "Recon:EC2/PortProbeUnprotectedPort" {
		t.Fatalf("sorted counts = %+v, want sorted by finding_type", gotCounts)
	}
}

func TestWriteGuardDutyDetectorArchivedSummariesDispatchesBatchedWrite(t *testing.T) {
	t.Parallel()

	exec := &recordingExecutor{}
	writer := NewGraphWriter(exec, nil, 10)

	detUID := "aws:123456789012:us-east-1:aws_guardduty_detector:det-direct"
	err := writer.WriteGuardDutyDetectorArchivedSummaries(context.Background(), []DetectorArchivedSummary{
		{
			DetectorUID:          detUID,
			GenerationID:         "gen-direct",
			ArchivedFindingCount: 3,
		},
	})
	if err != nil {
		t.Fatalf("WriteGuardDutyDetectorArchivedSummaries() error = %v", err)
	}
	if len(exec.groupCalls) != 1 {
		t.Fatalf("expected 1 group write, got %d", len(exec.groupCalls))
	}
}

func TestDetectorArchivedSummaryUpsertCypherEnforcesMonotonicGuard(t *testing.T) {
	t.Parallel()

	for _, want := range []string{
		"WHERE",
		"row.fencing_token > coalesce(r.guardduty_archived_fencing_token, 0)",
		"row.observed_at_unix > coalesce(r.guardduty_archived_observed_at_unix, 0)",
		"row.generation_id >= coalesce(r.guardduty_archived_generation_id, '')",
		"r.guardduty_archived_fencing_token = row.fencing_token",
		"r.guardduty_archived_observed_at_unix = row.observed_at_unix",
		"r.guardduty_archived_generation_id = row.generation_id",
	} {
		if !strings.Contains(DetectorArchivedSummaryUpsertCypher, want) {
			t.Fatalf("DetectorArchivedSummaryUpsertCypher missing monotonic guard clause %q:\n%s", want, DetectorArchivedSummaryUpsertCypher)
		}
	}

	// Verify GraphWriter deduplicates same-UID batches to the newest (fencing_token, observed_at, generation_id)
	// and emits monotonic fencing_token and observed_at_unix params.
	t1 := time.Date(2026, 4, 15, 10, 0, 0, 0, time.UTC)
	t2 := t1.Add(10 * time.Minute)
	detUID := "aws:123456789012:us-east-1:aws_guardduty_detector:det-mono"

	stale := DetectorArchivedSummary{
		DetectorUID: detUID, GenerationID: "gen-1", FencingToken: 1, ObservedAt: t2, ArchivedFindingCount: 2,
	}
	newer := DetectorArchivedSummary{
		DetectorUID: detUID, GenerationID: "gen-2", FencingToken: 2, ObservedAt: t1, ArchivedFindingCount: 9,
	}
	newerSameToken := DetectorArchivedSummary{
		DetectorUID: detUID, GenerationID: "gen-2b", FencingToken: 2, ObservedAt: t2, ArchivedFindingCount: 12,
	}

	exec := &recordingExecutor{}
	writer := NewGraphWriter(exec, nil, 10)
	if err := writer.WriteGuardDutyDetectorArchivedSummaries(context.Background(), []DetectorArchivedSummary{
		newerSameToken, stale, newer,
	}); err != nil {
		t.Fatalf("WriteGuardDutyDetectorArchivedSummaries() error = %v", err)
	}
	if len(exec.groupCalls) != 1 || len(exec.groupCalls[0]) != 1 {
		t.Fatalf("expected 1 batched statement, got %+v", exec.groupCalls)
	}
	rows := exec.groupCalls[0][0].Parameters["rows"].([]map[string]any)
	if len(rows) != 1 {
		t.Fatalf("expected 1 deduplicated row, got %d: %+v", len(rows), rows)
	}
	if rows[0]["fencing_token"] != int64(2) ||
		rows[0]["observed_at_unix"] != t2.UTC().UnixNano() ||
		rows[0]["generation_id"] != "gen-2b" ||
		rows[0]["archived_finding_count"] != int64(12) {
		t.Fatalf("unexpected winning row params: %#v", rows[0])
	}
}

func TestReconcileDowngradeEdgesUsesTargetUIDOnly(t *testing.T) {
	t.Parallel()

	if strings.Contains(reconcileDowngradeEdgesByUIDsCypher, "target.digest") {
		t.Fatalf("reconcileDowngradeEdgesByUIDsCypher must not fall back to target.digest:\n%s", reconcileDowngradeEdgesByUIDsCypher)
	}
	if strings.Contains(deleteStaleImageEdgePairsCypher, "row.image_uid = ''") {
		t.Fatalf("deleteStaleImageEdgePairsCypher must not allow blank image_uid:\n%s", deleteStaleImageEdgePairsCypher)
	}
	// Blank image UID in AffectedImageEdges must be skipped cleanly without emitting image edge statements.
	exec := &recordingExecutor{}
	writer := NewGraphWriter(exec, nil, 10)
	err := writer.WriteCloudSecurityFindings(context.Background(), []Row{
		{
			UID: "f1", Provider: "aws", SourceService: "inspector2", AccountID: "123456789012",
			Region: "us-east-1", FindingID: "id1", DedupKey: "dk1", FindingType: "VULN",
			SeverityLabel: "HIGH", RecordState: "ACTIVE", ScopeID: "s1", GenerationID: "g1",
			AffectedImageEdges: []ImageEdge{
				{ImageDigest: "sha256:" + strings.Repeat("a", 64), ImageUID: ""},
			},
		},
	}, "s1", "g1")
	if err != nil {
		t.Fatalf("WriteCloudSecurityFindings() error = %v", err)
	}
	if len(exec.groupCalls) != 1 || len(exec.groupCalls[0]) != 1 {
		t.Fatalf("expected only node upsert (blank ImageUID skipped), got %d statements", len(exec.groupCalls[0]))
	}
}
