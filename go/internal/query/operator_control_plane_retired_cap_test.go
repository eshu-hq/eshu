// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/testutil"
	"github.com/eshu-hq/eshu/go/internal/status"
	"github.com/eshu-hq/eshu/go/internal/status/collector"
)

func familyWithRetiredInstances(count int) status.OperatorCollectorFamily {
	retired := make([]collector.RetiredInstance, 0, count)
	// Descending ids so the cap must sort before it truncates.
	for i := count - 1; i >= 0; i-- {
		retired = append(retired, collector.RetiredInstance{InstanceID: fmt.Sprintf("retired-%04d", i)})
	}
	return status.OperatorCollectorFamily{CollectorKind: "git", RetiredDisabledInstances: retired}
}

// TestOperatorCollectorFamiliesCapRetiredDisabledInstances proves the retired
// sibling list is capped in instance_id order, flagged, and that the count keeps
// the full total so the cut is measurable.
func TestOperatorCollectorFamiliesCapRetiredDisabledInstances(t *testing.T) {
	t.Parallel()

	const extra = 9
	rows := operatorCollectorFamiliesToSlice(
		[]status.OperatorCollectorFamily{familyWithRetiredInstances(operatorRetiredInstanceLimit + extra)}, false)
	instances := rows[0]["retired_disabled_instances"].([]map[string]any)
	if len(instances) != operatorRetiredInstanceLimit {
		t.Fatalf("retired_disabled_instances len = %d, want %d", len(instances), operatorRetiredInstanceLimit)
	}
	if instances[0]["instance_id"] != "retired-0000" {
		t.Fatalf("first retired instance = %v, want retired-0000 (stable head)", instances[0]["instance_id"])
	}
	if rows[0]["retired_disabled_instances_truncated"] != true {
		t.Fatalf("retired_disabled_instances_truncated = %v, want true", rows[0]["retired_disabled_instances_truncated"])
	}
	if rows[0]["retired_disabled_count"] != operatorRetiredInstanceLimit+extra {
		t.Fatalf("retired_disabled_count = %v, want the full total %d", rows[0]["retired_disabled_count"], operatorRetiredInstanceLimit+extra)
	}
}

// TestOperatorCollectorFamiliesRetiredAtTheCapIsNotTruncated pins that exactly
// the cap keeps every row and carries no signal.
func TestOperatorCollectorFamiliesRetiredAtTheCapIsNotTruncated(t *testing.T) {
	t.Parallel()

	rows := operatorCollectorFamiliesToSlice(
		[]status.OperatorCollectorFamily{familyWithRetiredInstances(operatorRetiredInstanceLimit)}, false)
	if n := len(rows[0]["retired_disabled_instances"].([]map[string]any)); n != operatorRetiredInstanceLimit {
		t.Fatalf("retired_disabled_instances len = %d, want %d", n, operatorRetiredInstanceLimit)
	}
	if _, present := rows[0]["retired_disabled_instances_truncated"]; present {
		t.Fatal("retired_disabled_instances_truncated present at the cap")
	}
}

// TestOpenAPIDocumentsRetiredDisabledInstancesTruncated proves the signal is a
// described boolean on the collector family item.
func TestOpenAPIDocumentsRetiredDisabledInstancesTruncated(t *testing.T) {
	t.Parallel()

	var spec map[string]any
	if err := json.Unmarshal([]byte(OpenAPISpec()), &spec); err != nil {
		t.Fatalf("json.Unmarshal(OpenAPISpec()) error = %v, want nil", err)
	}
	paths := testutil.MustMapField(t, spec, "paths")
	get := testutil.MustMapField(t, testutil.MustMapField(t, paths, "/api/v0/status/operator-control-plane"), "get")
	families := testutil.MustMapField(t, okResponseProperties(get), "collector_families")
	item := testutil.MustMapField(t, testutil.MustMapField(t, families, "items"), "properties")
	field := testutil.MustMapField(t, item, "retired_disabled_instances_truncated")
	if field["type"] != "boolean" || field["description"] == "" {
		t.Fatalf("retired_disabled_instances_truncated = %#v, want a described boolean", field)
	}
}
