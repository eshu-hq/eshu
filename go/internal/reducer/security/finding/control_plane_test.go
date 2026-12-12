// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package finding

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	awsv1 "github.com/eshu-hq/eshu-sdk/factschema/aws/v1"
	securityfindingv1 "github.com/eshu-hq/eshu-sdk/factschema/securityfinding/v1"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
)

func mustEncodeAWSResourceEnvelope(
	t *testing.T,
	factID, resourceType, resourceID, accountID, region string,
	attrs map[string]any,
	tags map[string]string,
) facts.Envelope {
	t.Helper()
	payload := map[string]any{
		"account_id":    accountID,
		"region":        region,
		"resource_type": resourceType,
		"resource_id":   resourceID,
	}
	if attrs != nil {
		payload["attributes"] = attrs
	}
	if tags != nil {
		payload["tags"] = tags
	}
	return facts.Envelope{
		FactID:        factID,
		FactKind:      cloud.AWSResourceFactKind,
		SchemaVersion: "1.0.0",
		Payload:       payload,
	}
}

func TestExtractControlPlaneMetadataCoversAllBranches(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 4, 15, 12, 0, 0, 0, time.UTC)
	fence := generationFence{observedAt: now}

	nonAWS := facts.Envelope{
		FactID:   "f-non-aws",
		FactKind: cloud.SecurityFindingFactKind,
		Payload:  map[string]any{},
	}
	tombstonedHub := mustEncodeAWSResourceEnvelope(t, "f-tombstone", "aws_securityhub_hub", "hub-1", "123456789012", "us-east-1", nil, nil)
	tombstonedHub.IsTombstone = true

	// Empty / tombstoned / non-AWS envelopes must not flip any control-plane flag.
	empty, q, err := extractControlPlaneMetadata("aws:123456789012:us-east-1", "gen-1", []facts.Envelope{nonAWS, tombstonedHub}, fence)
	if err != nil || len(q) != 0 {
		t.Fatalf("extractControlPlaneMetadata(empty) err=%v quarantined=%+v, want nil/none", err, q)
	}
	if empty.hasAnyControlPlane() {
		t.Fatalf("expected all control-plane flags false for non-aws/tombstoned envelopes, got %+v", empty)
	}

	// Each resource type independently toggles only its expected service.
	gdOnly, _, err := extractControlPlaneMetadata("aws:123456789012:us-east-1", "gen-1", []facts.Envelope{
		mustEncodeAWSResourceEnvelope(t, "f-gd", awsv1.ResourceTypeGuardDutyDetector, "det-1", "123456789012", "us-east-1", nil, nil),
	}, fence)
	if err != nil {
		t.Fatalf("extractControlPlaneMetadata(gdOnly) err = %v", err)
	}
	if !gdOnly.hasService("guardduty") || gdOnly.hasService("securityhub") || gdOnly.hasService("inspector2") || gdOnly.hasService("trustedadvisor") {
		t.Fatalf("guardduty detector flags mismatch: %+v", gdOnly)
	}
	if len(gdOnly.detectorArchived) != 0 {
		t.Fatalf("detector with nil attributes should emit 0 archived summaries, got %d", len(gdOnly.detectorArchived))
	}

	shOnly, _, err := extractControlPlaneMetadata("aws:123456789012:us-east-1", "gen-1", []facts.Envelope{
		mustEncodeAWSResourceEnvelope(t, "f-sh", "aws_securityhub_hub", "hub-1", "123456789012", "us-east-1", nil, nil),
	}, fence)
	if err != nil {
		t.Fatalf("extractControlPlaneMetadata(shOnly) err = %v", err)
	}
	if !shOnly.hasService("securityhub") || shOnly.hasService("guardduty") || shOnly.hasService("inspector2") || shOnly.hasService("trustedadvisor") {
		t.Fatalf("securityhub hub flags mismatch: %+v", shOnly)
	}

	inspOnly, _, err := extractControlPlaneMetadata("aws:123456789012:us-east-1", "gen-1", []facts.Envelope{
		mustEncodeAWSResourceEnvelope(t, "f-insp", "aws_inspector2_account", "123456789012", "123456789012", "us-east-1", nil, nil),
	}, fence)
	if err != nil {
		t.Fatalf("extractControlPlaneMetadata(inspOnly) err = %v", err)
	}
	if !inspOnly.hasService("inspector2") || inspOnly.hasService("guardduty") || inspOnly.hasService("securityhub") || inspOnly.hasService("trustedadvisor") {
		t.Fatalf("inspector2 account flags mismatch: %+v", inspOnly)
	}

	taOnly, _, err := extractControlPlaneMetadata("aws:123456789012:us-east-1", "gen-1", []facts.Envelope{
		mustEncodeAWSResourceEnvelope(t, "f-ta", "aws_trusted_advisor_account", "123456789012", "123456789012", "us-east-1", nil, nil),
	}, fence)
	if err != nil {
		t.Fatalf("extractControlPlaneMetadata(taOnly) err = %v", err)
	}
	if len(taOnly.findingServices()) != 0 || !taOnly.hasService("trustedadvisor") {
		t.Fatalf("trusted advisor account flags mismatch: %+v", taOnly)
	}
}

