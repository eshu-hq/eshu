// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ec2

import (
	"context"
	"strings"
	"testing"
)

// TestEC2InstanceNodeWriterStampsScopeIDWithoutClobbering pins that the EC2
// instance CloudResource upsert stamps the row's source scope_id with the same
// non-clobbering SET as the shared CloudResource writer (#12427), and fills a
// missing scope_id key with "" so no batch row reaches the backend without it.
func TestEC2InstanceNodeWriterStampsScopeIDWithoutClobbering(t *testing.T) {
	t.Parallel()

	executor := &recordingExecutor{}
	writer := NewEC2InstanceNodeWriter(executor, 0)
	rows := ec2InstanceNodeRows(2)
	rows[0]["scope_id"] = "aws:111122223333:us-east-1"

	if err := writer.WriteEC2InstanceNodes(context.Background(), rows, "reducer/ec2-instances"); err != nil {
		t.Fatalf("WriteEC2InstanceNodes returned error: %v", err)
	}
	if len(executor.calls) != 1 {
		t.Fatalf("len(calls) = %d, want 1", len(executor.calls))
	}
	stmt := executor.calls[0]
	const want = "r.scope_id = CASE WHEN coalesce(row.scope_id, '') = '' THEN r.scope_id ELSE row.scope_id END"
	if !strings.Contains(stmt.Cypher, want) {
		t.Fatalf("cypher missing non-clobbering scope_id SET %q:\n%s", want, stmt.Cypher)
	}
	got := stmt.Parameters["rows"].([]map[string]any)
	if got[0]["scope_id"] != "aws:111122223333:us-east-1" {
		t.Fatalf("row[0] scope_id = %#v, want the caller's scope", got[0]["scope_id"])
	}
	if v, ok := got[1]["scope_id"]; !ok || v != "" {
		t.Fatalf("row[1] scope_id = %#v (present=%v), want filled empty string", v, ok)
	}
}
