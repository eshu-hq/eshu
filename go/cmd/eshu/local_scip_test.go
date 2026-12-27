// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/localgraph"
	"github.com/spf13/cobra"
	"google.golang.org/protobuf/encoding/protowire"
)

func TestLocalIndexSCIPFlagDefaultAndDelegation(t *testing.T) {
	lockCommandTree(t)

	indexCmd, _, err := rootCmd.Find([]string{"local", "index"})
	if err != nil {
		t.Fatalf("Find(local index) error = %v", err)
	}
	f := indexCmd.Flags().Lookup("scip")
	if f == nil {
		t.Fatal("local index missing --scip flag")
	}
	if f.DefValue != "" {
		t.Errorf("local index --scip default = %q, want empty", f.DefValue)
	}

	origIndex := runLocalIndex
	t.Cleanup(func() {
		runLocalIndex = origIndex
		_ = indexCmd.Flags().Set("worktree", "")
		_ = indexCmd.Flags().Set("full", "false")
		_ = indexCmd.Flags().Set("json", "false")
		_ = indexCmd.Flags().Set("quiet", "false")
		_ = indexCmd.Flags().Set("scip", "")
		_ = indexCmd.Flags().Set("go-typecheck", "false")
	})

	var got localIndexOptions
	runLocalIndex = func(_ *cobra.Command, opts localIndexOptions) error {
		got = opts
		return nil
	}
	_ = indexCmd.Flags().Set("worktree", "/tmp/wt")
	_ = indexCmd.Flags().Set("scip", "/tmp/index.scip")
	if err := execLocalIndex(indexCmd, nil); err != nil {
		t.Fatalf("execLocalIndex(--scip) error = %v", err)
	}
	if got.SCIP != "/tmp/index.scip" {
		t.Errorf("delegated SCIP = %q, want /tmp/index.scip", got.SCIP)
	}
}

func TestDefaultRunLocalIndexWithSCIPJSONTextAndFailClosed(t *testing.T) {
	t.Setenv("ESHU_HOME", t.TempDir())

	repoDir := t.TempDir()
	src := "package demo\n\nfunc Run() {\n\tTarget()\n}\n\nfunc Target() {}\n"
	if err := os.WriteFile(filepath.Join(repoDir, "demo.go"), []byte(src), 0o600); err != nil {
		t.Fatalf("write demo.go: %v", err)
	}

	rawSCIP := encodeTestSCIPIndex("scip-go", "demo.go", []testSCIPOcc{
		{line0: 2, startChar: 0, endChar: 8, symbol: "scip-go gomod example.com/demo 0.1.0 demo/Run().", roles: 1},
		{line0: 3, startChar: 1, endChar: 7, symbol: "scip-go gomod example.com/demo 0.1.0 demo/Target().", roles: 0},
		{line0: 6, startChar: 0, endChar: 11, symbol: "scip-go gomod example.com/demo 0.1.0 demo/Target().", roles: 1},
	})
	scipPath := filepath.Join(t.TempDir(), "index.scip")
	if err := os.WriteFile(scipPath, rawSCIP, 0o600); err != nil {
		t.Fatalf("write index.scip: %v", err)
	}

	// JSON output includes scip stats.
	var jsonOut, errOut bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetOut(&jsonOut)
	cmd.SetErr(&errOut)
	if err := defaultRunLocalIndex(cmd, localIndexOptions{
		Worktree: repoDir,
		JSON:     true,
		SCIP:     scipPath,
	}); err != nil {
		t.Fatalf("defaultRunLocalIndex(--json --scip) error = %v", err)
	}
	var parsed struct {
		SCIP                  *localgraph.SCIPImportStats `json:"scip"`
		ParityProvenLanguages []string                    `json:"parity_proven_languages"`
	}
	if err := json.Unmarshal(jsonOut.Bytes(), &parsed); err != nil {
		t.Fatalf("unmarshal JSON output %q: %v", jsonOut.String(), err)
	}
	if parsed.SCIP == nil {
		t.Fatalf("JSON output missing scip object: %s", jsonOut.String())
	}
	if parsed.SCIP.CoveredFiles != 1 || parsed.SCIP.EdgesWritten != 1 {
		t.Errorf("unexpected scip stats in JSON: %+v", parsed.SCIP)
	}
	wantProven := localgraph.ParityProvenTreeSitterLanguages()
	if !slices.Equal(parsed.ParityProvenLanguages, wantProven) {
		t.Errorf("parity_proven_languages = %v, want %v", parsed.ParityProvenLanguages, wantProven)
	}

	// Text output includes scip summary.
	var textOut bytes.Buffer
	cmd.SetOut(&textOut)
	if err := defaultRunLocalIndex(cmd, localIndexOptions{
		Worktree: repoDir,
		SCIP:     scipPath,
	}); err != nil {
		t.Fatalf("defaultRunLocalIndex(text --scip) error = %v", err)
	}
	if !strings.Contains(textOut.String(), "scip_files=1") || !strings.Contains(textOut.String(), "scip_edges=1") {
		t.Errorf("text output missing scip stats: %q", textOut.String())
	}

	// Missing SCIP file fails closed.
	if err := defaultRunLocalIndex(cmd, localIndexOptions{
		Worktree: repoDir,
		SCIP:     filepath.Join(t.TempDir(), "missing.scip"),
	}); err == nil {
		t.Fatal("defaultRunLocalIndex with missing --scip succeeded, want error")
	}
}

type testSCIPOcc struct {
	line0     uint64
	startChar uint64
	endChar   uint64
	symbol    string
	roles     uint64
}

func encodeTestSCIPIndex(toolName, relPath string, occs []testSCIPOcc) []byte {
	var toolInfo []byte
	toolInfo = protowire.AppendTag(toolInfo, 1, protowire.BytesType)
	toolInfo = protowire.AppendString(toolInfo, toolName)
	var meta []byte
	meta = protowire.AppendTag(meta, 2, protowire.BytesType)
	meta = protowire.AppendBytes(meta, toolInfo)

	var doc []byte
	doc = protowire.AppendTag(doc, 1, protowire.BytesType)
	doc = protowire.AppendString(doc, relPath)
	for _, o := range occs {
		var slr []byte
		slr = protowire.AppendTag(slr, 1, protowire.VarintType)
		slr = protowire.AppendVarint(slr, o.line0)
		slr = protowire.AppendTag(slr, 2, protowire.VarintType)
		slr = protowire.AppendVarint(slr, o.startChar)
		slr = protowire.AppendTag(slr, 3, protowire.VarintType)
		slr = protowire.AppendVarint(slr, o.endChar)
		var occ []byte
		occ = protowire.AppendTag(occ, 8, protowire.BytesType)
		occ = protowire.AppendBytes(occ, slr)
		occ = protowire.AppendTag(occ, 2, protowire.BytesType)
		occ = protowire.AppendString(occ, o.symbol)
		if o.roles != 0 {
			occ = protowire.AppendTag(occ, 3, protowire.VarintType)
			occ = protowire.AppendVarint(occ, o.roles)
		}
		doc = protowire.AppendTag(doc, 2, protowire.BytesType)
		doc = protowire.AppendBytes(doc, occ)
	}

	var idx []byte
	idx = protowire.AppendTag(idx, 1, protowire.BytesType)
	idx = protowire.AppendBytes(idx, meta)
	idx = protowire.AppendTag(idx, 2, protowire.BytesType)
	idx = protowire.AppendBytes(idx, doc)
	return idx
}