func TestExtractGuardDutyDetectorArchivedSummaryBranches(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 4, 15, 12, 0, 0, 0, time.UTC)
	fence := generationFence{observedAt: now, fencingToken: 7, hasFencingToken: true}

	// Empty attributes -> false.
	if _, ok := extractGuardDutyDetectorArchivedSummary("scope-1", "gen-1", awsv1.Resource{
		AccountID:  "123456789012",
		Region:     "us-east-1",
		ResourceID: "det-1",
	}, time.Time{}, fence); ok {
		t.Fatal("expected ok=false for empty attributes")
	}

	// Attributes without either archived field -> false.
	if _, ok := extractGuardDutyDetectorArchivedSummary("scope-1", "gen-1", awsv1.Resource{
		AccountID:  "123456789012",
		Region:     "us-east-1",
		ResourceID: "det-1",
		Attributes: map[string]any{"status": "ENABLED"},
	}, time.Time{}, fence); ok {
		t.Fatal("expected ok=false when neither archived_finding_count nor archived_counts_by_type is present")
	}

	// Only archived_finding_count present -> true and carries monotonic fencing metadata.
	sTotal, ok := extractGuardDutyDetectorArchivedSummary("scope-1", "gen-1", awsv1.Resource{
		AccountID:  "123456789012",
		Region:     "us-east-1",
		ResourceID: "det-total",
		Attributes: map[string]any{"archived_finding_count": 7},
	}, now.Add(time.Minute), fence)
	if !ok || sTotal.ArchivedFindingCount != 7 || sTotal.FencingToken != 7 || !sTotal.ObservedAt.Equal(now.Add(time.Minute)) {
		t.Fatalf("expected ok=true count=7 token=7 observed=%v, got ok=%v summary=%+v", now.Add(time.Minute), ok, sTotal)
	}

	// Only archived_counts_by_type present -> true and totalCount summed.
	sByType, ok := extractGuardDutyDetectorArchivedSummary("scope-1", "gen-1", awsv1.Resource{
		AccountID:  "123456789012",
		Region:     "us-east-1",
		ResourceID: "det-bytype",
		Attributes: map[string]any{
			"archived_counts_by_type": []map[string]any{
				{"finding_type": "Recon:EC2/PortProbeUnprotectedPort", "count": int64(3)},
				{"finding_type": "UnauthorizedAccess:EC2/SSHBruteForce", "count": int64(2)},
			},
		},
	}, time.Time{}, fence)
	if !ok || sByType.ArchivedFindingCount != 5 || len(sByType.ArchivedCountsByType) != 2 || !sByType.ObservedAt.Equal(now) {
		t.Fatalf("expected ok=true summed count=5, got ok=%v summary=%+v", ok, sByType)
	}

	// Empty resource ID and empty ARN -> false.
	if _, ok := extractGuardDutyDetectorArchivedSummary("scope-1", "gen-1", awsv1.Resource{
		AccountID:  "123456789012",
		Region:     "us-east-1",
		Attributes: map[string]any{"archived_finding_count": 1},
	}, time.Time{}, fence); ok {
		t.Fatal("expected ok=false when both ResourceID and ARN are blank")
	}

	// Duplicate detector envelopes in one batch deterministically pick newest ObservedAt regardless of order.
	olderEnv := mustEncodeAWSResourceEnvelope(t, "f-gd-old", awsv1.ResourceTypeGuardDutyDetector, "det-dup", "123456789012", "us-east-1", map[string]any{"archived_finding_count": 2}, nil)
	olderEnv.ObservedAt = now
	newerEnv := mustEncodeAWSResourceEnvelope(t, "f-gd-new", awsv1.ResourceTypeGuardDutyDetector, "det-dup", "123456789012", "us-east-1", map[string]any{"archived_finding_count": 11}, nil)
	newerEnv.ObservedAt = now.Add(5 * time.Minute)
	cpRev, _, err := extractControlPlaneMetadata("aws:123456789012:us-east-1:guardduty", "gen-1", []facts.Envelope{newerEnv, olderEnv}, fence)
	if err != nil {
		t.Fatalf("extractControlPlaneMetadata(cpRev) err = %v", err)
	}
	if len(cpRev.detectorArchived) != 1 || cpRev.detectorArchived[0].ArchivedFindingCount != 11 {
		t.Fatalf("expected newer detector archived summary count=11 to win over later older envelope, got %+v", cpRev.detectorArchived)
	}
}

