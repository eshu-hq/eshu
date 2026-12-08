// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

import (
	"context"
	"io"
	"log/slog"
	"slices"
	"sync"
	"testing"

	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/contract"
	testlogging "github.com/eshu-hq/eshu/go/internal/testutil/logging"
)

type stubCrossStackLookup struct {
	evidence CrossStackEvidence
	err      error
}

func (s *stubCrossStackLookup) LoadCrossStackEvidence(
	_ context.Context,
	_ CrossStackQuery,
) (CrossStackEvidence, error) {
	if s.err != nil {
		return CrossStackEvidence{}, s.err
	}
	return s.evidence, nil
}

type stubCrossStackExistenceLookup struct {
	stateUIDs   map[string]struct{}
	moduleUIDs  map[string]struct{}
	backendUIDs map[string]struct{}
}

func (s *stubCrossStackExistenceLookup) ExistingTerraformStateResourceUIDs(
	_ context.Context,
	uids []string,
) (map[string]struct{}, error) {
	return filterStubUIDs(s.stateUIDs, uids), nil
}

func (s *stubCrossStackExistenceLookup) ExistingTerraformModuleUIDs(
	_ context.Context,
	uids []string,
) (map[string]struct{}, error) {
	return filterStubUIDs(s.moduleUIDs, uids), nil
}

func (s *stubCrossStackExistenceLookup) ExistingTerraformBackendUIDs(
	_ context.Context,
	uids []string,
) (map[string]struct{}, error) {
	return filterStubUIDs(s.backendUIDs, uids), nil
}

func filterStubUIDs(present map[string]struct{}, requested []string) map[string]struct{} {
	out := make(map[string]struct{}, len(requested))
	for _, uid := range requested {
		if _, ok := present[uid]; ok {
			out[uid] = struct{}{}
		}
	}
	return out
}

type recordingCrossStackWriter struct {
	moduleWrites [][]map[string]any
	remoteWrites [][]map[string]any
	cloudWrites  [][]map[string]any
	tagWrites    [][]map[string]any
	retractCalls []crossStackRetractCall
}

type crossStackRetractCall struct {
	kind           string
	scopeIDs       []string
	generationID   string
	evidenceSource string
}

func (w *recordingCrossStackWriter) WriteAppliedFromModuleEdges(_ context.Context, rows []map[string]any, _, _, _ string) error {
	w.moduleWrites = append(w.moduleWrites, slices.Clone(rows))
	return nil
}

func (w *recordingCrossStackWriter) WriteReadsRemoteStateEdges(_ context.Context, rows []map[string]any, _, _, _ string) error {
	w.remoteWrites = append(w.remoteWrites, slices.Clone(rows))
	return nil
}

func (w *recordingCrossStackWriter) WriteReadsCloudResourceEdges(_ context.Context, rows []map[string]any, _, _, _ string) error {
	w.cloudWrites = append(w.cloudWrites, slices.Clone(rows))
	return nil
}

func (w *recordingCrossStackWriter) WriteTagCorrelatedWithEdges(_ context.Context, rows []map[string]any, _, _, _ string) error {
	w.tagWrites = append(w.tagWrites, slices.Clone(rows))
	return nil
}

func (w *recordingCrossStackWriter) RetractAppliedFromModuleEdges(_ context.Context, scopeIDs []string, generationID, evidenceSource string) error {
	w.retractCalls = append(w.retractCalls, crossStackRetractCall{kind: "module", scopeIDs: scopeIDs, generationID: generationID, evidenceSource: evidenceSource})
	return nil
}

func (w *recordingCrossStackWriter) RetractReadsRemoteStateEdges(_ context.Context, scopeIDs []string, generationID, evidenceSource string) error {
	w.retractCalls = append(w.retractCalls, crossStackRetractCall{kind: "remote_state", scopeIDs: scopeIDs, generationID: generationID, evidenceSource: evidenceSource})
	return nil
}

func (w *recordingCrossStackWriter) RetractReadsCloudResourceEdges(_ context.Context, scopeIDs []string, generationID, evidenceSource string) error {
	w.retractCalls = append(w.retractCalls, crossStackRetractCall{kind: "reads_cloud", scopeIDs: scopeIDs, generationID: generationID, evidenceSource: evidenceSource})
	return nil
}

func (w *recordingCrossStackWriter) RetractTagCorrelatedWithEdges(_ context.Context, scopeIDs []string, generationID, evidenceSource string) error {
	w.retractCalls = append(w.retractCalls, crossStackRetractCall{kind: "tag", scopeIDs: scopeIDs, generationID: generationID, evidenceSource: evidenceSource})
	return nil
}

