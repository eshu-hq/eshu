// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func initGoModRepo(t *testing.T, baseMod, headMod string) string {
	t.Helper()
	dir := t.TempDir()
	goDir := filepath.Join(dir, "go")
	if err := os.MkdirAll(goDir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(
			os.Environ(),
			"GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
		}
	}
	runGit("init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(goDir, "go.mod"), []byte(baseMod), 0o644); err != nil { //nolint:gosec // test fixture
		t.Fatalf("WriteFile base go.mod: %v", err)
	}
	runGit("add", "-A")
	runGit("commit", "-q", "-m", "base")
	runGit("checkout", "-q", "-b", "feature")
	if err := os.WriteFile(filepath.Join(goDir, "go.mod"), []byte(headMod), 0o644); err != nil { //nolint:gosec // test fixture
		t.Fatalf("WriteFile head go.mod: %v", err)
	}
	return dir
}

func writeSchemaFile(t *testing.T, modDir, name, contents string) {
	t.Helper()
	schemaDir := filepath.Join(modDir, "schema")
	if err := os.MkdirAll(schemaDir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := os.WriteFile(filepath.Join(schemaDir, name), []byte(contents), 0o644); err != nil { //nolint:gosec // test fixture
		t.Fatalf("WriteFile: %v", err)
	}
}

func TestRunBaseSchemaDirMode(t *testing.T) {
	t.Parallel()
	baseDir := t.TempDir()
	headDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(baseDir, "aws_resource.v1.schema.json"), []byte(baselineSchema), 0o644); err != nil { //nolint:gosec // test fixture
		t.Fatalf("WriteFile base: %v", err)
	}
	additive := strings.Replace(
		baselineSchema,
		`"name": {"type": "string"},`,
		`"name": {"type": "string"},"extra": {"type": "string"},`,
		1,
	)
	if err := os.WriteFile(filepath.Join(headDir, "aws_resource.v1.schema.json"), []byte(additive), 0o644); err != nil { //nolint:gosec // test fixture
		t.Fatalf("WriteFile head: %v", err)
	}

	var stdout, stderr bytes.Buffer
	if err := run([]string{"-base-schema-dir", baseDir, "-schema-dir", headDir}, &stdout, &stderr); err != nil {
		t.Fatalf("additive diff error = %v, want nil; stderr=%s", err, stderr.String())
	}

	if err := os.Remove(filepath.Join(headDir, "aws_resource.v1.schema.json")); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	stdout.Reset()
	stderr.Reset()
	if err := run([]string{"-base-schema-dir", baseDir, "-schema-dir", headDir}, &stdout, &stderr); err == nil {
		t.Fatal("removed schema diff error = nil, want failure")
	}
	if !strings.Contains(stderr.String(), string(ViolationRemovedSchema)) {
		t.Fatalf("stderr = %q, want %q", stderr.String(), ViolationRemovedSchema)
	}
}

func TestRunBaseSchemaDirRequiresSchemaDir(t *testing.T) {
	t.Parallel()
	var stdout, stderr bytes.Buffer
	err := run([]string{"-base-schema-dir", t.TempDir()}, &stdout, &stderr)
	if err == nil || !strings.Contains(err.Error(), "-schema-dir") {
		t.Fatalf("err = %v, want error mentioning -schema-dir", err)
	}
}

func TestRunPinUnchangedExitsZero(t *testing.T) {
	t.Parallel()
	mod := `module example.com/test

go 1.26.12

require github.com/eshu-hq/eshu-sdk/factschema v0.2.0
`
	dir := initGoModRepo(t, mod, mod)
	called := false
	dl := func(_, _, _ string) (string, error) {
		called = true
		return "", errors.New("should not download when pin is unchanged")
	}
	var stdout, stderr bytes.Buffer
	if err := runWithDownloader([]string{"-repo-root", dir, "-base-ref", "main"}, &stdout, &stderr, dl); err != nil {
		t.Fatalf("runWithDownloader() error = %v, want nil", err)
	}
	if called {
		t.Fatal("downloader was called even though base and head versions matched")
	}
	out := stdout.String()
	if !strings.Contains(out, "v0.2.0") || !strings.Contains(out, "0 diffs") {
		t.Fatalf("stdout = %q, want version v0.2.0 and '0 diffs'", out)
	}
}

