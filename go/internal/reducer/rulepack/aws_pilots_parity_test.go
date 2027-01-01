// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package rulepack_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/contract/phase"
	"github.com/eshu-hq/eshu/go/internal/correlation/pack/bundled"
	"github.com/eshu-hq/eshu/go/internal/facts"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/engine/admission/decision"
	"github.com/eshu-hq/eshu/go/internal/reducer/rulepack"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/generic"
)

type recordingReader struct {
	envs []facts.Envelope
}

func (r *recordingReader) WithSnapshot(_ context.Context, read func(rulepack.FactReader) error) error {
	return read(r)
}

func (r *recordingReader) ListFactsByKind(_ context.Context, scopeID, generationID string, factKinds []string) ([]facts.Envelope, error) {
	var out []facts.Envelope
	for _, e := range r.envs {
		if e.ScopeID == scopeID && e.GenerationID == generationID && slices.Contains(factKinds, e.FactKind) {
			out = append(out, e)
		}
	}
	return out, nil
}

func (r *recordingReader) ListActiveFactsByKinds(_ context.Context, factKinds []string) ([]facts.Envelope, error) {
	var out []facts.Envelope
	for _, e := range r.envs {
		if slices.Contains(factKinds, e.FactKind) {
			out = append(out, e)
		}
	}
	return out, nil
}

type recordingGraphWriters struct {
	events         []string
	nodeSpecs      []generic.NodeWriteSpec
	nodeRows       [][]map[string]any
	edgeSpecs      []generic.EdgeWriteSpec
	edgeRows       [][]map[string]any
	unmatchedEdges int64
	propSpecs      []generic.NodePropertyWriteSpec
	propRows       [][]map[string]any
	edgeRetracts   []generic.EdgeRetractSpec
	nodeRetracts   []generic.NodeRetractSpec
	propRetracts   []generic.NodePropertyRetractSpec
	decisions      []decision.AdmissionDecisionWrite
}

func (w *recordingGraphWriters) WriteNodesCounted(_ context.Context, spec generic.NodeWriteSpec, rows []map[string]any, _ generic.Provenance) (int64, error) {
	w.events = append(w.events, "write:node:"+spec.Label)
	w.nodeSpecs = append(w.nodeSpecs, spec)
	w.nodeRows = append(w.nodeRows, rows)
	return int64(len(rows)), nil
}

func (w *recordingGraphWriters) RetractNodesByScope(_ context.Context, spec generic.NodeRetractSpec) error {
	w.events = append(w.events, "retract:node:"+spec.Label)
	w.nodeRetracts = append(w.nodeRetracts, spec)
	return nil
}

func (w *recordingGraphWriters) WriteEdges(_ context.Context, spec generic.EdgeWriteSpec, rows []map[string]any, _ generic.Provenance) error {
	w.events = append(w.events, "write:edge:"+spec.EdgeType)
	w.edgeSpecs = append(w.edgeSpecs, spec)
	w.edgeRows = append(w.edgeRows, rows)
	return nil
}

func (w *recordingGraphWriters) WriteEdgesCounted(_ context.Context, spec generic.EdgeWriteSpec, rows []map[string]any, _ generic.Provenance) (int64, error) {
	w.events = append(w.events, "write:edge:"+spec.EdgeType)
	w.edgeSpecs = append(w.edgeSpecs, spec)
	w.edgeRows = append(w.edgeRows, rows)
	matched := int64(len(rows)) - w.unmatchedEdges
	if matched < 0 {
		matched = 0
	}
	return matched, nil
}

func (w *recordingGraphWriters) RetractEdges(_ context.Context, spec generic.EdgeRetractSpec) error {
	w.events = append(w.events, "retract:edge:"+spec.EdgeTypes[0])
	w.edgeRetracts = append(w.edgeRetracts, spec)
	return nil
}

func (w *recordingGraphWriters) WriteNodePropertiesCounted(_ context.Context, spec generic.NodePropertyWriteSpec, rows []map[string]any, _ generic.Provenance) (int64, error) {
	w.events = append(w.events, "write:props:"+spec.Label)
	w.propSpecs = append(w.propSpecs, spec)
	w.propRows = append(w.propRows, rows)
	return int64(len(rows)), nil
}

func (w *recordingGraphWriters) RetractNodeProperties(_ context.Context, spec generic.NodePropertyRetractSpec) error {
	w.events = append(w.events, "retract:props:"+spec.Label)
	w.propRetracts = append(w.propRetracts, spec)
	return nil
}

func (w *recordingGraphWriters) WriteAdmissionDecisions(_ context.Context, recs []decision.AdmissionDecisionWrite) error {
	w.decisions = append(w.decisions, recs...)
	return nil
}

func loadBundledPack(t *testing.T, domain reducercontract.Domain) rulepack.CompiledPack {
	t.Helper()
	packs, err := rulepack.LoadEmbedded(bundled.FS)
	if err != nil {
		t.Fatalf("LoadEmbedded(bundled.FS): %v", err)
	}
	for _, p := range packs {
		if p.Domain == domain {
			return p
		}
	}
	t.Fatalf("bundled pack for domain %q not found", domain)
	return rulepack.CompiledPack{}
}

func cloudUID(account, region, resourceType, resourceID string) string {
	return facts.StableID("CloudResource", map[string]any{
		"account_id":    account,
		"region":        region,
		"resource_id":   resourceID,
		"resource_type": resourceType,
	})
}