func awsResourceFactWithTags(
	factID, accountID, region, resourceType, resourceID, arn, name string,
	tags map[string]string,
	anchors []string,
) facts.Envelope {
	env := awsResourceFact(factID, accountID, region, resourceType, resourceID, arn)
	env.Payload["name"] = name
	if tags != nil {
		env.Payload["tags"] = tags
	}
	if len(anchors) > 0 {
		env.Payload["correlation_anchors"] = anchors
	}
	return env
}

func crossStackCounterSum(t *testing.T, reader *sdkmetric.ManualReader, metricName string, wantAttrs map[string]string) int64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	var total int64
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != metricName {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				continue
			}
			for _, dp := range sum.DataPoints {
				matched := true
				for k, v := range wantAttrs {
					val, ok := dp.Attributes.Value(attribute.Key(k))
					if !ok || val.AsString() != v {
						matched = false
						break
					}
				}
				if matched {
					total += dp.Value
				}
			}
		}
	}
	return total
}

func TestPhase2CrossStackAndTagsPreservePhase1AppliedAs(t *testing.T) {
	t.Parallel()

	const (
		accountID  = "111122223333"
		region     = "us-east-1"
		awsScope   = "aws:111122223333:us-east-1"
		genID      = "gen-aws-1"
		stateScope = "state_snapshot:s3:app-hash"
		lineage    = "lin-app"
		asgARN     = "arn:aws:autoscaling:us-east-1:111122223333:autoScalingGroup:1:autoScalingGroupName/asg-app"
		tgARN      = "arn:aws:elasticloadbalancing:us-east-1:111122223333:targetgroup/app/123"
		tagBucket  = "tagged-bucket"
	)

	modAsgStateUID := expectedStateUID(stateScope, lineage, "module.app.aws_autoscaling_group.this")
	dataTGStateUID := expectedStateUID(stateScope, lineage, "data.aws_lb_target_group.shared")
	remoteStateUID := expectedStateUID(stateScope, lineage, "data.terraform_remote_state.network")
	tagBucketStateUID := expectedStateUID(stateScope, lineage, "aws_s3_bucket.tagged")
	ambTagStateUID := expectedStateUID(stateScope, lineage, "aws_s3_bucket.ambiguous")

	intent := contract.Intent{
		Domain:       contract.DomainTerraformStateCloudMaterialization,
		ScopeID:      awsScope,
		GenerationID: genID,
		EntityKeys:   []string{"aws_resource_materialization:" + awsScope},
	}

	modUID := "hcl-mod-app-uid"
	backendUID := "hcl-tb-network-uid"

	asgFact := awsResourceFactWithTags("f-asg", accountID, region, "aws_autoscaling_group", "asg-app", asgARN, "asg-app", nil, []string{asgARN, "asg-app"})
	tgFact := awsResourceFactWithTags("f-tg", accountID, region, "aws_lb_target_group", tgARN, tgARN, "app", nil, []string{tgARN})
	taggedBucketFact := awsResourceFactWithTags("f-bkt-tag", accountID, region, "aws_s3_bucket", tagBucket, "arn:aws:s3:::"+tagBucket, tagBucket, map[string]string{"terraform-stack": "payments", "Service": "billing"}, nil)
	ambBucket1 := awsResourceFactWithTags("f-amb-1", accountID, region, "aws_s3_bucket", "amb-bkt-1", "arn:aws:s3:::amb-bkt-1", "amb-bkt-1", map[string]string{"TerraformStack": "shared-dup"}, nil)
	ambBucket2 := awsResourceFactWithTags("f-amb-2", accountID, region, "aws_s3_bucket", "amb-bkt-2", "arn:aws:s3:::amb-bkt-2", "amb-bkt-2", map[string]string{"terraform_stack": "shared-dup"}, nil)

	phase1Writer := &recordingEdgeWriter{}
	phase2Writer := &recordingCrossStackWriter{}
	existence := &stubCrossStackExistenceLookup{
		stateUIDs: map[string]struct{}{
			modAsgStateUID:    {},
			dataTGStateUID:    {},
			remoteStateUID:    {},
			tagBucketStateUID: {},
			ambTagStateUID:    {},
		},
		moduleUIDs:  map[string]struct{}{modUID: {}},
		backendUIDs: map[string]struct{}{backendUID: {}},
	}
	inst, reader := newTestInstruments(t)

	handler := Handler{
		FactLoader: &stubFactLoader{envelopes: []facts.Envelope{
			asgFact, tgFact, taggedBucketFact, ambBucket1, ambBucket2,
		}},
		StateARNLookup: &stubARNMatchLookup{
			matches: []ActiveStateARNMatch{{
				ARN:               asgARN,
				StateScopeID:      stateScope,
				StateGenerationID: "gen-state-app",
				Lineage:           lineage,
				Address:           "module.app.aws_autoscaling_group.this",
				ResourceType:      "aws_autoscaling_group",
			}},
		},
		StateNodeExistence: existence,
		EdgeWriter:         phase1Writer,
		CrossStackLookup: &stubCrossStackLookup{
			evidence: CrossStackEvidence{
				DataCloudMatches: []DataCloudStateMatch{
					{
						StateScopeID:     stateScope,
						Lineage:          lineage,
						Address:          "data.aws_lb_target_group.shared",
						DataSourceType:   "aws_lb_target_group",
						StateResourceUID: dataTGStateUID,
						ARN:              tgARN,
					},
				},
				ManagedAnchorMatches: []ManagedAnchorStateMatch{
					{
						StateScopeID:     stateScope,
						Lineage:          lineage,
						Address:          "module.app.aws_autoscaling_group.this",
						ModuleAddress:    "module.app",
						ResourceType:     "aws_autoscaling_group",
						StateResourceUID: modAsgStateUID,
						AnchorHashes:     []string{facts.StableID("TerraformStateCorrelationAnchor", map[string]any{"anchor_kind": "name", "value": "asg-app"})},
					},
				},
				ExternalModulesByStateScope: map[string]map[string]ExternalModuleCallMeta{
					stateScope: {
						"module.app": {
							ModuleAddress:  "module.app",
							ModuleSource:   "terraform-aws-modules/autoscaling/aws",
							Classification: "external_registry",
							ModuleUID:      modUID,
						},
					},
				},
				RemoteStateReads: []RemoteStateReadEvidence{
					{
						StateScopeID:     stateScope,
						Lineage:          lineage,
						Address:          "data.terraform_remote_state.network",
						StateResourceUID: remoteStateUID,
						BackendKind:      "s3",
						LocatorHash:      "net-locator-hash",
						OutputNames:      []string{"subnet_ids", "vpc_id"},
						TargetBackendUID: backendUID,
					},
				},
				TagStateCandidates: []TagStateCandidateEvidence{
					{
						StateResourceUID: tagBucketStateUID,
						StateScopeID:     stateScope,
						Address:          "aws_s3_bucket.tagged",
						ResourceType:     "aws_s3_bucket",
						RawTags:          map[string]any{"TerraformStack": "payments", "service": "billing"},
					},
					{
						StateResourceUID: ambTagStateUID,
						StateScopeID:     stateScope,
						Address:          "aws_s3_bucket.ambiguous",
						ResourceType:     "aws_s3_bucket",
						RawTags:          map[string]any{"terraform-stack": "shared-dup"},
					},
				},
			},
		},
		TargetNodeExistence:  existence,
		CrossStackEdgeWriter: phase2Writer,
		ReadinessLookup:      readyLookupFor(intent),
		Instruments:          inst,
	}

	res, err := handler.Handle(context.Background(), intent)
	if err != nil {
		t.Fatalf("Handle() error = %v", err)
	}

	// Phase 1 APPLIED_AS must remain completely untouched (only exact ARN managed ASG!)
	if len(phase1Writer.writes) != 1 || len(phase1Writer.writes[0].rows) != 1 {
		t.Fatalf("phase1 APPLIED_AS writes = %+v, want 1 batch of 1 row", phase1Writer.writes)
	}
	if phase1Writer.writes[0].rows[0]["source_uid"] != modAsgStateUID || phase1Writer.writes[0].rows[0]["resolution_mode"] != "arn_exact" {
		t.Fatalf("phase1 APPLIED_AS row = %+v, unexpected mutation", phase1Writer.writes[0].rows[0])
	}

	// Phase 2 edges
	if len(phase2Writer.moduleWrites) != 1 || len(phase2Writer.moduleWrites[0]) != 1 || phase2Writer.moduleWrites[0][0]["target_uid"] != modUID {
		t.Fatalf("moduleWrites = %+v, want 1 APPLIED_FROM_MODULE targeting %s", phase2Writer.moduleWrites, modUID)
	}
	if len(phase2Writer.remoteWrites) != 1 || len(phase2Writer.remoteWrites[0]) != 1 || phase2Writer.remoteWrites[0][0]["target_uid"] != backendUID {
		t.Fatalf("remoteWrites = %+v, want 1 READS_REMOTE_STATE targeting %s", phase2Writer.remoteWrites, backendUID)
	}
	if len(phase2Writer.cloudWrites) != 1 || len(phase2Writer.cloudWrites[0]) != 1 || phase2Writer.cloudWrites[0][0]["resolution_mode"] != "arn_exact" {
		t.Fatalf("cloudWrites = %+v, want 1 READS_CLOUD_RESOURCE", phase2Writer.cloudWrites)
	}
	if len(phase2Writer.tagWrites) != 1 || len(phase2Writer.tagWrites[0]) != 1 || phase2Writer.tagWrites[0][0]["source_uid"] != tagBucketStateUID {
		t.Fatalf("tagWrites = %+v, want exactly 1 TAG_CORRELATED_WITH (ambiguous refused)", phase2Writer.tagWrites)
	}

	// Telemetry checks for matched_unambiguous & ambiguous_refused
	if got := crossStackCounterSum(t, reader, "eshu_dp_tfstate_tag_correlations_total", map[string]string{"outcome": "matched_unambiguous"}); got != 1 {
		t.Fatalf("matched_unambiguous counter = %d, want 1", got)
	}
	if got := crossStackCounterSum(t, reader, "eshu_dp_tfstate_tag_correlations_total", map[string]string{"outcome": "ambiguous_refused"}); got != 1 {
		t.Fatalf("ambiguous_refused counter = %d, want 1", got)
	}
	if res.CanonicalWrites != 5 {
		t.Fatalf("CanonicalWrites = %d, want 5 (1 Phase1 + 4 Phase2)", res.CanonicalWrites)
	}

	// Retry idempotency: rerun produces identical edge sets & retracts cleanly
	_, err = handler.Handle(context.Background(), intent)
	if err != nil {
		t.Fatalf("second Handle() error = %v", err)
	}
	if len(phase2Writer.retractCalls) != 8 {
		t.Fatalf("len(retractCalls) = %d, want 8 (4 per pass)", len(phase2Writer.retractCalls))
	}
}