func TestRunPinChangedPassAndBreakingFail(t *testing.T) {
	t.Parallel()
	baseMod := `module example.com/test

go 1.26.12

require github.com/eshu-hq/eshu-sdk/factschema v0.1.0
`
	headMod := `module example.com/test

go 1.26.12

require github.com/eshu-hq/eshu-sdk/factschema v0.2.0
`
	dir := initGoModRepo(t, baseMod, headMod)
	v1Dir := t.TempDir()
	v2PassDir := t.TempDir()
	v2BreakDir := t.TempDir()
	writeSchemaFile(t, v1Dir, "aws_resource.v1.schema.json", baselineSchema)
	writeSchemaFile(t, v2PassDir, "aws_resource.v1.schema.json", strings.Replace(
		baselineSchema,
		`"name": {"type": "string"},`,
		`"name": {"type": "string"},"extra": {"type": "string"},`,
		1,
	))
	writeSchemaFile(t, v2BreakDir, "aws_resource.v1.schema.json", strings.Replace(
		baselineSchema,
		`"resource_id": {"type": "string"},`,
		"",
		1,
	))

	var downloaded []string
	passDL := func(_, _, version string) (string, error) {
		downloaded = append(downloaded, version)
		if version == "v0.1.0" {
			return v1Dir, nil
		}
		return v2PassDir, nil
	}
	var stdout, stderr bytes.Buffer
	if err := runWithDownloader([]string{"-repo-root", dir, "-base-ref", "main"}, &stdout, &stderr, passDL); err != nil {
		t.Fatalf("compatible upgrade error = %v, want nil; stderr=%s", err, stderr.String())
	}
	if len(downloaded) != 2 || downloaded[0] != "v0.1.0" || downloaded[1] != "v0.2.0" {
		t.Fatalf("downloaded versions = %v, want [v0.1.0 v0.2.0]", downloaded)
	}

	breakDL := func(_, _, version string) (string, error) {
		if version == "v0.1.0" {
			return v1Dir, nil
		}
		return v2BreakDir, nil
	}
	stdout.Reset()
	stderr.Reset()
	if err := runWithDownloader([]string{"-repo-root", dir, "-base-ref", "main"}, &stdout, &stderr, breakDL); err == nil {
		t.Fatal("breaking upgrade error = nil, want failure")
	}
	if !strings.Contains(stderr.String(), "resource_id") || !strings.Contains(stderr.String(), string(ViolationRemovedRequiredField)) {
		t.Fatalf("stderr = %q, want resource_id and %q", stderr.String(), ViolationRemovedRequiredField)
	}
}

func TestRunPinRejectsReplaceDirective(t *testing.T) {
	t.Parallel()
	cleanMod := `module example.com/test

go 1.26.12

require github.com/eshu-hq/eshu-sdk/factschema v0.2.0
`
	replaceMod := `module example.com/test

go 1.26.12

require github.com/eshu-hq/eshu-sdk/factschema v0.2.0

replace github.com/eshu-hq/eshu-sdk/factschema => ../local/factschema
`
	for _, tc := range []struct {
		name string
		base string
		head string
	}{
		{name: "replace in head", base: cleanMod, head: replaceMod},
		{name: "replace in base", base: replaceMod, head: cleanMod},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := initGoModRepo(t, tc.base, tc.head)
			var stdout, stderr bytes.Buffer
			err := runWithDownloader([]string{"-repo-root", dir, "-base-ref", "main"}, &stdout, &stderr, nil)
			if err == nil || !strings.Contains(err.Error(), "replace") {
				t.Fatalf("err = %v, want replace rejection", err)
			}
		})
	}
}

func TestRunPinDownloadFailureFailsClosed(t *testing.T) {
	t.Parallel()
	baseMod := `module example.com/test

go 1.26.12

require github.com/eshu-hq/eshu-sdk/factschema v0.1.0
`
	headMod := `module example.com/test

go 1.26.12

require github.com/eshu-hq/eshu-sdk/factschema v0.2.0
`
	dir := initGoModRepo(t, baseMod, headMod)
	sentinel := errors.New("proxy down")
	dl := func(_, _, _ string) (string, error) {
		return "", sentinel
	}
	var stdout, stderr bytes.Buffer
	err := runWithDownloader([]string{"-repo-root", dir, "-base-ref", "main"}, &stdout, &stderr, dl)
	if !errors.Is(err, sentinel) {
		t.Fatalf("err = %v, want wrapped sentinel %v", err, sentinel)
	}
}
