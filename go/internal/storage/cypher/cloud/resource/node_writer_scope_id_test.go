// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package resource

import (
	"context"
	"strings"
	"testing"
)

// cloudResourceScopeIDSet is the non-clobbering scope_id SET clause the
// canonical CloudResource upsert must carry (#12427): a row with a blank
// scope_id keeps the node's existing scope_id instead of erasing it.
const cloudResourceScopeIDSet = "r.scope_id = CASE WHEN coalesce(row.scope_id, '') = '' THEN r.scope_id ELSE row.scope_id END"

// TestCloudResourceNodeWriterStampsScopeIDWithoutClobbering pins that the
// canonical upsert stamps the row's source scope_id on the node, and that the
// SET keeps the node's prior scope_id when a replayed or partial row carries
// none, so the scoped topology grant can admit a CloudResource by scope.
func TestCloudResourceNodeWriterStampsScopeIDWithoutClobbering(t *testing.T) {
	t.Parallel()

	executor := &recordingExecutor{}
	writer := NewCloudResourceNodeWriter(executor, 0)
	rows := cloudResourceRows(2)
	rows[0]["scope_id"] = "aws:111122223333:us-east-1"
	delete(rows[1], "scope_id")

	if err := writer.WriteCloudResourceNodes(context.Background(), rows, "reducer/aws-resources"); err != nil {
		t.Fatalf("WriteCloudResourceNodes returned error: %v", err)
	}
	if len(executor.calls) != 1 {
		t.Fatalf("len(calls) = %d, want 1", len(executor.calls))
	}
	cypher := executor.calls[0].Cypher
	if !strings.Contains(cypher, cloudResourceScopeIDSet) {
		t.Fatalf("cypher missing non-clobbering scope_id SET %q:\n%s", cloudResourceScopeIDSet, cypher)
	}
	if strings.Contains(cypher, "r.scope_id = row.scope_id") {
		t.Fatalf("cypher must not overwrite scope_id unconditionally:\n%s", cypher)
	}
	got := executor.calls[0].Parameters["rows"].([]map[string]any)
	if got[0]["scope_id"] != "aws:111122223333:us-east-1" {
		t.Fatalf("row[0] scope_id = %#v, want the caller's scope", got[0]["scope_id"])
	}
	if v, ok := got[1]["scope_id"]; !ok || v != "" {
		t.Fatalf("row[1] scope_id = %#v (present=%v), want default-filled empty string", v, ok)
	}
}