func TestParseArchivedCountsByTypeAndHelpers(t *testing.T) {
	t.Parallel()

	if _, ok := parseArchivedCountsByType(nil); ok {
		t.Fatal("expected ok=false for nil input")
	}
	if _, ok := parseArchivedCountsByType("unsupported"); ok {
		t.Fatal("expected ok=false for unsupported input type")
	}

	// []any with valid, blank finding_type, non-numeric count, and non-map elem.
	fromAny, ok := parseArchivedCountsByType([]any{
		"not-a-map",
		map[string]any{"finding_type": "  ", "count": 5},
		map[string]any{"finding_type": "TypeA", "count": "bad"},
		map[string]any{"finding_type": "TypeB", "count": float64(4)},
		map[string]any{"finding_type": "TypeA", "count": int(2)},
	})
	if !ok || len(fromAny) != 2 || fromAny[0].FindingType != "TypeA" || fromAny[0].Count != 2 || fromAny[1].FindingType != "TypeB" || fromAny[1].Count != 4 {
		t.Fatalf("unexpected []any parse result: ok=%v items=%+v", ok, fromAny)
	}

	// []map[string]any with blank finding_type and bad count filtered out.
	fromSliceMap, ok := parseArchivedCountsByType([]map[string]any{
		{"finding_type": "", "count": 10},
		{"finding_type": "TypeC", "count": "nope"},
		{"finding_type": "TypeC", "count": int32(6)},
	})
	if !ok || len(fromSliceMap) != 1 || fromSliceMap[0].FindingType != "TypeC" || fromSliceMap[0].Count != 6 {
		t.Fatalf("unexpected []map[string]any parse result: ok=%v items=%+v", ok, fromSliceMap)
	}

	// map[string]any with blank key and invalid value filtered out.
	fromMap, ok := parseArchivedCountsByType(map[string]any{
		"  ":    10,
		"TypeD": "nope",
		"TypeE": float32(9),
	})
	if !ok || len(fromMap) != 1 || fromMap[0].FindingType != "TypeE" || fromMap[0].Count != 9 {
		t.Fatalf("unexpected map[string]any parse result: ok=%v items=%+v", ok, fromMap)
	}

	// awsResourceNestedAttributes: nested populated vs nested empty vs flat.
	nestedPop := awsResourceNestedAttributes(map[string]any{"attributes": map[string]any{"k": "v"}})
	if nestedPop["k"] != "v" {
		t.Fatalf("expected nested map, got %+v", nestedPop)
	}
	nestedEmpty := awsResourceNestedAttributes(map[string]any{"attributes": map[string]any{}, "top": "keep"})
	if nestedEmpty["top"] != "keep" {
		t.Fatalf("expected fallback to outer map when nested attributes is empty, got %+v", nestedEmpty)
	}
	if awsResourceNestedAttributes(nil) != nil {
		t.Fatal("expected nil for nil raw map")
	}

	// attrStr on nil vs populated.
	if attrStr(nil, "k") != "" {
		t.Fatal("expected empty string for nil map")
	}
	if attrStr(map[string]any{"k": " val "}, "k") != "val" {
		t.Fatal("expected trimmed value from attrStr")
	}

	// anyInt64 for every supported numeric type and unsupported default.
	cases := []struct {
		in   any
		want int64
		ok   bool
	}{
		{int64(11), 11, true},
		{int(12), 12, true},
		{int32(13), 13, true},
		{float64(14), 14, true},
		{float32(15), 15, true},
		{"bad", 0, false},
	}
	for _, tc := range cases {
		got, gotOK := anyInt64(tc.in)
		if gotOK != tc.ok || got != tc.want {
			t.Fatalf("anyInt64(%T(%v)) = (%d, %v), want (%d, %v)", tc.in, tc.in, got, gotOK, tc.want, tc.ok)
		}
	}
}

