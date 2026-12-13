// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"encoding/json"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/testutil"
	"github.com/eshu-hq/eshu/go/internal/status"
)

// TestOperatorControlPlaneToMapSignalsCollectorFamilyTruncation proves the
// flag reaches the wire only when the drift tail was cut.
func TestOperatorControlPlaneToMapSignalsCollectorFamilyTruncation(t *testing.T) {
	t.Parallel()

	if _, present := operatorControlPlaneToMap(status.OperatorControlPlane{}, false)["collector_families_truncated"]; present {
		t.Fatal("collector_families_truncated present without truncation")
	}
	got := operatorControlPlaneToMap(status.OperatorControlPlane{CollectorFamiliesTruncated: true}, false)
	if got["collector_families_truncated"] != true {
		t.Fatalf("collector_families_truncated = %v, want true", got["collector_families_truncated"])
	}
}

// TestOpenAPIDocumentsCollectorFamiliesTruncated proves the signal is a
// described boolean on the operator control plane response.
func TestOpenAPIDocumentsCollectorFamiliesTruncated(t *testing.T) {
	t.Parallel()

	var spec map[string]any
	if err := json.Unmarshal([]byte(OpenAPISpec()), &spec); err != nil {
		t.Fatalf("json.Unmarshal(OpenAPISpec()) error = %v, want nil", err)
	}
	paths := testutil.MustMapField(t, spec, "paths")
	get := testutil.MustMapField(t, testutil.MustMapField(t, paths, "/api/v0/status/operator-control-plane"), "get")
	field := testutil.MustMapField(t, okResponseProperties(get), "collector_families_truncated")
	if field["type"] != "boolean" || field["description"] == "" {
		t.Fatalf("collector_families_truncated = %#v, want a described boolean", field)
	}
}
