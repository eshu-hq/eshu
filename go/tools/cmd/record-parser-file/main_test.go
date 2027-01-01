// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestRunRequiresParserFlags(t *testing.T) {
	t.Parallel()

	stdout, err := os.CreateTemp(t.TempDir(), "stdout")
	if err != nil {
		t.Fatal(err)
	}
	stderr, err := os.CreateTemp(t.TempDir(), "stderr")
	if err != nil {
		t.Fatal(err)
	}
	if got := run(nil, stdout, stderr); got != 2 {
		t.Fatalf("run(nil) = %d, want 2", got)
	}
}

func TestReplaceRootRewritesParseRootPrefix(t *testing.T) {
	t.Parallel()

	if got := replaceRoot("/tmp/repo", "/tmp/repo"); got != repoRootPlaceholder {
		t.Fatalf("replaceRoot exact = %q, want %q", got, repoRootPlaceholder)
	}
	if got := replaceRoot("/tmp/repo/salt/master.yaml", "/tmp/repo"); got != repoRootPlaceholder+"/salt/master.yaml" {
		t.Fatalf("replaceRoot prefix = %q", got)
	}
	if got := replaceRoot("/tmp/other/file", "/tmp/repo"); got != "/tmp/other/file" {
		t.Fatalf("replaceRoot unrelated = %q", got)
	}
}

func TestTokenizeRepoRootRewritesNestedPayloadPaths(t *testing.T) {
	t.Parallel()

	payload := map[string]any{
		"repo_path": "/tmp/repo",
		"files": []any{
			map[string]any{"path": "/tmp/repo/main.tf"},
		},
	}
	tokenizeRepoRoot(payload, "/tmp/repo")
	if payload["repo_path"] != repoRootPlaceholder {
		t.Fatalf("repo_path = %v, want %s", payload["repo_path"], repoRootPlaceholder)
	}
	files := payload["files"].([]any)
	got := files[0].(map[string]any)["path"]
	if got != repoRootPlaceholder+"/main.tf" {
		t.Fatalf("nested path = %v", got)
	}
}

func TestCanonicalSHA256IsStable(t *testing.T) {
	t.Parallel()

	sum, err := canonicalSHA256(map[string]any{"b": 2, "a": 1})
	if err != nil {
		t.Fatal(err)
	}
	again, err := canonicalSHA256(map[string]any{"a": 1, "b": 2})
	if err != nil {
		t.Fatal(err)
	}
	if sum != again {
		t.Fatalf("canonicalSHA256 drifted: %s vs %s", sum, again)
	}
}

func TestRunWritesFixtureFromParserHelper(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "main.tf")
	if err := os.WriteFile(source, []byte("resource \"null_resource\" \"x\" {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	helper := filepath.Join(dir, "fake-parser")
	script := "#!/bin/sh\nprintf '%s\\n' '{\"lang\":\"hcl\",\"repo_path\":\"" + dir + "\",\"path\":\"" + dir + "/main.tf\"}'\n"
	if err := os.WriteFile(helper, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "fixture.json")
	code := run([]string{
		"-parser-bin", helper,
		"-path", "main.tf",
		"-source", source,
		"-out", out,
		"-parser-commit", "deadbeef",
	}, os.Stdout, os.Stderr)
	if code != 0 {
		t.Fatalf("run() = %d, want 0", code)
	}
	body, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(body, []byte(repoRootPlaceholder+"/main.tf")) {
		t.Fatalf("fixture did not tokenize repo root:\n%s", body)
	}
	var fixture recordedParserFixture
	if err := json.Unmarshal(body, &fixture); err != nil {
		t.Fatalf("decode fixture: %v", err)
	}
	if fixture.ParserCommit != "deadbeef" {
		t.Fatalf("parser_commit = %q, want deadbeef", fixture.ParserCommit)
	}
	wantSHA, err := canonicalSHA256(fixture.Payload)
	if err != nil {
		t.Fatal(err)
	}
	if fixture.PayloadSHA256 != wantSHA {
		t.Fatalf("payload_sha256 = %q, want %q", fixture.PayloadSHA256, wantSHA)
	}
}