func TestExtractOrganizationsAccountMetadataBranches(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 4, 15, 12, 0, 0, 0, time.UTC)
	fence := generationFence{observedAt: now, fencingToken: 42, hasFencingToken: true}

	// Missing account ID -> false.
	if _, ok := extractOrganizationsAccountMetadata("scope-1", "gen-1", awsv1.Resource{}, time.Time{}, fence); ok {
		t.Fatal("expected ok=false when account_id and resource_id are empty")
	}

	// Empty tags map -> row.Tags stays nil.
	emptyTags := map[string]string{}
	rowEmptyTags, ok := extractOrganizationsAccountMetadata("scope-1", "gen-1", awsv1.Resource{
		ResourceID: "123456789012",
		Tags:       &emptyTags,
		Attributes: map[string]any{"alias": "prod-core"},
	}, time.Time{}, fence)
	if !ok || rowEmptyTags.Tags != nil || rowEmptyTags.Environment != "PROD" || rowEmptyTags.FencingToken != 42 {
		t.Fatalf("unexpected row with empty tags: ok=%v row=%+v", ok, rowEmptyTags)
	}

	// Populated tags map -> cloned onto row.Tags.
	popTags := map[string]string{"env": "staging"}
	rowPopTags, ok := extractOrganizationsAccountMetadata("scope-1", "gen-1", awsv1.Resource{
		ResourceID: "000000000001",
		Tags:       &popTags,
	}, time.Time{}, fence)
	if !ok || rowPopTags.Tags["env"] != "staging" || rowPopTags.Environment != "NON-PROD" {
		t.Fatalf("unexpected row with populated tags: ok=%v row=%+v", ok, rowPopTags)
	}

	// Redacted map on attributes["name"] must fall back safely to plaintext Resource.Name,
	// and bare redacted marker on Resource.Name must fall back safely to attributes["account_name"].
	redactedMap := map[string]any{
		"marker": "redacted:hmac-sha256:" + strings.Repeat("a", 64),
		"reason": "sensitive",
		"source": "aws_organizations_account.name",
	}
	resName := "core-production"
	rowRedactedAttr, ok := extractOrganizationsAccountMetadata("scope-1", "gen-1", awsv1.Resource{
		ResourceID: "123456789012",
		Name:       &resName,
		Attributes: map[string]any{
			"name":          redactedMap,
			"ou_path":       "/Root/Production",
			"parent_id":     "ou-prod-root",
			"org_unit_path": redactedMap,
		},
	}, time.Time{}, fence)
	if !ok || rowRedactedAttr.Alias != "core-production" || rowRedactedAttr.OrgUnitPath != "/Root/Production" ||
		rowRedactedAttr.OrgUnitID != "ou-prod-root" || rowRedactedAttr.Environment != "PROD" {
		t.Fatalf("redacted-map fallback failed: ok=%v row=%+v", ok, rowRedactedAttr)
	}

	redactedMarker := "redacted:hmac-sha256:" + strings.Repeat("b", 64)
	mixedTags := map[string]string{"Owner": redactedMarker, "Environment": "dev"}
	rowMarkerName, ok := extractOrganizationsAccountMetadata("scope-1", "gen-1", awsv1.Resource{
		ResourceID: "222233334444",
		Name:       &redactedMarker,
		Tags:       &mixedTags,
		Attributes: map[string]any{
			"account_name": "sandbox-dev",
		},
	}, time.Time{}, fence)
	if !ok || rowMarkerName.Alias != "sandbox-dev" || rowMarkerName.Environment != "NON-PROD" {
		t.Fatalf("bare redacted marker fallback failed: ok=%v row=%+v", ok, rowMarkerName)
	}
	if _, leaked := rowMarkerName.Tags["Owner"]; leaked {
		t.Fatalf("redacted tag value must not be retained: %+v", rowMarkerName.Tags)
	}
}