func TestPhase2CrossStackExternalModulePhysicalAnchorAndRefusals(t *testing.T) {
	t.Parallel()

	const (
		accountID  = "111122223333"
		region     = "us-east-1"
		awsScope   = "aws:111122223333:us-east-1"
		genID      = "gen-aws-2"
		stateScope = "state_snapshot:s3:mod-hash"
		lineage    = "lin-mod"
	)

	modAsgStateUID := expectedStateUID(stateScope, lineage, "module.app.aws_autoscaling_group.this")
	ambAsgStateUID := expectedStateUID(stateScope, lineage, "module.amb.aws_autoscaling_group.this")
	remoteAmbigUID := expectedStateUID(stateScope, lineage, "data.terraform_remote_state.ambig")
	remoteMissingBackendUID := expectedStateUID(stateScope, lineage, "data.terraform_remote_state.absent_node")
	dataMissingStateUID := expectedStateUID(stateScope, lineage, "data.aws_lb_target_group.absent_state")

	intent := contract.Intent{
		Domain:       contract.DomainTerraformStateCloudMaterialization,
		ScopeID:      awsScope,
		GenerationID: genID,
		EntityKeys:   []string{"aws_resource_materialization:" + awsScope},
	}

	// Managed external-module ASG matched purely by physical name anchor (no state ARN!)
	// must NOT emit Phase 1 APPLIED_AS, MUST bridge via APPLIED_FROM_MODULE (state_anchor
	// fallback or HCL UID), while ambiguous multi-target anchors and absent Neo4j nodes
	// are safely skipped/refused.
	asg1 := awsResourceFactWithTags("f-1", accountID, region, "aws_autoscaling_group", "asg-app", "arn:aws:autoscaling:us-east-1:111122223333:autoScalingGroup:1:autoScalingGroupName/asg-app", "asg-app", nil, []string{"asg-app"})
	dupAnchorA := awsResourceFactWithTags("f-2", accountID, region, "aws_autoscaling_group", "dup-a", "arn:aws:autoscaling:us-east-1:111122223333:autoScalingGroup:2:autoScalingGroupName/dup", "shared-name", nil, []string{"shared-name"})
	dupAnchorB := awsResourceFactWithTags("f-3", accountID, region, "aws_autoscaling_group", "dup-b", "arn:aws:autoscaling:us-east-1:111122223333:autoScalingGroup:3:autoScalingGroupName/dup", "shared-name", nil, []string{"shared-name"})
	tgFact := awsResourceFactWithTags("f-4", accountID, region, "aws_lb_target_group", "tg-1", "arn:aws:elasticloadbalancing:us-east-1:111122223333:targetgroup/tg/1", "tg-1", nil, nil)

	phase1Writer := &recordingEdgeWriter{}
	phase2Writer := &recordingCrossStackWriter{}
	existence := &stubCrossStackExistenceLookup{
		stateUIDs: map[string]struct{}{
			modAsgStateUID:          {},
			ambAsgStateUID:          {},
			remoteAmbigUID:          {},
			remoteMissingBackendUID: {},
		},
		moduleUIDs: map[string]struct{}{
			facts.StableID("TerraformStateCanonicalNode", map[string]any{
				"kind":    "module",
				"scope":   stateScope,
				"lineage": lineage,
				"key":     "module.app",
			}): {},
		},
		backendUIDs: map[string]struct{}{},
	}
	inst, reader := newTestInstruments(t)

	handler := Handler{
		FactLoader:           &stubFactLoader{envelopes: []facts.Envelope{asg1, dupAnchorA, dupAnchorB, tgFact}},
		StateARNLookup:       &stubARNMatchLookup{},
		StateNodeExistence:   existence,
		TargetNodeExistence:  existence,
		EdgeWriter:           phase1Writer,
		CrossStackEdgeWriter: phase2Writer,
		CrossStackLookup: &stubCrossStackLookup{
			evidence: CrossStackEvidence{
				ManagedAnchorMatches: []ManagedAnchorStateMatch{
					{
						StateScopeID:     stateScope,
						Lineage:          lineage,
						Address:          "module.app.aws_autoscaling_group.this",
						ModuleAddress:    "module.app",
						ResourceType:     "aws_autoscaling_group",
						StateResourceUID: modAsgStateUID,
						Name:             "asg-app",
						AnchorHashes:     []string{facts.StableID("TerraformStateCorrelationAnchor", map[string]any{"anchor_kind": "name", "value": "asg-app"})},
					},
					{
						StateScopeID:     stateScope,
						Lineage:          lineage,
						Address:          "module.amb.aws_autoscaling_group.this",
						ModuleAddress:    "module.amb",
						ResourceType:     "aws_autoscaling_group",
						StateResourceUID: ambAsgStateUID,
						Name:             "shared-name",
						AnchorHashes:     []string{facts.StableID("TerraformStateCorrelationAnchor", map[string]any{"anchor_kind": "name", "value": "shared-name"})},
					},
				},
				DataCloudMatches: []DataCloudStateMatch{
					{
						StateScopeID:     stateScope,
						Lineage:          lineage,
						Address:          "data.aws_lb_target_group.absent_state",
						DataSourceType:   "aws_lb_target_group",
						StateResourceUID: dataMissingStateUID,
						ARN:              "arn:aws:elasticloadbalancing:us-east-1:111122223333:targetgroup/tg/1",
					},
				},
				RemoteStateReads: []RemoteStateReadEvidence{
					{
						StateScopeID:     stateScope,
						Lineage:          lineage,
						Address:          "data.terraform_remote_state.ambig",
						StateResourceUID: remoteAmbigUID,
						BackendKind:      "s3",
						LocatorHash:      "amb-hash",
						Ambiguous:        true,
					},
					{
						StateScopeID:     stateScope,
						Lineage:          lineage,
						Address:          "data.terraform_remote_state.absent_node",
						StateResourceUID: remoteMissingBackendUID,
						BackendKind:      "s3",
						LocatorHash:      "absent-hash",
						TargetBackendUID: "absent-tb-uid",
					},
				},
			},
		},
		ReadinessLookup: readyLookupFor(intent),
		Instruments:     inst,
	}

	res, err := handler.Handle(context.Background(), intent)
	if err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	// Phase 1 must emit ZERO APPLIED_AS edges for physical-anchor-only external-module match.
	if len(phase1Writer.writes) != 0 {
		t.Fatalf("phase1Writer.writes = %+v, want 0 (never emit APPLIED_AS for non-ARN module anchor)", phase1Writer.writes)
	}
	// Only module.app -> state_anchor module node survives (ambiguous module.amb refused!).
	if len(phase2Writer.moduleWrites) != 1 || len(phase2Writer.moduleWrites[0]) != 1 {
		t.Fatalf("moduleWrites = %+v, want 1 state_anchor edge", phase2Writer.moduleWrites)
	}
	if got := phase2Writer.moduleWrites[0][0]["resolution_mode"]; got != "state_anchor" {
		t.Fatalf("resolution_mode = %v, want state_anchor", got)
	}
	// Absent source state node + absent target backend node + ambiguous remote state must emit ZERO writes.
	if len(phase2Writer.cloudWrites) != 0 || len(phase2Writer.remoteWrites) != 0 {
		t.Fatalf("unexpected writes for absent/ambiguous targets: cloud=%+v remote=%+v", phase2Writer.cloudWrites, phase2Writer.remoteWrites)
	}
	if res.CanonicalWrites != 1 {
		t.Fatalf("CanonicalWrites = %d, want 1", res.CanonicalWrites)
	}
	if got := crossStackCounterSum(t, reader, "eshu_dp_tfstate_cross_stack_edges_total", map[string]string{"edge_type": "READS_REMOTE_STATE", "outcome": "ambiguous"}); got != 1 {
		t.Fatalf("READS_REMOTE_STATE ambiguous metric = %d, want 1", got)
	}
	if got := crossStackCounterSum(t, reader, "eshu_dp_tfstate_cross_stack_edges_total", map[string]string{"edge_type": "READS_REMOTE_STATE", "outcome": "skipped"}); got != 1 {
		t.Fatalf("READS_REMOTE_STATE skipped metric = %d, want 1", got)
	}
	if got := crossStackCounterSum(t, reader, "eshu_dp_tfstate_cross_stack_edges_total", map[string]string{"edge_type": "READS_CLOUD_RESOURCE", "outcome": "skipped"}); got != 1 {
		t.Fatalf("READS_CLOUD_RESOURCE skipped metric = %d, want 1", got)
	}
}

