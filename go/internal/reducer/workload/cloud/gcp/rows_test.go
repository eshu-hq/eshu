// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package gcp

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/reducer/aws/endpoint/join"
)

const (
	assetType = "run.googleapis.com/Service"
	fullName  = "//run.googleapis.com/projects/p1/locations/us-central1/services/checkout"
)

func resource(id, name string, labels any) facts.Envelope {
	payload := map[string]any{
		"full_resource_name": name,
		"asset_type":         assetType,
		"project_id":         "p1",
		"location":           "us-central1",
	}
	if labels != nil {
		payload["labels"] = labels
	}
	return facts.Envelope{
		FactID: id, FactKind: cloud.GCPCloudResourceFactKind, SchemaVersion: "1.0.0", StableFactKey: "k-" + id,
		CollectorKind: "gcp_cloud", SourceRef: facts.Ref{SourceSystem: "gcp", SourceRecordID: name}, Payload: payload,
	}
}

func uid(name string) string {
	return join.CloudResourceUID("p1", "us-central1", assetType, name)
}

func TestExtractRowsPromotesExactWorkloadLabels(t *testing.T) {
	t.Parallel()
	rows, skipped, quarantined, err := ExtractRows([]facts.Envelope{
		resource("f1", fullName, map[string]any{"eshu-workload": "checkout", "eshu-environment": "prod", "team": "pay"}),
	})
	if err != nil || len(quarantined) != 0 || len(skipped) != 0 {
		t.Fatalf("err=%v quarantined=%v skipped=%v", err, quarantined, skipped)
	}
	if len(rows) != 1 {
		t.Fatalf("rows = %d, want 1", len(rows))
	}
	row := rows[0]
	want := map[string]any{
		"workload_id":           "workload:checkout",
		"cloud_resource_uid":    uid(fullName),
		"relationship_type":     "USES",
		"resolution_mode":       "explicit_workload_anchor",
		"environment":           "prod",
		"relationship_basis":    "gcp_resource_label_anchor",
		"service_anchor_source": "label:eshu-workload",
		"source_fact_id":        "f1",
	}
	for k, v := range want {
		if row[k] != v {
			t.Errorf("row[%q] = %v, want %v", k, row[k], v)
		}
	}
	if _, ok := row["workload_repository_id"]; ok {
		t.Error("GCP rows must omit workload_repository_id")
	}
}

func TestExtractRowsSkipsMissingRedactedOrInvalidLabels(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		labels any
		reason string
	}{
		"no labels":            {nil, SkipMissingWorkloadAnchor},
		"no workload label":    {map[string]any{"eshu-environment": "prod"}, SkipMissingWorkloadAnchor},
		"no environment label": {map[string]any{"eshu-workload": "checkout"}, SkipMissingEnvironment},
		"redacted workload":    {map[string]any{"eshu-workload": "redacted:sha256:ab12", "eshu-environment": "prod"}, SkipAnchorRedactedOrInvalid},
		"uppercase workload":   {map[string]any{"eshu-workload": "Checkout", "eshu-environment": "prod"}, SkipAnchorRedactedOrInvalid},
		"invalid environment":  {map[string]any{"eshu-workload": "checkout", "eshu-environment": "-prod"}, SkipAnchorRedactedOrInvalid},
		"overlong workload":    {map[string]any{"eshu-workload": "a234567890123456789012345678901234567890123456789012345678901234", "eshu-environment": "prod"}, SkipAnchorRedactedOrInvalid},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			rows, skipped, quarantined, err := ExtractRows([]facts.Envelope{resource("f1", fullName, tc.labels)})
			if err != nil || len(quarantined) != 0 {
				t.Fatalf("err=%v quarantined=%v", err, quarantined)
			}
			if len(rows) != 0 || skipped[tc.reason] != 1 {
				t.Fatalf("rows=%v skipped=%v, want one %s skip", rows, skipped, tc.reason)
			}
		})
	}
}

func TestExtractRowsQuarantinesMalformedLabels(t *testing.T) {
	t.Parallel()
	for name, labels := range map[string]any{
		"labels not an object": []any{"eshu-workload"},
		"label not a string":   map[string]any{"eshu-workload": 7, "eshu-environment": "prod"},
	} {
		t.Run(name, func(t *testing.T) {
			rows, _, quarantined, err := ExtractRows([]facts.Envelope{resource("f1", fullName, labels)})
			if err != nil {
				t.Fatal(err)
			}
			if len(rows) != 0 || len(quarantined) != 1 || quarantined[0].FactID != "f1" {
				t.Fatalf("rows=%v quarantined=%v, want the fact quarantined", rows, quarantined)
			}
		})
	}
}

func TestExtractRowsSkipsAmbiguousAnchorsPerCloudResource(t *testing.T) {
	t.Parallel()
	rows, skipped, _, err := ExtractRows([]facts.Envelope{
		resource("f1", fullName, map[string]any{"eshu-workload": "checkout", "eshu-environment": "prod"}),
		resource("f2", fullName, map[string]any{"eshu-workload": "payments", "eshu-environment": "prod"}),
		resource("f3", fullName+"-2", map[string]any{"eshu-workload": "checkout", "eshu-environment": "prod"}),
		resource("f4", fullName+"-2", map[string]any{"eshu-workload": "checkout", "eshu-environment": "staging"}),
		resource("f5", fullName+"-3", map[string]any{"eshu-workload": "checkout", "eshu-environment": "prod"}),
		resource("f6", fullName+"-3", map[string]any{"eshu-workload": "checkout", "eshu-environment": "prod"}),
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0]["cloud_resource_uid"] != uid(fullName+"-3") || rows[0]["source_fact_id"] != "f5" {
		t.Fatalf("rows = %v, want only the agreeing resource, from its first fact", rows)
	}
	if skipped[SkipAmbiguousAnchor] != 2 {
		t.Fatalf("skipped = %v, want two ambiguous resources (two workloads; two environments)", skipped)
	}
}

func TestExtractRowsIgnoresTombstonesAndOtherKinds(t *testing.T) {
	t.Parallel()
	tomb := resource("f1", fullName, map[string]any{"eshu-workload": "checkout", "eshu-environment": "prod"})
	tomb.IsTombstone = true
	other := resource("f2", fullName, map[string]any{"eshu-workload": "checkout", "eshu-environment": "prod"})
	other.FactKind = cloud.AWSResourceFactKind
	rows, skipped, quarantined, err := ExtractRows([]facts.Envelope{tomb, other})
	if err != nil || len(rows)+len(skipped)+len(quarantined) != 0 {
		t.Fatalf("rows=%v skipped=%v quarantined=%v err=%v", rows, skipped, quarantined, err)
	}
}

func TestExtractRowsSkipsBlankIdentity(t *testing.T) {
	t.Parallel()
	rows, skipped, _, err := ExtractRows([]facts.Envelope{resource("f1", "", map[string]any{"eshu-workload": "checkout", "eshu-environment": "prod"})})
	if err != nil || len(rows) != 0 || skipped[SkipMissingResource] != 1 {
		t.Fatalf("rows=%v skipped=%v err=%v", rows, skipped, err)
	}
}
