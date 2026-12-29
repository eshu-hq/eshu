// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package payloadusage

import (
	"bytes"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
)

const factschemaModulePath = "github.com/eshu-hq/eshu-sdk/factschema"

// ResolveFactschemaDir resolves the local directory of the pinned
// github.com/eshu-hq/eshu-sdk/factschema module from <repoRoot>/go.
// It fails closed with a wrapped error if module resolution fails.
func ResolveFactschemaDir(repoRoot string) (string, error) {
	if strings.TrimSpace(repoRoot) == "" {
		repoRoot = "."
	}
	goDir := filepath.Join(repoRoot, "go")
	// #nosec G204 -- module path and go list arguments are fixed constants.
	cmd := exec.Command("go", "list", "-mod=readonly", "-m", "-f", "{{.Dir}}", factschemaModulePath)
	cmd.Dir = goDir
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("payloadusage: resolve %s from %s: %w: %s", factschemaModulePath, goDir, err, strings.TrimSpace(stderr.String()))
	}
	dir := strings.TrimSpace(stdout.String())
	if dir == "" {
		return "", fmt.Errorf("payloadusage: go list returned empty directory for %s in %s", factschemaModulePath, goDir)
	}
	return dir, nil
}

func resolveFactschemaPaths(resolved Paths, resolve func(string) (string, error)) (Paths, error) {
	needsFactschema := strings.TrimSpace(resolved.SchemaDir) == ""
	structDirs := factschemaStructDirs(&resolved)
	for _, family := range structDirs {
		if strings.TrimSpace(*family.dir) == "" {
			needsFactschema = true
			break
		}
	}
	if !needsFactschema {
		return resolved, nil
	}
	if resolve == nil {
		resolve = ResolveFactschemaDir
	}
	modDir, err := resolve(resolved.RepoRoot)
	if err != nil {
		return Paths{}, err
	}
	if strings.TrimSpace(resolved.SchemaDir) == "" {
		resolved.SchemaDir = filepath.Join(modDir, "schema")
	}
	for _, family := range structDirs {
		if strings.TrimSpace(*family.dir) == "" {
			*family.dir = filepath.Join(modDir, family.name, "v1")
		}
	}
	return resolved, nil
}