func TestResolveManagedModuleAnchorTouchesStrictOneToOneAndBuildAppliedFromModuleUnambiguousARN(t *testing.T) {
	t.Parallel()

	// 1. N:1 contention on a single CloudResource must reject BOTH managed state resources.
	candidates := []cloudCandidate{{
		TargetUID:    "cr-asg-shared",
		ResourceType: "aws_autoscaling_group",
		Name:         "asg-shared",
	}}
	touches, ambig := resolveManagedModuleAnchorTouches(candidates, []ManagedAnchorStateMatch{
		{
			StateScopeID:     "state_snapshot:s3:a",
			Lineage:          "lin-a",
			Address:          "module.a.aws_autoscaling_group.this",
			ModuleAddress:    "module.a",
			ResourceType:     "aws_autoscaling_group",
			StateResourceUID: "tsr-a",
			Name:             "asg-shared",
		},
		{
			StateScopeID:     "state_snapshot:s3:b",
			Lineage:          "lin-b",
			Address:          "module.b.aws_autoscaling_group.this",
			ModuleAddress:    "module.b",
			ResourceType:     "aws_autoscaling_group",
			StateResourceUID: "tsr-b",
			Name:             "asg-shared",
		},
	})
	if len(touches) != 0 || ambig == 0 {
		t.Fatalf("N:1 contention touches = %+v, ambig = %d; want 0 touches and ambig > 0", touches, ambig)
	}

	// 2. Coupled bipartite contention: S1 matches {C1, C2} AND S2 matches {C1}.
	// C1 has cloud degree 2 across {S1, S2}, so S2->C1 MUST ALSO be rejected!
	coupledCandidates := []cloudCandidate{
		{
			TargetUID:    "cr-c1",
			ResourceType: "aws_autoscaling_group",
			ResourceID:   "id-shared",
			Name:         "name-only-s1",
		},
		{
			TargetUID:    "cr-c2",
			ResourceType: "aws_autoscaling_group",
			Name:         "name-only-s1",
		},
	}
	touchesCoupled, ambigCoupled := resolveManagedModuleAnchorTouches(coupledCandidates, []ManagedAnchorStateMatch{
		{
			StateScopeID:     "state_snapshot:s3:a",
			Lineage:          "lin-a",
			Address:          "module.s1.aws_autoscaling_group.this",
			ModuleAddress:    "module.s1",
			ResourceType:     "aws_autoscaling_group",
			StateResourceUID: "tsr-s1",
			Name:             "name-only-s1",
		},
		{
			StateScopeID:     "state_snapshot:s3:b",
			Lineage:          "lin-b",
			Address:          "module.s2.aws_autoscaling_group.this",
			ModuleAddress:    "module.s2",
			ResourceType:     "aws_autoscaling_group",
			StateResourceUID: "tsr-s2",
			ResourceID:       "id-shared",
		},
	})
	if len(touchesCoupled) != 0 || ambigCoupled < 2 {
		t.Fatalf("coupled bipartite touches = %+v, ambig = %d; want 0 touches and ambig >= 2", touchesCoupled, ambigCoupled)
	}

	// 3. buildAppliedFromModuleRows must refuse ambiguous ARN matches (len(matches) > 1).
	modRows, modAmbig, modUnresolved := buildAppliedFromModuleRows(
		map[string][]ActiveStateARNMatch{
			"arn:aws:ec2:us-east-1:111122223333:instance/i-dup": {
				{StateScopeID: "state_snapshot:s3:a", Lineage: "lin-a", Address: "module.a.aws_instance.app"},
				{StateScopeID: "state_snapshot:s3:b", Lineage: "lin-b", Address: "module.b.aws_instance.app"},
			},
			"arn:aws:ec2:us-east-1:111122223333:instance/i-nolineage": {
				{StateScopeID: "state_snapshot:s3:c", Lineage: "", Address: "module.c.aws_instance.app"},
			},
		},
		nil,
		nil,
		nil,
	)
	if len(modRows) != 0 || modAmbig != 2 || modUnresolved != 1 {
		t.Fatalf("buildAppliedFromModuleRows() rows=%d ambig=%d unresolved=%d, want (0, 2, 1)", len(modRows), modAmbig, modUnresolved)
	}
}