type captureLogRecord struct {
	level slog.Level
	msg   string
	attrs map[string]any
}

type captureLogHandler struct {
	mu      sync.Mutex
	records []captureLogRecord
}

func (h *captureLogHandler) Enabled(_ context.Context, _ slog.Level) bool { return true }

func (h *captureLogHandler) Handle(_ context.Context, r slog.Record) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	attrs := make(map[string]any)
	r.Attrs(func(a slog.Attr) bool {
		attrs[a.Key] = a.Value.Any()
		return true
	})
	h.records = append(h.records, captureLogRecord{level: r.Level, msg: r.Message, attrs: attrs})
	return nil
}

func (h *captureLogHandler) WithAttrs(_ []slog.Attr) slog.Handler { return h }
func (h *captureLogHandler) WithGroup(_ string) slog.Handler      { return h }

func TestExtractControlPlaneMetadataQuarantinesDecodeFailureAndFailsUnsupportedMajor(t *testing.T) {
	t.Parallel()

	badAWS := facts.Envelope{
		FactID:        "f-bad-aws",
		FactKind:      cloud.AWSResourceFactKind,
		SchemaVersion: "1.0.0",
		Payload:       map[string]any{"account_id": 12345},
	}
	cp, quarantined, err := extractControlPlaneMetadata("aws:123456789012:us-east-1", "gen-warn", []facts.Envelope{badAWS}, generationFence{observedAt: time.Now().UTC()})
	if err != nil {
		t.Fatalf("expected non-fatal quarantine for malformed aws_resource, got error: %v", err)
	}
	if cp.hasAnyControlPlane() {
		t.Fatalf("expected no control-plane services observed, got %+v", cp)
	}
	if len(quarantined) != 1 || quarantined[0].FactID != "f-bad-aws" || quarantined[0].FactKind != cloud.AWSResourceFactKind {
		t.Fatalf("quarantined = %+v, want 1 aws_resource entry for f-bad-aws", quarantined)
	}

	fatalAWS := mustEncodeAWSResourceEnvelope(t, "f-fatal-aws", awsv1.ResourceTypeGuardDutyDetector, "det-1", "123456789012", "us-east-1", nil, nil)
	fatalAWS.SchemaVersion = "99.0.0"
	if _, _, err := extractControlPlaneMetadata("aws:123456789012:us-east-1", "gen-fatal", []facts.Envelope{fatalAWS}, generationFence{observedAt: time.Now().UTC()}); err == nil {
		t.Fatal("expected fatal error for unsupported aws_resource schema major")
	}
}

