// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pipeline

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/tools/internal/e2e/stack"
)

func TestBuildRuntimeEnvSetsRequiredKeys(t *testing.T) {
	workDir := t.TempDir()
	env := BuildRuntimeEnv(EnvOptions{
		Endpoints: stack.Endpoints{
			PostgresDSN:   "postgresql://eshu:pw@127.0.0.1:54321/eshu",
			Neo4jURI:      "bolt://127.0.0.1:57687",
			Neo4jUser:     "neo4j",
			Neo4jPassword: "pw",
			Neo4jDatabase: "neo4j",
		},
		WorkDir:         workDir,
		StagedRepoDir:   filepath.Join(workDir, "corpus"),
		GitCollectorBin: "/tmp/git-sat",
		APIKey:          "test-key",
	})

	want := map[string]string{
		"ESHU_GRAPH_BACKEND":                  "neo4j",
		"ESHU_POSTGRES_DSN":                   "postgresql://eshu:pw@127.0.0.1:54321/eshu",
		"NEO4J_URI":                           "bolt://127.0.0.1:57687",
		"ESHU_GITHUB_ORG":                     "acme",
		"ESHU_QUERY_PROFILE":                  "production",
		"ESHU_API_READ_DSN":                   "postgresql://eshu:pw@127.0.0.1:54321/eshu",
		"ESHU_API_KEY":                        "test-key",
		"ESHU_COLLECTOR_GIT_SATELLITE_BINARY": "/tmp/git-sat",
		"GIT_TRACE2_EVENT":                    "0",
	}
	for k, v := range want {
		if env[k] != v {
			t.Errorf("env[%q] = %q, want %q", k, env[k], v)
		}
	}
}

func TestResolveBinariesExplicitOverridesAndFailClosed(t *testing.T) {
	tmp := t.TempDir()
	makeExec := func(name string) string {
		p := filepath.Join(tmp, name)
		if err := os.WriteFile(p, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
			t.Fatalf("create fake binary %s: %v", name, err)
		}
		return p
	}

	bins, err := ResolveBinaries(context.Background(), BinaryOptions{
		RepoRoot:        tmp,
		WorkDir:         filepath.Join(tmp, "work"),
		BootstrapBin:    makeExec("bootstrap"),
		IngesterBin:     makeExec("ingester"),
		ReducerBin:      makeExec("reducer"),
		GitCollectorBin: makeExec("git-sat"),
		APIBin:          makeExec("api"),
		MCPBin:          makeExec("mcp"),
		CLIBin:          makeExec("cli"),
	})
	if err != nil {
		t.Fatalf("ResolveBinaries failed: %v", err)
	}
	if bins.API == "" || bins.MCP == "" || bins.CLI == "" || bins.GitCollector == "" {
		t.Fatalf("expected all resolved binaries, got %+v", bins)
	}

	// Negative: non-executable override fails closed.
	nonExec := filepath.Join(tmp, "not-executable")
	if err := os.WriteFile(nonExec, []byte("plain"), 0o644); err != nil {
		t.Fatalf("write non-exec: %v", err)
	}
	if _, err := ResolveBinaries(context.Background(), BinaryOptions{
		RepoRoot:     tmp,
		WorkDir:      filepath.Join(tmp, "work2"),
		BootstrapBin: nonExec,
	}); err == nil {
		t.Fatal("expected non-executable binary override to fail closed")
	}
}

func TestDumpLogsTailsLogFiles(t *testing.T) {
	logDir := t.TempDir()
	content := strings.Join([]string{"line1", "line2", "line3", "line4"}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(logDir, "api.log"), []byte(content), 0o644); err != nil {
		t.Fatalf("write log: %v", err)
	}

	sess := &Session{LogDir: logDir}
	var buf bytes.Buffer
	sess.DumpLogs(&buf, 2)
	got := buf.String()
	if strings.Contains(got, "line1") || !strings.Contains(got, "line3") || !strings.Contains(got, "line4") {
		t.Fatalf("unexpected log tail output:\n%s", got)
	}
}

func TestDefaultSatelliteRefsArePinnedSHAs(t *testing.T) {
	refs := map[string]string{
		"DefaultGitCollectorRef": DefaultGitCollectorRef,
		"DefaultAPIRef":          DefaultAPIRef,
		"DefaultMCPRef":          DefaultMCPRef,
		"DefaultCLIRef":          DefaultCLIRef,
	}
	for name, ref := range refs {
		if len(ref) != 40 {
			t.Errorf("%s = %q (len %d), want 40-char commit SHA", name, ref, len(ref))
			continue
		}
		for i := 0; i < len(ref); i++ {
			c := ref[i]
			if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
				t.Errorf("%s = %q contains non-hex char %q", name, ref, c)
				break
			}
		}
	}
}

func TestReadFirstSQLFenceAndEmbeddedReadGrants(t *testing.T) {
	if !strings.Contains(embeddedReadRoleSQL, `TO "eshu_api_read"`) {
		t.Fatal("embeddedReadRoleSQL missing eshu_api_read grants")
	}
	docPath := filepath.Join(t.TempDir(), "postgres-roles.md")
	doc := "# Roles\n\n```sql\nGRANT USAGE ON SCHEMA \"public\" TO \"eshu_api_read\";\n```\n\n```sql\nGRANT INSERT ON TABLE \"public\".\"x\" TO \"other\";\n```\n"
	if err := os.WriteFile(docPath, []byte(doc), 0o644); err != nil {
		t.Fatalf("write roles doc: %v", err)
	}
	got, ok := readFirstSQLFence(docPath)
	if !ok {
		t.Fatal("expected first SQL fence to be extracted")
	}
	if !strings.Contains(got, `eshu_api_read`) || strings.Contains(got, "GRANT INSERT") {
		t.Fatalf("unexpected extracted SQL fence: %q", got)
	}
}

func TestDefaultGitCollectorImageIsDigestPinned(t *testing.T) {
	if !strings.HasPrefix(DefaultGitCollectorImage, "ghcr.io/eshu-hq/eshu-collector-git:v0.3.7@sha256:") {
		t.Fatalf("DefaultGitCollectorImage = %q, want v0.3.7 digest-pinned image", DefaultGitCollectorImage)
	}
	digest := strings.TrimPrefix(DefaultGitCollectorImage, "ghcr.io/eshu-hq/eshu-collector-git:v0.3.7@sha256:")
	if len(digest) != 64 {
		t.Fatalf("DefaultGitCollectorImage digest length = %d, want 64 hex chars", len(digest))
	}
}