func TestPhase2EvidenceSummaryAndUnresolvedModuleMetric(t *testing.T) {
	t.Parallel()

	const (
		accountID  = "111122223333"
		region     = "us-east-1"
		awsScope   = "aws:111122223333:us-east-1"
		genID      = "gen-aws-summary"
		stateScope = "state_snapshot:s3:sum-hash"
		lineage    = "lin-sum"
		asgARN     = "arn:aws:autoscaling:us-east-1:111122223333:autoScalingGroup:1:autoScalingGroupName/asg-sum"
	)

	intent := contract.Intent{
		Domain:       contract.DomainTerraformStateCloudMaterialization,
		ScopeID:      awsScope,
		GenerationID: genID,
		EntityKeys:   []string{"aws_resource_materialization:" + awsScope},
	}
	asgFact := awsResourceFactWithTags("f-asg", accountID, region, "aws_autoscaling_group", "asg-sum", asgARN, "asg-sum", nil, []string{asgARN})
	phase2Writer := &recordingCrossStackWriter{}
	inst, reader := newTestInstruments(t)

	handler := Handler{
		FactLoader: &stubFactLoader{envelopes: []facts.Envelope{asgFact}},
		StateARNLookup: &stubARNMatchLookup{
			matches: []ActiveStateARNMatch{{
				ARN:               asgARN,
				StateScopeID:      stateScope,
				StateGenerationID: "gen-state",
				Lineage:           "", // forces unresolved module target
				Address:           "module.app.aws_autoscaling_group.this",
				ResourceType:      "aws_autoscaling_group",
			}},
		},
		EdgeWriter:           &recordingEdgeWriter{},
		CrossStackEdgeWriter: phase2Writer,
		CrossStackLookup: &stubCrossStackLookup{
			evidence: CrossStackEvidence{
				DataCloudMatches: []DataCloudStateMatch{{
					StateScopeID:     stateScope,
					Lineage:          lineage,
					Address:          "data.aws_autoscaling_group.self",
					DataSourceType:   "aws_autoscaling_group",
					StateResourceUID: "tsr-data-self",
					ARN:              asgARN,
				}},
			},
		},
		ReadinessLookup: readyLookupFor(intent),
		Instruments:     inst,
	}

	res, err := handler.Handle(context.Background(), intent)
	if err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	for _, wantSubstr := range []string{
		"APPLIED_FROM_MODULE=",
		"READS_REMOTE_STATE=",
		"READS_CLOUD_RESOURCE=",
		"TAG_CORRELATED_WITH=",
	} {
		if !containsSubstring(res.EvidenceSummary, wantSubstr) {
			t.Fatalf("EvidenceSummary = %q, want substring %q", res.EvidenceSummary, wantSubstr)
		}
	}
	if got := crossStackCounterSum(t, reader, "eshu_dp_tfstate_cross_stack_edges_total", map[string]string{"edge_type": "APPLIED_FROM_MODULE", "outcome": "unresolved"}); got != 1 {
		t.Fatalf("APPLIED_FROM_MODULE unresolved counter = %d, want 1", got)
	}
}

