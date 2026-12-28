// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package topology

import (
	"context"
	"slices"
	"testing"

	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

const (
	iamAccount  = "123456789012"
	iamRoleARN  = "arn:aws:iam::123456789012:role/app-role"
	iamRoleType = "aws_iam_role"
)

func iamRoleFact(t *testing.T, id, group, anchor string) facts.Envelope {
	t.Helper()
	return platformFact(t, id, map[string]any{
		"object_id": id, "cluster_id": "c1", "name": id,
		"group_version_resource": group + "/v1beta1/roles",
		"family":                 "crossplane", "kind": "Role",
		"correlation_anchors": []string{anchor},
	})
}

// TestCrossplaneAWSManagedRoleProjectsAndBridgesToCloudResource proves the
// end-to-end Fork 2A path: an Upbound AWS IAM Role managed resource is
// admitted as a KubernetesCrossplaneResource (kind Role), keeps its AWS ARN
// anchor, and links BACKED_BY the exact CloudResource that owns that ARN.
func TestCrossplaneAWSManagedRoleProjectsAndBridgesToCloudResource(t *testing.T) {
	t.Parallel()

	for _, group := range []string{"iam.aws.upbound.io", "iam.aws.m.upbound.io"} {
		t.Run(group, func(t *testing.T) {
			t.Parallel()
			snap, err := Build([]facts.Envelope{iamRoleFact(t, "cr:role", group, iamRoleARN)})
			if err != nil {
				t.Fatalf("Build() error = %v", err)
			}
			if len(snap.Quarantined) != 0 {
				t.Fatalf("Quarantined = %+v, want the AWS managed Role admitted", snap.Quarantined)
			}
			rows := snap.Nodes[crossplaneResourceLabel]
			if len(rows) != 1 || rowString(rows[0], "kind") != "Role" || rowString(rows[0], "uid") != "cr:role" {
				t.Fatalf("crossplane nodes = %v, want one Role node cr:role", rows)
			}
			if len(snap.Bridge.CrossplaneResources) != 1 ||
				!slices.Equal(snap.Bridge.CrossplaneResources[0].CorrelationAnchors, []string{iamRoleARN}) {
				t.Fatalf("CrossplaneResources = %+v, want the ARN anchor preserved", snap.Bridge.CrossplaneResources)
			}

			lookup := &fakeLookup{aws: []facts.Envelope{
				awsResource(iamAccount, "global", iamRoleType, "app-role", iamRoleARN, iamRoleARN),
			}}
			got := resolve(t, lookup, snap)
			assertBridges(t, got, wantBridge{
				relBackedBy, "cr:role", uidOf(iamAccount, "global", iamRoleType, "app-role"), resolutionCrossplaneCorrelationAnchorARN,
			})
			if got.CrossplaneAWSOutcomes[crossplaneOutcomeLinked] != 1 || len(got.Skipped) != 0 {
				t.Errorf("outcomes = %v skipped = %v, want linked=1 and no skips", got.CrossplaneAWSOutcomes, got.Skipped)
			}
		})
	}
}

// TestCrossplaneAWSManagedRoleDeniedGroupsStayOutOfTheTopology proves the
// roles exception is group-qualified here too: an RBAC or custom-group Role
// is not admitted as a Crossplane resource and never reaches the bridge.
func TestCrossplaneAWSManagedRoleDeniedGroupsStayOutOfTheTopology(t *testing.T) {
	t.Parallel()

	for _, group := range []string{"rbac.authorization.k8s.io", "custom.example.com", "aws.upbound.io"} {
		snap, err := Build([]facts.Envelope{iamRoleFact(t, "cr:denied", group, iamRoleARN)})
		if err != nil {
			t.Fatalf("%s: Build() error = %v", group, err)
		}
		if len(snap.Nodes[crossplaneResourceLabel]) != 0 || len(snap.Bridge.CrossplaneResources) != 0 {
			t.Errorf("%s: denied roles admitted: nodes=%v resources=%+v", group, snap.Nodes[crossplaneResourceLabel], snap.Bridge.CrossplaneResources)
		}
		if len(snap.Quarantined) != 1 {
			t.Errorf("%s: Quarantined = %+v, want one input_invalid quarantine", group, snap.Quarantined)
		}
	}
}

// TestCrossplaneAWSBridgeOutcomesCountLinkedUnresolvedAmbiguous proves the
// resolver reports one outcome per exact ARN anchor without changing which
// bridges or skips it already produced.
func TestCrossplaneAWSBridgeOutcomesCountLinkedUnresolvedAmbiguous(t *testing.T) {
	t.Parallel()

	missingARN := "arn:aws:iam::123456789012:role/missing-role"
	ambigARN := "arn:aws:iam::123456789012:role/ambig-role"
	snap, err := Build([]facts.Envelope{
		iamRoleFact(t, "cr:linked", "iam.aws.upbound.io", iamRoleARN),
		iamRoleFact(t, "cr:missing", "iam.aws.m.upbound.io", missingARN),
		iamRoleFact(t, "cr:ambig", "iam.aws.upbound.io", ambigARN),
	})
	if err != nil {
		t.Fatalf("Build() error = %v", err)
	}
	lookup := &fakeLookup{aws: []facts.Envelope{
		awsResource(iamAccount, "global", iamRoleType, "app-role", iamRoleARN, iamRoleARN),
		awsResource(iamAccount, "global", iamRoleType, "ambig-1", ambigARN, ambigARN),
		awsResource(iamAccount, "us-east-1", iamRoleType, "ambig-2", ambigARN, ambigARN),
	}}
	got := resolve(t, lookup, snap)
	assertBridges(t, got, wantBridge{
		relBackedBy, "cr:linked", uidOf(iamAccount, "global", iamRoleType, "app-role"), resolutionCrossplaneCorrelationAnchorARN,
	})
	want := map[string]int{crossplaneOutcomeLinked: 1, skipUnresolved: 1, skipAmbiguous: 1}
	for outcome, count := range want {
		if got.CrossplaneAWSOutcomes[outcome] != count {
			t.Errorf("CrossplaneAWSOutcomes[%s] = %d, want %d (all: %v)", outcome, got.CrossplaneAWSOutcomes[outcome], count, got.CrossplaneAWSOutcomes)
		}
	}
	if len(got.CrossplaneAWSOutcomes) != len(want) {
		t.Errorf("CrossplaneAWSOutcomes = %v, want exactly %v", got.CrossplaneAWSOutcomes, want)
	}
	if got.Skipped[skipUnresolved] != 1 || got.Skipped[skipAmbiguous] != 1 {
		t.Errorf("Skipped = %v, want the shared skip counts unchanged (1 unresolved, 1 ambiguous)", got.Skipped)
	}
}

// TestHandlerRecordsCrossplaneAWSBridgeOutcomeMetric proves the handler emits
// eshu_dp_kubernetes_topology_crossplane_aws_bridge_total once per outcome,
// after the bridge write and retract succeed.
func TestHandlerRecordsCrossplaneAWSBridgeOutcomeMetric(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })
	inst, err := telemetry.NewInstruments(provider.Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}

	missingARN := "arn:aws:iam::123456789012:role/missing-role"
	w := &recordingWriter{}
	h := Handler{
		FactLoader: fakeLoader{[]facts.Envelope{
			iamRoleFact(t, "cr:linked", "iam.aws.upbound.io", iamRoleARN),
			iamRoleFact(t, "cr:missing", "iam.aws.upbound.io", missingARN),
		}},
		Writer: w,
		BridgeDependencies: BridgeDependencies{
			CrossScope: &fakeLookup{aws: []facts.Envelope{
				awsResource(iamAccount, "global", iamRoleType, "app-role", iamRoleARN, iamRoleARN),
			}},
			BridgeWriter: &bridgeRecorder{w: w},
		},
		Instruments: inst,
	}
	if _, err := h.Handle(t.Context(), claimedIntent(nil)); err != nil {
		t.Fatalf("Handle() error = %v", err)
	}

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(t.Context(), &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	got := map[string]int64{}
	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name != "eshu_dp_kubernetes_topology_crossplane_aws_bridge_total" {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				t.Fatalf("metric data = %T, want Sum[int64]", m.Data)
			}
			for _, dp := range sum.DataPoints {
				outcome, _ := dp.Attributes.Value(attribute.Key("outcome"))
				got[outcome.AsString()] += dp.Value
			}
		}
	}
	want := map[string]int64{crossplaneOutcomeLinked: 1, skipUnresolved: 1}
	if len(got) != len(want) || got[crossplaneOutcomeLinked] != 1 || got[skipUnresolved] != 1 {
		t.Fatalf("crossplane aws bridge metric = %v, want %v", got, want)
	}
}
