// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"encoding/json"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/testutil"
	"github.com/eshu-hq/eshu/go/internal/status/tfstate"
)

// TestTerraformStateStatusToMapSignalsRecentWarningsTruncation proves the
// truncation flag reaches the wire only when the report dropped rows.
func TestTerraformStateStatusToMapSignalsRecentWarningsTruncation(t *testing.T) {
	t.Parallel()

	if _, present := terraformStateStatusToMap(tfstate.Report{})["recent_warnings_truncated"]; present {
		t.Fatal("recent_warnings_truncated present on an untruncated report")
	}
	got := terraformStateStatusToMap(tfstate.Report{RecentWarningsTruncated: true})
	if got["recent_warnings_truncated"] != true {
		t.Fatalf("recent_warnings_truncated = %v, want true", got["recent_warnings_truncated"])
	}
}

// TestOpenAPIDocumentsTerraformStateRecentWarningsTruncated proves the signal is
// declared as a described boolean on the terraform_state shape.
func TestOpenAPIDocumentsTerraformStateRecentWarningsTruncated(t *testing.T) {
	t.Parallel()

	var spec map[string]any
	if err := json.Unmarshal([]byte(OpenAPISpec()), &spec); err != nil {
		t.Fatalf("json.Unmarshal(OpenAPISpec()) error = %v, want nil", err)
	}
	paths := testutil.MustMapField(t, spec, "paths")
	get := testutil.MustMapField(t, testutil.MustMapField(t, paths, "/api/v0/index-status"), "get")
	props := testutil.MustMapField(t, testutil.MustMapField(t, okResponseProperties(get), "terraform_state"), "properties")
	field := testutil.MustMapField(t, props, "recent_warnings_truncated")
	if field["type"] != "boolean" || field["description"] == "" {
		t.Fatalf("recent_warnings_truncated = %#v, want a described boolean", field)
	}
}