type recordingCrossStackLogHandler struct {
	mu      sync.Mutex
	records []slog.Record
}

func (h *recordingCrossStackLogHandler) Enabled(_ context.Context, _ slog.Level) bool {
	return true
}

func (h *recordingCrossStackLogHandler) Handle(_ context.Context, r slog.Record) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.records = append(h.records, r.Clone())
	return nil
}

func (h *recordingCrossStackLogHandler) WithAttrs(_ []slog.Attr) slog.Handler { return h }
func (h *recordingCrossStackLogHandler) WithGroup(_ string) slog.Handler      { return h }

func TestCrossStackTruncatedEvidenceSkipsPhase2RetractWhileWritingBoundedPrefix(t *testing.T) {
	// Mutates global slog default briefly; do not run t.Parallel().
	const (
		accountID  = "111122223333"
		region     = "us-east-1"
		awsScope   = "aws:111122223333:us-east-1"
		genID      = "gen-aws-trunc"
		stateScope = "state_snapshot:s3:trunc-hash"
		lineage    = "lin-trunc"
		tgARN      = "arn:aws:elasticloadbalancing:us-east-1:111122223333:targetgroup/trunc/1"
	)

	intent := contract.Intent{
		Domain:       contract.DomainTerraformStateCloudMaterialization,
		ScopeID:      awsScope,
		GenerationID: genID,
		EntityKeys:   []string{"aws_resource_materialization:" + awsScope},
	}
	tgFact := awsResourceFactWithTags("f-tg", accountID, region, "aws_lb_target_group", "tg-1", tgARN, "tg-1", nil, []string{tgARN})

	baseEvidence := CrossStackEvidence{
		DataCloudMatches: []DataCloudStateMatch{{
			StateScopeID:     stateScope,
			Lineage:          lineage,
			Address:          "data.aws_lb_target_group.shared",
			DataSourceType:   "aws_lb_target_group",
			StateResourceUID: "tsr-data-trunc",
			ARN:              tgARN,
		}},
	}

	// 1. Truncated evidence skips Phase 2 retract while still writing bounded prefix and logging WARN.
	truncLog := &recordingCrossStackLogHandler{}
	testlogging.CaptureSlogDefault(t, func(io.Writer) slog.Handler { return truncLog })

	truncEv := baseEvidence
	truncEv.Truncated = true
	phase1Trunc := &recordingEdgeWriter{}
	phase2Trunc := &recordingCrossStackWriter{}

	hTrunc := Handler{
		FactLoader:           &stubFactLoader{envelopes: []facts.Envelope{tgFact}},
		StateARNLookup:       &stubARNMatchLookup{},
		EdgeWriter:           phase1Trunc,
		CrossStackEdgeWriter: phase2Trunc,
		CrossStackLookup:     &stubCrossStackLookup{evidence: truncEv},
		ReadinessLookup:      readyLookupFor(intent),
		PriorGenerationCheck: func(context.Context, string, string) (bool, error) { return true, nil },
	}
	resTrunc, err := hTrunc.Handle(context.Background(), intent)
	if err != nil {
		t.Fatalf("Handle(truncated) error = %v", err)
	}
	if len(phase2Trunc.retractCalls) != 0 {
		t.Fatalf("truncated Phase 2 retractCalls = %+v, want 0 (must skip retract when evidence is truncated)", phase2Trunc.retractCalls)
	}
	if len(phase2Trunc.cloudWrites) != 1 || resTrunc.CanonicalWrites != 1 {
		t.Fatalf("truncated Phase 2 writes = %d, CanonicalWrites = %d; want 1 bounded prefix write", len(phase2Trunc.cloudWrites), resTrunc.CanonicalWrites)
	}
	if len(phase1Trunc.retracts) != 1 {
		t.Fatalf("Phase 1 retracts = %d, want 1 (Phase 1 APPLIED_AS still retracts normally)", len(phase1Trunc.retracts))
	}
	foundTruncWarn := false
	for _, rec := range truncLog.records {
		if rec.Level == slog.LevelWarn && containsSubstring(rec.Message, "truncated") {
			foundTruncWarn = true
			break
		}
	}
	if !foundTruncWarn {
		t.Fatalf("expected WARN log mentioning truncated Phase 2 retract skip, got %d records", len(truncLog.records))
	}

	// 2. Non-truncated evidence retracts all 4 Phase 2 edge families normally.
	phase2Full := &recordingCrossStackWriter{}
	hFull := Handler{
		FactLoader:           &stubFactLoader{envelopes: []facts.Envelope{tgFact}},
		StateARNLookup:       &stubARNMatchLookup{},
		EdgeWriter:           &recordingEdgeWriter{},
		CrossStackEdgeWriter: phase2Full,
		CrossStackLookup:     &stubCrossStackLookup{evidence: baseEvidence},
		ReadinessLookup:      readyLookupFor(intent),
		PriorGenerationCheck: func(context.Context, string, string) (bool, error) { return true, nil },
	}
	if _, err := hFull.Handle(context.Background(), intent); err != nil {
		t.Fatalf("Handle(non-truncated) error = %v", err)
	}
	if len(phase2Full.retractCalls) != 4 {
		t.Fatalf("non-truncated Phase 2 retractCalls = %d, want 4", len(phase2Full.retractCalls))
	}
}

func containsSubstring(haystack, needle string) bool {
	return len(needle) == 0 || (len(haystack) >= len(needle) && func() bool {
		for i := 0; i+len(needle) <= len(haystack); i++ {
			if haystack[i:i+len(needle)] == needle {
				return true
			}
		}
		return false
	}())
}