func extPrincipalUID(kind, value string) string {
	return facts.StableID("ExternalPrincipal", map[string]any{
		"principal_kind":  kind,
		"principal_value": value,
	})
}

func envFact(id, kind string, payload map[string]any) facts.Envelope {
	return facts.Envelope{
		FactID:           id,
		FactKind:         kind,
		ScopeID:          "scope-aws-1",
		GenerationID:     "gen-2",
		SourceConfidence: facts.SourceConfidenceObserved,
		Payload:          payload,
	}
}

func allReadyLookup(phase.PhaseKey, phase.Phase) (bool, bool) { return true, true }

func TestBundledManifestLoadsAllFiveAWSPilotPacks(t *testing.T) {
	t.Parallel()

	packs, err := rulepack.LoadEmbedded(bundled.FS)
	if err != nil {
		t.Fatalf("LoadEmbedded(bundled.FS): %v", err)
	}
	// 11 AWS packs plus the 2 code-metadata packs (checked in code_metadata_parity_test.go).
	if len(packs) != 13 {
		t.Fatalf("embedded packs = %d, want 13", len(packs))
	}
	want := []reducercontract.Domain{
		reducercontract.DomainEC2BlockDeviceKMSPostureMaterialization,
		reducercontract.DomainEC2InstanceIdentityMaterialization,
		reducercontract.DomainEC2UsesProfileMaterialization,
		reducercontract.DomainIAMCanAssumeMaterialization,
		reducercontract.DomainIAMInstanceProfileRoleMaterialization,
		reducercontract.DomainRDSPostureMaterialization,
		reducercontract.DomainS3ExternalPrincipalGrantMaterialization,
		reducercontract.DomainS3InternetExposureMaterialization,
		reducercontract.DomainS3LogsToMaterialization,
		reducercontract.DomainSecurityGroupCidrMaterialization,
		reducercontract.DomainSecurityGroupRuleMaterialization,
	}
	byDomain := make(map[reducercontract.Domain]rulepack.CompiledPack, len(packs))
	for _, p := range packs {
		byDomain[p.Domain] = p
	}
	for _, domain := range want {
		p, ok := byDomain[domain]
		if !ok {
			t.Fatalf("bundled AWS pilot pack %s missing from manifest", domain)
		}
		if p.WorkerLane != "reducer-cloud-infra" {
			t.Errorf("pack %s worker_lane = %q, want reducer-cloud-infra", p.Pack.Metadata.Name, p.WorkerLane)
		}
	}
}

func TestBundledEC2UsesProfileParity(t *testing.T) {
	t.Parallel()

	cp := loadBundledPack(t, reducercontract.DomainEC2UsesProfileMaterialization)
	profileARN := "arn:aws:iam::123456789012:instance-profile/app-profile"
	dupARN := "arn:aws:iam::123456789012:instance-profile/dup-profile"
	envs := []facts.Envelope{
		envFact("r-prof", "aws_resource", map[string]any{
			"account_id": "123456789012", "region": "aws-global",
			"resource_type": "aws_iam_instance_profile", "resource_id": profileARN, "arn": profileARN,
		}),
		// Ambiguous profile pair claiming the same ARN.
		envFact("r-dup-1", "aws_resource", map[string]any{
			"account_id": "123456789012", "region": "aws-global",
			"resource_type": "aws_iam_instance_profile", "resource_id": "dup-1", "arn": dupARN,
		}),
		envFact("r-dup-2", "aws_resource", map[string]any{
			"account_id": "123456789012", "region": "aws-global",
			"resource_type": "aws_iam_instance_profile", "resource_id": "dup-2", "arn": dupARN,
		}),
		// Positive: instance_id + profile ARN.
		envFact("p-1", "ec2_instance_posture", map[string]any{
			"account_id": "123456789012", "region": "us-east-1",
			"instance_id": "i-0aaa1111", "instance_profile_arn": profileARN,
		}),
		// Positive: blank instance_id falls back to ARN.
		envFact("p-2", "ec2_instance_posture", map[string]any{
			"account_id": "123456789012", "region": "us-east-1",
			"arn": "arn:aws:ec2:us-east-1:123456789012:instance/i-0fff6666", "instance_profile_arn": profileARN,
		}),
		// Negative: no profile attached.
		envFact("p-bare", "ec2_instance_posture", map[string]any{
			"account_id": "123456789012", "region": "us-east-1", "instance_id": "i-bare",
		}),
		// Negative: unscanned profile.
		envFact("p-ghost", "ec2_instance_posture", map[string]any{
			"account_id": "123456789012", "region": "us-east-1",
			"instance_id": "i-ghost", "instance_profile_arn": "arn:aws:iam::999999999999:instance-profile/ghost",
		}),
		// Ambiguous: joins dupARN -> abstains.
		envFact("p-ambig", "ec2_instance_posture", map[string]any{
			"account_id": "123456789012", "region": "us-east-1",
			"instance_id": "i-ambig", "instance_profile_arn": dupARN,
		}),
		// Tombstone: dropped before evaluation.
		{
			FactID: "p-tomb", FactKind: "ec2_instance_posture", ScopeID: "scope-aws-1", GenerationID: "gen-2",
			IsTombstone: true, SourceConfidence: facts.SourceConfidenceObserved,
			Payload: map[string]any{
				"account_id": "123456789012", "region": "us-east-1",
				"instance_id": "i-tomb", "instance_profile_arn": profileARN,
			},
		},
	}

	// Dual-key readiness gate: fails when only one of the two prefixes is ready.
	wGate := &recordingGraphWriters{}
	hGate := rulepack.Handler{
		Pack: cp, Reader: &recordingReader{envs: envs}, Edges: wGate, AdmissionWriter: wGate,
		ReadinessLookup: func(k phase.PhaseKey, _ phase.Phase) (bool, bool) {
			return k.AcceptanceUnitID == "aws_resource_materialization:scope-aws-1", true
		},
	}
	intent := reducercontract.Intent{
		IntentID: "i-ec2-prof", ScopeID: "scope-aws-1", GenerationID: "gen-2",
		Domain: cp.Domain, EntityKeys: []string{"ec2_uses_profile_materialization:scope-aws-1"}, AttemptCount: 1,
	}
	var nr rulepack.NodesNotReadyError
	if _, err := hGate.Handle(context.Background(), intent); !errors.As(err, &nr) {
		t.Fatalf("missing ec2_instance_node_materialization readiness: err = %v, want NodesNotReadyError", err)
	}

	// Ready run with prior generation -> retracts then writes 2 exact edges.
	w := &recordingGraphWriters{}
	h := rulepack.Handler{
		Pack: cp, Reader: &recordingReader{envs: envs}, Edges: w, AdmissionWriter: w,
		ReadinessLookup: allReadyLookup,
		PriorGenerationCheck: func(context.Context, string, string) (bool, error) {
			return true, nil
		},
	}
	res, err := h.Handle(context.Background(), intent)
	if err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if res.CanonicalWrites != 2 || len(w.edgeRetracts) != 1 || len(w.edgeRows) != 1 || len(w.edgeRows[0]) != 2 {
		t.Fatalf("writes=%d retracts=%d rows=%v", res.CanonicalWrites, len(w.edgeRetracts), w.edgeRows)
	}
	wantTarget := cloudUID("123456789012", "aws-global", "aws_iam_instance_profile", profileARN)
	wantSources := []string{
		cloudUID("123456789012", "us-east-1", "aws_ec2_instance", "i-0aaa1111"),
		cloudUID("123456789012", "us-east-1", "aws_ec2_instance", "arn:aws:ec2:us-east-1:123456789012:instance/i-0fff6666"),
	}
	slices.Sort(wantSources)
	var gotSources []string
	for _, row := range w.edgeRows[0] {
		if row["target_uid"] != wantTarget || row["resolution_mode"] != "arn" {
			t.Fatalf("unexpected row: %v", row)
		}
		gotSources = append(gotSources, row["source_uid"].(string))
	}
	slices.Sort(gotSources)
	if !slices.Equal(gotSources, wantSources) {
		t.Fatalf("sources = %v, want %v", gotSources, wantSources)
	}
}

