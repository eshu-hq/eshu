// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package payloadusage

import (
	"errors"
	"path/filepath"
	"testing"
)

func TestResolveFactschemaPathsFailsClosed(t *testing.T) {
	t.Parallel()
	sentinel := errors.New("module unavailable")
	_, err := resolveFactschemaPaths(Paths{RepoRoot: t.TempDir()}, func(string) (string, error) {
		return "", sentinel
	})
	if !errors.Is(err, sentinel) {
		t.Fatalf("err = %v, want wrapped sentinel %v", err, sentinel)
	}
}

func TestResolveFactschemaPathsPopulatesUnsetFieldsAndSkipsWhenSet(t *testing.T) {
	t.Parallel()
	modDir := filepath.Join("/mod", "factschema@v0.2.0")
	got, err := resolveFactschemaPaths(Paths{
		RepoRoot:  "/repo",
		SchemaDir: "/override/schema",
	}, func(string) (string, error) {
		return modDir, nil
	})
	if err != nil {
		t.Fatalf("resolveFactschemaPaths() error = %v", err)
	}
	if got.SchemaDir != "/override/schema" {
		t.Fatalf("SchemaDir = %q, want preserved override", got.SchemaDir)
	}
	if want := filepath.Join(modDir, "aws", "v1"); got.AWSStructDir != want {
		t.Fatalf("AWSStructDir = %q, want %q", got.AWSStructDir, want)
	}

	full := Paths{RepoRoot: "/repo", SchemaDir: "/override/schema"}
	for _, b := range factschemaStructDirs(&full) {
		*b.dir = "/override/" + b.name
	}
	called := false
	got, err = resolveFactschemaPaths(full, func(string) (string, error) {
		called = true
		return "", errors.New("must not resolve when all dirs are explicit")
	})
	if err != nil {
		t.Fatalf("explicit paths error = %v", err)
	}
	if called {
		t.Fatal("resolver called even though SchemaDir and all *StructDir fields were set")
	}
	if got.AWSStructDir != "/override/aws" {
		t.Fatalf("AWSStructDir = %q, want /override/aws", got.AWSStructDir)
	}
}
