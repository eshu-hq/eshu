// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/testutil"
	"github.com/eshu-hq/eshu/go/internal/status"
	"github.com/eshu-hq/eshu/go/internal/status/collector"
)

// TestCoordinatorToMapBoundsUnboundedArrays proves the three fleet-sized
// coordinator arrays are capped after a deterministic sort and that the cap is
// signalled, so a large fleet cannot grow the status response without limit.
func TestCoordinatorToMapBoundsUnboundedArrays(t *testing.T) {
	t.Parallel()

	const extra = 7
	snapshot := &status.CoordinatorSnapshot{}
	// Insert in descending order so the cap must sort before it truncates.
	for i := coordinatorCollectorInstanceLimit + extra - 1; i >= 0; i-- {
		snapshot.CollectorInstances = append(snapshot.CollectorInstances, collector.InstanceSummary{
			InstanceID: fmt.Sprintf("instance-%04d", i), CollectorKind: "git",
		})
	}
	for i := coordinatorCollectorBackpressureLimit + extra - 1; i >= 0; i-- {
		snapshot.CollectorBackpressure = append(snapshot.CollectorBackpressure, collector.BackpressureSnapshot{
			CollectorKind: "git", CollectorInstanceID: fmt.Sprintf("instance-%04d", i),
		})
	}
	for i := coordinatorSourcePacingLimit + extra - 1; i >= 0; i-- {
		snapshot.SourcePacing = append(snapshot.SourcePacing, collector.SourcePacingSnapshot{
			SourceSystem: fmt.Sprintf("source-%04d", i),
		})
	}

	got := coordinatorToMap(snapshot)
	instances := got["collector_instances"].([]map[string]any)
	backpressure := got["collector_backpressure"].([]map[string]any)
	pacing := got["source_pacing"].([]map[string]any)
	if len(instances) != coordinatorCollectorInstanceLimit {
		t.Fatalf("collector_instances len = %d, want %d", len(instances), coordinatorCollectorInstanceLimit)
	}
	if len(backpressure) != coordinatorCollectorBackpressureLimit {
		t.Fatalf("collector_backpressure len = %d, want %d", len(backpressure), coordinatorCollectorBackpressureLimit)
	}
	if len(pacing) != coordinatorSourcePacingLimit {
		t.Fatalf("source_pacing len = %d, want %d", len(pacing), coordinatorSourcePacingLimit)
	}
	if instances[0]["instance_id"] != "instance-0000" || backpressure[0]["collector_instance_id"] != "instance-0000" ||
		pacing[0]["source_system"] != "source-0000" {
		t.Fatalf("kept rows are not the deterministic head: %v %v %v", instances[0], backpressure[0], pacing[0])
	}
	for _, key := range []string{
		"collector_instances_truncated", "collector_backpressure_truncated", "source_pacing_truncated",
	} {
		if got[key] != true {
			t.Fatalf("%s = %v, want true", key, got[key])
		}
	}
}

// TestCoordinatorToMapAtTheCapIsNotTruncated pins that a fleet exactly at the
// cap keeps every row and carries no truncation signal.
func TestCoordinatorToMapAtTheCapIsNotTruncated(t *testing.T) {
	t.Parallel()

	snapshot := &status.CoordinatorSnapshot{}
	for i := 0; i < coordinatorCollectorInstanceLimit; i++ {
		snapshot.CollectorInstances = append(snapshot.CollectorInstances, collector.InstanceSummary{
			InstanceID: fmt.Sprintf("instance-%04d", i), CollectorKind: "git", LastObservedAt: time.Unix(0, 0),
		})
	}
	got := coordinatorToMap(snapshot)
	if n := len(got["collector_instances"].([]map[string]any)); n != coordinatorCollectorInstanceLimit {
		t.Fatalf("collector_instances len = %d, want %d", n, coordinatorCollectorInstanceLimit)
	}
	for _, key := range []string{
		"collector_instances_truncated", "collector_backpressure_truncated", "source_pacing_truncated",
	} {
		if _, present := got[key]; present {
			t.Fatalf("%s present below the cap", key)
		}
	}
}

// TestOpenAPIDocumentsCoordinatorTruncationSignals proves the three signals are
// declared as non-array booleans on the shared coordinator schema.
func TestOpenAPIDocumentsCoordinatorTruncationSignals(t *testing.T) {
	t.Parallel()

	var spec map[string]any
	if err := json.Unmarshal([]byte(OpenAPISpec()), &spec); err != nil {
		t.Fatalf("json.Unmarshal(OpenAPISpec()) error = %v, want nil", err)
	}
	paths := testutil.MustMapField(t, spec, "paths")
	get := testutil.MustMapField(t, testutil.MustMapField(t, paths, "/api/v0/status/hosted-readiness"), "get")
	coordinator := testutil.MustMapField(t, okResponseProperties(get), "coordinator")
	props := testutil.MustMapField(t, coordinator, "properties")
	for _, key := range []string{
		"collector_instances_truncated", "collector_backpressure_truncated", "source_pacing_truncated",
	} {
		field := testutil.MustMapField(t, props, key)
		if field["type"] != "boolean" || field["description"] == "" {
			t.Fatalf("%s = %#v, want a described boolean", key, field)
		}
	}
}