func TestBundledIAMInstanceProfileRoleParity(t *testing.T) {
	t.Parallel()

	cp := loadBundledPack(t, reducercontract.DomainIAMInstanceProfileRoleMaterialization)
	role1ARN := "arn:aws:iam::123456789012:role/app-role"
	role2ARN := "arn:aws:iam::123456789012:role/batch-role"
	envs := []facts.Envelope{
		envFact("r-role-1", "aws_resource", map[string]any{
			"account_id": "123456789012", "region": "us-east-1",
			"resource_type": "aws_iam_role", "resource_id": "app-role", "arn": role1ARN,
		}),
		envFact("r-role-2", "aws_resource", map[string]any{
			"account_id": "123456789012", "region": "us-east-1",
			"resource_type": "aws_iam_role", "resource_id": "batch-role", "arn": role2ARN,
		}),
		// Profile with 2 valid roles (one duplicated) + 1 unscanned ghost role.
		envFact("r-prof", "aws_resource", map[string]any{
			"account_id": "123456789012", "region": "us-east-1",
			"resource_type": "aws_iam_instance_profile", "resource_id": "app-profile",
			"attributes": map[string]any{"role_arns": []any{role1ARN, role1ARN, role2ARN, "arn:aws:iam::123456789012:role/ghost"}},
		}),
		// Empty role_arns profile produces no edges.
		envFact("r-empty", "aws_resource", map[string]any{
			"account_id": "123456789012", "region": "us-east-1",
			"resource_type": "aws_iam_instance_profile", "resource_id": "empty-profile",
			"attributes": map[string]any{"role_arns": []any{}},
		}),
	}

	w := &recordingGraphWriters{}
	h := rulepack.Handler{
		Pack: cp, Reader: &recordingReader{envs: envs}, Edges: w, AdmissionWriter: w,
		ReadinessLookup: allReadyLookup,
		PriorGenerationCheck: func(context.Context, string, string) (bool, error) {
			return false, nil // gen 1 skips retract on attempt 1
		},
	}
	intent := reducercontract.Intent{
		IntentID: "i-iam-role", ScopeID: "scope-aws-1", GenerationID: "gen-2",
		Domain: cp.Domain, EntityKeys: []string{"aws_resource_materialization:scope-aws-1"}, AttemptCount: 1,
	}
	res, err := h.Handle(context.Background(), intent)
	if err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if len(w.edgeRetracts) != 0 || res.CanonicalWrites != 2 || len(w.edgeRows[0]) != 2 {
		t.Fatalf("retracts=%d writes=%d rows=%v", len(w.edgeRetracts), res.CanonicalWrites, w.edgeRows)
	}
}

