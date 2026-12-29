// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/testutil/reporoot"
)

func TestCLIReadSurfaceGoldensMatchCommandTree(t *testing.T) {
	lockCommandTree(t)

	raw, err := os.ReadFile(reporoot.Join(t, "testdata", "golden", "e2e-20repo-snapshot.json"))
	if err != nil {
		t.Fatalf("read golden snapshot: %v", err)
	}
	var snap struct {
		QueryShapes struct {
			CLI map[string]struct {
				Command []string `json:"command"`
			} `json:"cli"`
		} `json:"query_shapes"`
	}
	if err := json.Unmarshal(raw, &snap); err != nil {
		t.Fatalf("decode golden snapshot: %v", err)
	}

	// Retained core command stays verified against the golden CLI shape.
	retained := struct {
		snapshotKey string
		commandPath string
	}{
		snapshotKey: "eshu component inventory --json",
		commandPath: "component inventory",
	}
	shape, ok := snap.QueryShapes.CLI[retained.snapshotKey]
	if !ok {
		t.Fatalf("query_shapes.cli missing %s", retained.snapshotKey)
	}
	if !commandPathExists(retained.commandPath) {
		t.Fatalf("query_shapes.cli[%s] points at missing command path %s", retained.snapshotKey, retained.commandPath)
	}
	if err := commandArgvAccepted(shape.Command); err != nil {
		t.Fatalf("query_shapes.cli[%s] command %q is not runnable: %v", retained.snapshotKey, strings.Join(shape.Command, " "), err)
	}

	// Superseded user-facing read commands moved to eshu-hq/eshu-cli (#9671)
	// and must not remain registered in the core binary.
	for _, tc := range []struct {
		snapshotKey string
		commandPath string
	}{
		{snapshotKey: "eshu list", commandPath: "list"},
		{snapshotKey: "eshu index-status", commandPath: "index-status"},
		{snapshotKey: "eshu trace service --json", commandPath: "trace service"},
		{snapshotKey: "eshu playbooks list", commandPath: "playbooks list"},
		{snapshotKey: "eshu vuln-scan repo --json", commandPath: "vuln-scan repo"},
		{snapshotKey: "eshu hosted-onboard --json", commandPath: "hosted-onboard"},
	} {
		if _, ok := snap.QueryShapes.CLI[tc.snapshotKey]; !ok {
			t.Fatalf("query_shapes.cli missing %s", tc.snapshotKey)
		}
		if commandPathExists(tc.commandPath) {
			t.Fatalf("retired eshu-cli command path %q is still registered in core go/cmd/eshu-admin", tc.commandPath)
		}
	}
}

func commandPathExists(commandPath string) bool {
	tokens := strings.Fields(commandPath)
	if len(tokens) == 0 {
		return false
	}
	cmd, remaining, err := rootCmd.Find(tokens)
	return err == nil && cmd != nil && cmd != rootCmd && len(remaining) == 0
}

func commandArgvAccepted(argv []string) error {
	if len(argv) == 0 {
		return fmt.Errorf("empty argv")
	}
	cmd, remaining, err := rootCmd.Find(argv)
	if err != nil {
		return err
	}
	if cmd == nil || cmd == rootCmd {
		return fmt.Errorf("no concrete command resolved")
	}
	for _, token := range remaining {
		if !strings.HasPrefix(token, "--") {
			continue
		}
		name := strings.TrimPrefix(token, "--")
		if before, _, ok := strings.Cut(name, "="); ok {
			name = before
		}
		if cmd.Flag(name) == nil {
			return fmt.Errorf("unknown flag --%s on %s", name, cmd.CommandPath())
		}
	}
	return nil
}
