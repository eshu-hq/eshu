// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package graphowner

import (
	"context"
	"reflect"
	"testing"
)

func TestIndirectExposureLockedWriterNilGateWritesThrough(t *testing.T) {
	t.Parallel()

	var gotEdges, gotNodes []map[string]any
	writeEdges := func(_ context.Context, rows []map[string]any, _, _, _ string) error {
		gotEdges = rows
		return nil
	}
	writeNodes := func(_ context.Context, rows []map[string]any, _, _, _ string) error {
		gotNodes = rows
		return nil
	}
	var retractEdgeCalls, retractNodeCalls int
	retractEdges := func(context.Context, []string, string, string) error {
		retractEdgeCalls++
		return nil
	}
	retractNodes := func(context.Context, []string, string, string) error {
		retractNodeCalls++
		return nil
	}

	rows := []map[string]any{{"uid": "a"}, {"uid": "b"}}
	w := NewIndirectExposureLockedWriter(nil, writeEdges, retractEdges, writeNodes, retractNodes)
	if err := w.WriteIndirectExposureEdges(context.Background(), rows, "scope-1", "gen-1", "reducer/indirect-exposure"); err != nil {
		t.Fatalf("WriteIndirectExposureEdges error = %v", err)
	}
	if err := w.WriteIndirectExposureNodes(context.Background(), rows, "scope-1", "gen-1", "reducer/indirect-exposure"); err != nil {
		t.Fatalf("WriteIndirectExposureNodes error = %v", err)
	}
	if !reflect.DeepEqual(gotEdges, rows) || !reflect.DeepEqual(gotNodes, rows) {
		t.Fatalf("nil gate altered forwarded rows: edges=%v nodes=%v", gotEdges, gotNodes)
	}
	if err := w.RetractIndirectExposureEdges(context.Background(), []string{"scope-1"}, "gen-1", "reducer/indirect-exposure"); err != nil {
		t.Fatalf("RetractIndirectExposureEdges error = %v", err)
	}
	if err := w.RetractIndirectExposureNodes(context.Background(), []string{"scope-1"}, "gen-1", "reducer/indirect-exposure"); err != nil {
		t.Fatalf("RetractIndirectExposureNodes error = %v", err)
	}
	if retractEdgeCalls != 1 || retractNodeCalls != 1 {
		t.Fatalf("retract calls = (%d, %d), want (1, 1)", retractEdgeCalls, retractNodeCalls)
	}
}