func TestBundledS3ExternalPrincipalGrantParity(t *testing.T) {
	t.Parallel()

	cp := loadBundledPack(t, reducercontract.DomainS3ExternalPrincipalGrantMaterialization)
	envs := []facts.Envelope{
		envFact("r-b1", "aws_resource", map[string]any{
			"account_id": "123456789012", "region": "us-east-1",
			"resource_type": "aws_s3_bucket", "resource_id": "arn:aws:s3:::orders-artifacts",
			"arn": "arn:aws:s3:::orders-artifacts", "name": "orders-artifacts",
		}),
		envFact("r-b2", "aws_resource", map[string]any{
			"account_id": "123456789012", "region": "us-east-1",
			"resource_type": "aws_s3_bucket", "resource_id": "arn:aws:s3:::logs-archive",
			"arn": "arn:aws:s3:::logs-archive", "name": "logs-archive",
		}),
		// Two different buckets both granting to public:* -> shared ExternalPrincipal node deduplicated!
		envFact("g-pub-1", "s3_external_principal_grant", map[string]any{
			"bucket_name": "orders-artifacts", "principal_kind": "public", "principal_value": "*",
			"grant_outcome": "public", "is_public": true, "is_cross_account": false, "is_service_principal": false,
		}),
		envFact("g-pub-2", "s3_external_principal_grant", map[string]any{
			"bucket_arn": "arn:aws:s3:::logs-archive", "principal_kind": "public", "principal_value": "*",
			"grant_outcome": "public", "is_public": true, "is_cross_account": false, "is_service_principal": false,
		}),
		// Cross-account grant with optional principal_account_id & principal_partition.
		envFact("g-acct", "s3_external_principal_grant", map[string]any{
			"bucket_name": "orders-artifacts", "principal_kind": "aws_account", "principal_value": "222222222222",
			"principal_account_id": "222222222222", "principal_partition": "aws",
			"grant_outcome": "cross_account", "is_public": false, "is_cross_account": true, "is_service_principal": false,
		}),
		// Unsupported principal kind -> rejected.
		envFact("g-bad", "s3_external_principal_grant", map[string]any{
			"bucket_name": "orders-artifacts", "principal_kind": "unsupported", "principal_value": "AWS",
			"grant_outcome": "unsupported_principal", "is_public": false, "is_cross_account": false, "is_service_principal": false,
		}),
	}

	w := &recordingGraphWriters{}
	h := rulepack.Handler{
		Pack: cp, Reader: &recordingReader{envs: envs}, Nodes: w, Edges: w, AdmissionWriter: w,
		ReadinessLookup: allReadyLookup,
	}
	intent := reducercontract.Intent{
		IntentID: "i-s3-grant", ScopeID: "scope-aws-1", GenerationID: "gen-2",
		Domain: cp.Domain, EntityKeys: []string{"aws_resource_materialization:scope-aws-1"}, AttemptCount: 1,
	}
	res, err := h.Handle(context.Background(), intent)
	if err != nil {
		t.Fatalf("Handle: %v", err)
	}
	// 2 unique ExternalPrincipal nodes (public:*, aws_account:222222222222) + 3 GRANTS_ACCESS_TO edges.
	if len(w.nodeRows) != 1 || len(w.nodeRows[0]) != 2 {
		t.Fatalf("nodeRows = %v, want 2 unique ExternalPrincipal nodes", w.nodeRows)
	}
	if len(w.edgeRows) != 1 || len(w.edgeRows[0]) != 3 {
		t.Fatalf("edgeRows = %v, want 3 GRANTS_ACCESS_TO edges", w.edgeRows)
	}
	if res.CanonicalWrites != 5 {
		t.Fatalf("CanonicalWrites = %d, want 5", res.CanonicalWrites)
	}
	if !w.nodeSpecs[0].PreserveForeignOwner {
		t.Fatal("ExternalPrincipal NodeWriteSpec must set PreserveForeignOwner=true")
	}
	// s3_external_principal_grant succeeds a retired same-evidence_source Go
	// writer, so it opts in to legacy adoption (never to unowned-stub adoption).
	if !w.nodeSpecs[0].AdoptLegacyUnpackedOwner || w.nodeSpecs[0].AdoptUnownedStubOwner {
		t.Fatalf("opted-in pack s3_external_principal_grant must adopt legacy owners but never unowned stubs: %+v", w.nodeSpecs[0])
	}
	if len(w.nodeRetracts) != 1 || !w.nodeRetracts[0].OrphanOnly || !w.nodeRetracts[0].AdoptLegacyUnpackedOwner {
		t.Fatalf("ExternalPrincipal NodeRetractSpec must set OrphanOnly=true and AdoptLegacyUnpackedOwner=true, got %+v", w.nodeRetracts)
	}
	if len(w.edgeRetracts) != 1 || !w.edgeRetracts[0].AdoptLegacyUnpackedOwner {
		t.Fatalf("GRANTS_ACCESS_TO EdgeRetractSpec must set AdoptLegacyUnpackedOwner=true, got %+v", w.edgeRetracts)
	}
	wantEvents := []string{
		"retract:edge:GRANTS_ACCESS_TO",
		"retract:node:ExternalPrincipal",
		"write:node:ExternalPrincipal",
		"write:edge:GRANTS_ACCESS_TO",
	}
	if !slices.Equal(w.events, wantEvents) {
		t.Fatalf("events = %v, want %v", w.events, wantEvents)
	}
	// Verify ExternalPrincipal UID is keyed by principal identity (not bucket ARN).
	wantPubUID := extPrincipalUID("public", "*")
	foundPub := false
	for _, n := range w.nodeRows[0] {
		if n["uid"] == wantPubUID && n["id"] == wantPubUID {
			foundPub = true
		}
	}
	if !foundPub {
		t.Fatalf("missing ExternalPrincipal public:* uid=%s in %v", wantPubUID, w.nodeRows[0])
	}
	// Verify native boolean property types on GRANTS_ACCESS_TO edges (never strings).
	checkedPub, checkedCross := false, false
	for _, row := range w.edgeRows[0] {
		isPub, okPub := row["is_public"].(bool)
		isCross, okCross := row["is_cross_account"].(bool)
		isSvc, okSvc := row["is_service_principal"].(bool)
		if !okPub || !okCross || !okSvc {
			t.Fatalf("GRANTS_ACCESS_TO flags must be native bools, got is_public=%T is_cross_account=%T is_service_principal=%T",
				row["is_public"], row["is_cross_account"], row["is_service_principal"])
		}
		if row["grant_outcome"] == "public" {
			if !isPub || isCross || isSvc {
				t.Fatalf("public grant flags = (%v,%v,%v), want (true,false,false)", isPub, isCross, isSvc)
			}
			checkedPub = true
		}
		if row["grant_outcome"] == "cross_account" {
			if isPub || !isCross || isSvc {
				t.Fatalf("cross_account grant flags = (%v,%v,%v), want (false,true,false)", isPub, isCross, isSvc)
			}
			checkedCross = true
		}
	}
	if !checkedPub || !checkedCross {
		t.Fatalf("expected both public and cross_account rows checked, got pub=%v cross=%v", checkedPub, checkedCross)
	}
}