func TestBuildFindingRowsCountsResourceAndImageMatchedEdges(t *testing.T) {
	t.Parallel()
	digest := "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	resUID := "cloud_resource:aws:123456789012:us-east-1:aws_ecr_repository:repo-1"
	imgUID := "container_image:sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	title := "CVE-2026-0001"
	workflow := "NEW"
	resType := "aws_ecr_repository"
	resID := "repo-1"

	decoded := []decodedFinding{
		{
			env: facts.Envelope{FactID: "f-1", ObservedAt: time.Date(2026, 4, 15, 0, 0, 0, 0, time.UTC)},
			payload: securityfindingv1.CloudSecurityFinding{
				Provider:       "aws",
				SourceService:  "inspector",
				FindingID:      "arn:aws:inspector2:us-east-1:123456789012:finding/1",
				DedupKey:       "cve:CVE-2026-0001",
				AccountID:      "123456789012",
				Region:         "us-east-1",
				Title:          &title,
				FindingType:    "PACKAGE_VULNERABILITY",
				SeverityLabel:  "HIGH",
				RecordState:    "ACTIVE",
				WorkflowStatus: &workflow,
				AffectedResources: []securityfindingv1.AffectedResource{
					{
						ResourceType: &resType,
						ResourceID:   &resID,
						ImageDigest:  &digest,
					},
				},
			},
		},
	}

	resolvedByAccount := map[string][]ResolvedResource{
		"123456789012": {
			{UID: resUID, AccountID: "123456789012", ResourceType: "aws_ecr_repository", ResourceID: "repo-1"},
		},
	}
	imgIdx := newContainerImageIndex([]ResolvedContainerImage{
		{UID: imgUID, Digest: digest},
	}, true)

	rows, _, matched, unresolved, err := materializeBatchRows("aws:123456789012:us-east-1", "gen-1", decoded, resolvedByAccount, imgIdx)
	if err != nil {
		t.Fatalf("materializeBatchRows: %v", err)
	}
	if len(rows) != 1 || unresolved != 0 {
		t.Fatalf("expected 1 row and 0 unresolved, got rows=%d unresolved=%d", len(rows), unresolved)
	}
	// 1 resolved CloudResource edge + 1 resolved ContainerImage edge = 2 matched edges.
	if matched != 2 {
		t.Fatalf("expected matchedEdges=2 (1 resource + 1 image), got %d", matched)
	}
}

func TestDecodePostureEnvelopesFatalVsQuarantined(t *testing.T) {
	t.Parallel()

	// Unsupported major schema version must return a fatal error (never quarantined).
	fatalEnv := facts.Envelope{
		FactID:        "f-fatal",
		FactKind:      cloud.ResourceVulnerabilityPostureFactKind,
		SchemaVersion: "99.0.0",
		Payload: map[string]any{
			"provider":       "aws",
			"source_service": "inspector",
			"account_id":     "123456789012",
			"region":         "us-east-1",
			"resource_type":  "aws_ec2_instance",
			"resource_id":    "i-1",
			"scan_status":    "ACTIVE",
		},
	}
	if _, _, err := decodePostureEnvelopes("aws:123456789012:us-east-1", []facts.Envelope{fatalEnv}); err == nil {
		t.Fatal("expected fatal error for unsupported schema major")
	}

	// Malformed payload on supported schema version must be quarantined (non-fatal).
	quarantineEnv := facts.Envelope{
		FactID:        "f-bad",
		FactKind:      cloud.ResourceVulnerabilityPostureFactKind,
		SchemaVersion: "1.0.0",
		Payload:       map[string]any{"provider": ""},
	}
	decoded, quarantined, err := decodePostureEnvelopes("aws:123456789012:us-east-1", []facts.Envelope{quarantineEnv})
	if err != nil {
		t.Fatalf("expected non-fatal quarantine, got error: %v", err)
	}
	if len(decoded) != 0 || len(quarantined) != 1 {
		t.Fatalf("expected 0 decoded and 1 quarantined, got decoded=%d quarantined=%d", len(decoded), len(quarantined))
	}
}
