// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/tools/internal/e2e/corpus"
)

func repoRootForTest(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("failed to locate test source path")
	}
	// go/tools/cmd/eshu-e2e/main_test.go -> repo root is 4 levels up.
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", "..", "..", ".."))
}

func TestRunFailsClosedOnMissingSnapshot(t *testing.T) {
	var stdout, stderr bytes.Buffer
	err := run(context.Background(), []string{
		"-repo-root", repoRootForTest(t),
		"-snapshot", filepath.Join(t.TempDir(), "nonexistent.json"),
	}, &stdout, &stderr)
	if err == nil {
		t.Fatal("expected error for missing snapshot")
	}
	if !strings.Contains(err.Error(), "load snapshot") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestRunVerifyCorpusOnlyUpdateAndTamperFailClosed(t *testing.T) {
	repoRoot := repoRootForTest(t)
	tmp := t.TempDir()
	manifestPath := filepath.Join(tmp, "fixture-manifest.json")

	var stdout, stderr bytes.Buffer
	if err := run(context.Background(), []string{
		"-repo-root", repoRoot,
		"-manifest", manifestPath,
		"-update-manifest",
		"-verify-corpus-only",
	}, &stdout, &stderr); err != nil {
		t.Fatalf("update manifest failed: %v", err)
	}
	if !strings.Contains(stdout.String(), "corpus verified") {
		t.Fatalf("unexpected stdout: %s", stdout.String())
	}

	// Tamper with the manifest and confirm normal verification fails closed.
	m, err := corpus.LoadManifest(manifestPath)
	if err != nil {
		t.Fatalf("load manifest: %v", err)
	}
	m.SyntheticGCP.SHA256 = "deadbeef"
	if err := corpus.WriteManifest(manifestPath, m); err != nil {
		t.Fatalf("write tampered manifest: %v", err)
	}

	err = run(context.Background(), []string{
		"-repo-root", repoRoot,
		"-manifest", manifestPath,
		"-verify-corpus-only",
	}, &stdout, &stderr)
	if !errors.Is(err, corpus.ErrDigestMismatch) {
		t.Fatalf("expected ErrDigestMismatch, got: %v", err)
	}
}

func TestParseFlagsRejectsUpdateManifestWithoutVerifyCorpusOnly(t *testing.T) {
	var stderr bytes.Buffer
	if _, err := parseFlags([]string{"-update-manifest"}, &stderr); err == nil {
		t.Fatal("expected parseFlags to reject -update-manifest without -verify-corpus-only")
	}
}

func TestParseFlagsRequiresExternalDBMutationAckForNoDocker(t *testing.T) {
	var stderr bytes.Buffer
	if _, err := parseFlags([]string{"-no-docker", "-postgres-dsn", "postgres://x", "-neo4j-uri", "bolt://x"}, &stderr); err == nil {
		t.Fatal("expected parseFlags to reject -no-docker without -allow-external-db-mutation")
	}
	if _, err := parseFlags([]string{"-no-docker", "-allow-external-db-mutation", "-postgres-dsn", "postgres://x", "-neo4j-uri", "bolt://x"}, &stderr); err != nil {
		t.Fatalf("expected -no-docker with -allow-external-db-mutation to parse cleanly, got: %v", err)
	}
}