func TestBundledS3LogsToPhase1AndPhase2Parity(t *testing.T) {
	t.Parallel()

	cp := loadBundledPack(t, reducercontract.DomainS3LogsToMaterialization)
	envs := []facts.Envelope{
		// Scanned target sinks & sources:
		envFact("b-app", "aws_resource", map[string]any{
			"account_id": "123456789012", "region": "us-east-1",
			"resource_type": "aws_s3_bucket", "resource_id": "arn:aws:s3:::app-bucket",
			"arn": "arn:aws:s3:::app-bucket", "name": "app-bucket",
		}),
		envFact("b-log", "aws_resource", map[string]any{
			"account_id": "123456789012", "region": "us-east-1",
			"resource_type": "aws_s3_bucket", "resource_id": "arn:aws:s3:::central-logs",
			"arn": "arn:aws:s3:::central-logs", "name": "central-logs",
		}),
		envFact("cw-lg", "aws_resource", map[string]any{
			"account_id": "123456789012", "region": "us-east-1",
			"resource_type": "aws_cloudwatch_logs_log_group", "resource_id": "/aws/waf/logs",
			"arn": "arn:aws:logs:us-east-1:123456789012:log-group:/aws/waf/logs:*", "name": "/aws/waf/logs",
		}),
		envFact("vpc-1", "aws_resource", map[string]any{
			"account_id": "123456789012", "region": "us-east-1",
			"resource_type": "aws_ec2_vpc", "resource_id": "vpc-01",
		}),
		// Phase 1: S3 bucket posture -> central-logs + self-target.
		envFact("p-s3", "s3_bucket_posture", map[string]any{
			"account_id": "123456789012", "region": "us-east-1",
			"bucket_name": "app-bucket", "logging_target_bucket": "central-logs",
		}),
		envFact("p-s3-self", "s3_bucket_posture", map[string]any{
			"account_id": "123456789012", "region": "us-east-1",
			"bucket_arn": "arn:aws:s3:::central-logs", "logging_target_bucket": "central-logs",
		}),
		// Phase 2: ELBv2 ALB + NLB + Gateway (skipped).
		envFact("r-alb", "aws_resource", map[string]any{
			"account_id": "123456789012", "region": "us-east-1",
			"resource_type": "aws_elbv2_load_balancer", "resource_id": "alb-1",
			"attributes": map[string]any{"type": "application", "access_logs_s3_enabled": true, "access_logs_s3_bucket": "central-logs"},
		}),
		envFact("r-nlb", "aws_resource", map[string]any{
			"account_id": "123456789012", "region": "us-east-1",
			"resource_type": "aws_elbv2_load_balancer", "resource_id": "nlb-1",
			"attributes": map[string]any{"type": "network", "access_logs_s3_enabled": true, "access_logs_s3_bucket": "arn:aws:s3:::central-logs/prefix"},
		}),
		envFact("r-gwlb", "aws_resource", map[string]any{
			"account_id": "123456789012", "region": "us-east-1",
			"resource_type": "aws_elbv2_load_balancer", "resource_id": "gwlb-1",
			"attributes": map[string]any{"type": "gateway", "access_logs_s3_enabled": true, "access_logs_s3_bucket": "central-logs"},
		}),
		// Phase 2: WAFv2 WebACL -> S3 ARN + CW LogGroup ARN.
		envFact("r-waf", "aws_resource", map[string]any{
			"account_id": "123456789012", "region": "us-east-1",
			"resource_type": "aws_wafv2_web_acl", "resource_id": "waf-1",
			"attributes": map[string]any{
				"logging_enabled": true,
				"log_destination_arns": []any{
					"arn:aws:s3:::central-logs",
					"arn:aws:logs:us-east-1:123456789012:log-group:/aws/waf/logs:*",
				},
			},
		}),
		// Phase 2: VPC Flow Log -> VPC -> CW by log_group_name + INACTIVE skipped.
		envFact("r-flow-active", "aws_resource", map[string]any{
			"account_id": "123456789012", "region": "us-east-1",
			"resource_type": "aws_vpc_flow_log", "resource_id": "fl-1",
			"attributes": map[string]any{"flow_log_status": "ACTIVE", "resource_id": "vpc-01", "log_group_name": "/aws/waf/logs"},
		}),
		envFact("r-flow-inactive", "aws_resource", map[string]any{
			"account_id": "123456789012", "region": "us-east-1",
			"resource_type": "aws_vpc_flow_log", "resource_id": "fl-2",
			"attributes": map[string]any{"flow_log_status": "INACTIVE", "resource_id": "vpc-01", "log_destination": "arn:aws:s3:::central-logs"},
		}),
		// Phase 2: Active CloudTrail direct S3 + relationship CW (and stopped trail skipped).
		envFact("r-ct-active", "aws_resource", map[string]any{
			"account_id": "123456789012", "region": "us-east-1",
			"resource_type": "aws_cloudtrail_trail", "resource_id": "trail-1",
			"arn":        "arn:aws:cloudtrail:us-east-1:123456789012:trail/trail-1",
			"attributes": map[string]any{"is_logging": true, "s3_bucket_name": "central-logs"},
		}),
		envFact("r-ct-stopped", "aws_resource", map[string]any{
			"account_id": "123456789012", "region": "us-east-1",
			"resource_type": "aws_cloudtrail_trail", "resource_id": "trail-stopped",
			"arn":        "arn:aws:cloudtrail:us-east-1:123456789012:trail/trail-stopped",
			"state":      "stopped",
			"attributes": map[string]any{"is_logging": true, "s3_bucket_name": "central-logs"},
		}),
		envFact("rel-ct-cw", "aws_relationship", map[string]any{
			"account_id": "123456789012", "region": "us-east-1",
			"relationship_type": "cloudtrail_trail_logs_to_cloudwatch_logs",
			"source_arn":        "arn:aws:cloudtrail:us-east-1:123456789012:trail/trail-1",
			"target_arn":        "arn:aws:logs:us-east-1:123456789012:log-group:/aws/waf/logs:*",
		}),
		envFact("rel-ct-stopped", "aws_relationship", map[string]any{
			"account_id": "123456789012", "region": "us-east-1",
			"relationship_type": "cloudtrail_trail_logs_to_s3_bucket",
			"source_arn":        "arn:aws:cloudtrail:us-east-1:123456789012:trail/trail-stopped",
			"target_arn":        "arn:aws:s3:::central-logs",
		}),
	}

	w := &recordingGraphWriters{}
	h := rulepack.Handler{
		Pack: cp, Reader: &recordingReader{envs: envs}, Edges: w, AdmissionWriter: w,
		ReadinessLookup: allReadyLookup,
	}
	intent := reducercontract.Intent{
		IntentID: "i-logs-to", ScopeID: "scope-aws-1", GenerationID: "gen-2",
		Domain: cp.Domain, EntityKeys: []string{"aws_resource_materialization:scope-aws-1"}, AttemptCount: 1,
	}
	res, err := h.Handle(context.Background(), intent)
	if err != nil {
		t.Fatalf("Handle: %v", err)
	}
	// Expected 9 LOGS_TO edges:
	// 1. app-bucket -> central-logs (Phase 1)
	// 2. central-logs -> central-logs (Phase 1 self-target)
	// 3. alb-1 -> central-logs (alb_access_logs, name)
	// 4. nlb-1 -> central-logs (nlb_access_logs, arn_exact)
	// 5. waf-1 -> central-logs (waf_logs, arn_exact)
	// 6. waf-1 -> /aws/waf/logs (waf_logs, arn_exact)
	// 7. vpc-01 -> /aws/waf/logs (vpc_flow_logs, log_group_name)
	// 8. trail-1 -> central-logs (cloudtrail, name)
	// 9. trail-1 -> /aws/waf/logs (cloudtrail, arn_exact)
	if res.CanonicalWrites != 9 || len(w.edgeRows[0]) != 9 {
		t.Fatalf("CanonicalWrites = %d rows = %d, want 9: %v", res.CanonicalWrites, len(w.edgeRows[0]), w.edgeRows[0])
	}
	byPair := map[string]map[string]any{}
	for _, row := range w.edgeRows[0] {
		byPair[row["source_uid"].(string)+"->"+row["target_uid"].(string)] = row
	}
	vpcUID := cloudUID("123456789012", "us-east-1", "aws_ec2_vpc", "vpc-01")
	cwUID := cloudUID("123456789012", "us-east-1", "aws_cloudwatch_logs_log_group", "/aws/waf/logs")
	nlbUID := cloudUID("123456789012", "us-east-1", "aws_elbv2_load_balancer", "nlb-1")
	logUID := cloudUID("123456789012", "us-east-1", "aws_s3_bucket", "arn:aws:s3:::central-logs")
	if row := byPair[vpcUID+"->"+cwUID]; row == nil || row["log_source_type"] != "vpc_flow_logs" || row["resolution_mode"] != "log_group_name" {
		t.Fatalf("vpc flow log edge = %v", row)
	}
	if row := byPair[nlbUID+"->"+logUID]; row == nil || row["log_source_type"] != "nlb_access_logs" || row["resolution_mode"] != "arn_exact" {
		t.Fatalf("nlb edge = %v", row)
	}
}

func TestBundledEC2BlockDeviceKMSPostureAllStatesAndReasons(t *testing.T) {
	t.Parallel()

	cp := loadBundledPack(t, reducercontract.DomainEC2BlockDeviceKMSPostureMaterialization)
	baseKMS := []facts.Envelope{
		envFact("k-cmk", "aws_resource", map[string]any{
			"account_id": "123456789012", "region": "us-east-1",
			"resource_type": "aws_kms_key", "resource_id": "key-cmk", "arn": "arn:aws:kms:us-east-1:123456789012:key/key-cmk",
			"attributes": map[string]any{"key_manager": "CUSTOMER"},
		}),
		envFact("k-aws", "aws_resource", map[string]any{
			"account_id": "123456789012", "region": "us-east-1",
			"resource_type": "aws_kms_key", "resource_id": "key-aws", "arn": "arn:aws:kms:us-east-1:123456789012:key/key-aws",
			"attributes": map[string]any{"key_manager": "AWS"},
		}),
	}

	runCase := func(t *testing.T, extra []facts.Envelope, wantState, wantReason string) map[string]any {
		t.Helper()
		envs := append(slices.Clone(baseKMS), extra...)
		w := &recordingGraphWriters{}
		h := rulepack.Handler{
			Pack: cp, Reader: &recordingReader{envs: envs}, Properties: w, AdmissionWriter: w,
			ReadinessLookup: allReadyLookup,
		}
		intent := reducercontract.Intent{
			IntentID: "i-kms", ScopeID: "scope-aws-1", GenerationID: "gen-2",
			Domain: cp.Domain, EntityKeys: []string{"ec2_block_device_kms_posture_materialization:scope-aws-1"}, AttemptCount: 1,
		}
		if _, err := h.Handle(context.Background(), intent); err != nil {
			t.Fatalf("Handle: %v", err)
		}
		if len(w.propSpecs) != 1 || w.propSpecs[0].ProvenancePrefix != "ec2_block_device_kms_" {
			t.Fatalf("propSpecs = %+v", w.propSpecs)
		}
		if len(w.propRows) != 1 || len(w.propRows[0]) != 1 {
			t.Fatalf("propRows = %v, want 1 row", w.propRows)
		}
		row := w.propRows[0][0]
		if row["ec2_block_device_kms_state"] != wantState || row["ec2_block_device_kms_reason"] != wantReason {
			t.Fatalf("got state=%v reason=%v, want %s/%s (row=%v)",
				row["ec2_block_device_kms_state"], row["ec2_block_device_kms_reason"], wantState, wantReason, row)
		}
		return row
	}

	posture := func(inst string, vols ...string) facts.Envelope {
		bds := make([]any, 0, len(vols))
		for _, v := range vols {
			bds = append(bds, map[string]any{"volume_id": v})
		}
		return envFact("p-"+inst, "ec2_instance_posture", map[string]any{
			"account_id": "123456789012", "region": "us-east-1",
			"instance_id": inst, "block_devices": bds,
		})
	}
	vol := func(fid, vid string, enc any, atts []any) facts.Envelope {
		attrs := map[string]any{}
		if enc != nil {
			attrs["encrypted"] = enc
		}
		if atts != nil {
			attrs["attachments"] = atts
		}
		return envFact(fid, "aws_resource", map[string]any{
			"account_id": "123456789012", "region": "us-east-1",
			"resource_type": "aws_ec2_volume", "resource_id": vid, "arn": "arn:aws:ec2:us-east-1:123456789012:volume/" + vid,
			"attributes": attrs,
		})
	}
	kmsRel := func(fid, vid, target string) facts.Envelope {
		return envFact(fid, "aws_relationship", map[string]any{
			"account_id": "123456789012", "region": "us-east-1",
			"relationship_type":  "ec2_volume_uses_kms_key",
			"source_resource_id": vid, "target_arn": target,
		})
	}

	t.Run("encrypted", func(t *testing.T) {
		row := runCase(t, []facts.Envelope{
			posture("i-1", "vol-1"),
			vol("v-1", "vol-1", true, []any{map[string]any{"instance_id": "i-1", "state": "attached"}}),
			kmsRel("rel-1", "vol-1", "arn:aws:kms:us-east-1:123456789012:key/key-cmk"),
		}, "encrypted", "all_volumes_customer_managed_kms")
		for prop, want := range map[string]int64{
			"ec2_block_device_volume_count":             1,
			"ec2_block_device_encrypted_volume_count":   1,
			"ec2_block_device_unencrypted_volume_count": 0,
			"ec2_block_device_unresolved_volume_count":  0,
			"ec2_block_device_kms_key_count":            1,
		} {
			got, ok := row[prop].(int64)
			if !ok || got != want {
				t.Fatalf("%s = %#v (%T), want int64(%d)", prop, row[prop], row[prop], want)
			}
		}
		volIDs, okVols := row["ec2_block_device_volume_ids"].([]string)
		if !okVols || !slices.Equal(volIDs, []string{"vol-1"}) {
			t.Fatalf("ec2_block_device_volume_ids = %#v (%T), want []string{vol-1}", row["ec2_block_device_volume_ids"], row["ec2_block_device_volume_ids"])
		}
		keyIDs, okKeys := row["ec2_block_device_kms_key_ids"].([]string)
		if !okKeys || !slices.Equal(keyIDs, []string{"arn:aws:kms:us-east-1:123456789012:key/key-cmk"}) {
			t.Fatalf("ec2_block_device_kms_key_ids = %#v (%T), want []string{key-cmk arn}", row["ec2_block_device_kms_key_ids"], row["ec2_block_device_kms_key_ids"])
		}
	})
	t.Run("not_encrypted", func(t *testing.T) {
		runCase(t, []facts.Envelope{
			posture("i-1", "vol-1"),
			vol("v-1", "vol-1", false, []any{map[string]any{"instance_id": "i-1"}}),
		}, "not_encrypted", "all_volumes_unencrypted")
	})
	t.Run("mixed", func(t *testing.T) {
		runCase(t, []facts.Envelope{
			posture("i-1", "vol-1", "vol-2"),
			vol("v-1", "vol-1", true, []any{map[string]any{"instance_id": "i-1", "state": "attached"}}),
			vol("v-2", "vol-2", false, []any{map[string]any{"instance_id": "i-1", "state": "attached"}}),
			kmsRel("rel-1", "vol-1", "arn:aws:kms:us-east-1:123456789012:key/key-cmk"),
		}, "mixed", "mixed_encryption")
	})
	t.Run("no_block_devices", func(t *testing.T) {
		runCase(t, []facts.Envelope{posture("i-1")}, "unknown", "no_block_devices")
	})
	t.Run("missing_volume_fact", func(t *testing.T) {
		runCase(t, []facts.Envelope{posture("i-1", "vol-missing")}, "unknown", "missing_volume_fact")
	})
	t.Run("ambiguous_volume_fact", func(t *testing.T) {
		runCase(t, []facts.Envelope{
			posture("i-1", "vol-dup"),
			vol("v-dup-1", "vol-dup", true, []any{map[string]any{"instance_id": "i-1", "state": "attached"}}),
			vol("v-dup-2", "vol-dup", false, []any{map[string]any{"instance_id": "i-1", "state": "attached"}}),
		}, "unknown", "ambiguous_volume_fact")
	})
	t.Run("volume_detached_empty", func(t *testing.T) {
		runCase(t, []facts.Envelope{
			posture("i-1", "vol-1"),
			vol("v-1", "vol-1", true, []any{}),
		}, "unknown", "volume_detached")
	})
	t.Run("volume_detached_state", func(t *testing.T) {
		runCase(t, []facts.Envelope{
			posture("i-1", "vol-1"),
			vol("v-1", "vol-1", true, []any{map[string]any{"instance_id": "i-1", "state": "detaching"}}),
		}, "unknown", "volume_detached")
	})
	t.Run("attachment_mismatch", func(t *testing.T) {
		runCase(t, []facts.Envelope{
			posture("i-1", "vol-1"),
			vol("v-1", "vol-1", true, []any{map[string]any{"instance_id": "i-other", "state": "attached"}}),
		}, "unknown", "attachment_mismatch")
	})
	t.Run("volume_encryption_unknown", func(t *testing.T) {
		runCase(t, []facts.Envelope{
			posture("i-1", "vol-1"),
			vol("v-1", "vol-1", nil, []any{map[string]any{"instance_id": "i-1", "state": "attached"}}),
		}, "unknown", "volume_encryption_unknown")
	})
	t.Run("malformed_volume_attributes_does_not_claim_detached", func(t *testing.T) {
		corruptVol := envFact("v-corrupt", "aws_resource", map[string]any{
			"account_id": "123456789012", "region": "us-east-1",
			"resource_type": "aws_ec2_volume", "resource_id": "vol-1",
			"arn":        "arn:aws:ec2:us-east-1:123456789012:volume/vol-1",
			"attributes": "corrupt-non-object",
		})
		runCase(t, []facts.Envelope{
			posture("i-1", "vol-1"),
			corruptVol,
			kmsRel("rel-1", "vol-1", "arn:aws:kms:us-east-1:123456789012:key/key-cmk"),
		}, "unknown", "volume_encryption_unknown")
	})
	t.Run("missing_kms_relationship", func(t *testing.T) {
		runCase(t, []facts.Envelope{
			posture("i-1", "vol-1"),
			vol("v-1", "vol-1", true, []any{map[string]any{"instance_id": "i-1", "state": "attached"}}),
		}, "unknown", "missing_kms_relationship")
	})
	t.Run("ambiguous_kms_relationship", func(t *testing.T) {
		runCase(t, []facts.Envelope{
			posture("i-1", "vol-1"),
			vol("v-1", "vol-1", true, []any{map[string]any{"instance_id": "i-1", "state": "attached"}}),
			kmsRel("rel-1", "vol-1", "arn:aws:kms:us-east-1:123456789012:key/key-cmk"),
			kmsRel("rel-2", "vol-1", "arn:aws:kms:us-east-1:123456789012:key/key-aws"),
		}, "unknown", "ambiguous_kms_relationship")
	})
	t.Run("missing_kms_key_fact", func(t *testing.T) {
		runCase(t, []facts.Envelope{
			posture("i-1", "vol-1"),
			vol("v-1", "vol-1", true, []any{map[string]any{"instance_id": "i-1", "state": "attached"}}),
			kmsRel("rel-1", "vol-1", "arn:aws:kms:us-east-1:123456789012:key/key-missing"),
		}, "unknown", "missing_kms_key_fact")
	})
	t.Run("aws_managed_or_default_key", func(t *testing.T) {
		runCase(t, []facts.Envelope{
			posture("i-1", "vol-1"),
			vol("v-1", "vol-1", true, []any{map[string]any{"instance_id": "i-1", "state": "attached"}}),
			kmsRel("rel-1", "vol-1", "arn:aws:kms:us-east-1:123456789012:key/key-aws"),
		}, "unknown", "aws_managed_or_default_key")
	})
}
