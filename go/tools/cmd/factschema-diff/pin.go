// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"golang.org/x/mod/modfile"
)

const factschemaModulePath = "github.com/eshu-hq/eshu-sdk/factschema"

type moduleDownloadFunc func(repoRoot, modPath, version string) (string, error)

func runPinUpgradeDiff(opts options, baseRef string, stdout, stderr io.Writer, download moduleDownloadFunc) error {
	baseGoMod, ok, err := showAtRef(opts.repoRoot, baseRef, "go/go.mod")
	if err != nil {
		return fmt.Errorf("factschema-diff: read baseline go/go.mod at %s: %w", baseRef, err)
	}
	if !ok {
		return fmt.Errorf("factschema-diff: baseline go/go.mod does not exist at %s", baseRef)
	}

	headGoModPath := filepath.Join(opts.repoRoot, "go", "go.mod")
	headGoMod, err := os.ReadFile(headGoModPath) // #nosec G304 -- path is derived from operator/CI -repo-root flag.
	if err != nil {
		return fmt.Errorf("factschema-diff: read current %s: %w", headGoModPath, err)
	}

	baseVer, err := parsePinnedModuleVersion("baseline "+baseRef+":go/go.mod", baseGoMod, factschemaModulePath)
	if err != nil {
		return err
	}
	headVer, err := parsePinnedModuleVersion("current go/go.mod", headGoMod, factschemaModulePath)
	if err != nil {
		return err
	}

	if baseVer == headVer {
		_, _ = fmt.Fprintf(stdout, "factschema-diff: %s pinned at %s on both %s and HEAD (0 diffs)\n", factschemaModulePath, headVer, baseRef)
		return nil
	}

	if download == nil {
		download = downloadModuleDir
	}
	baseModDir, err := download(opts.repoRoot, factschemaModulePath, baseVer)
	if err != nil {
		return fmt.Errorf("factschema-diff: download baseline %s@%s: %w", factschemaModulePath, baseVer, err)
	}
	headModDir, err := download(opts.repoRoot, factschemaModulePath, headVer)
	if err != nil {
		return fmt.Errorf("factschema-diff: download current %s@%s: %w", factschemaModulePath, headVer, err)
	}

	baseSchemaDir := filepath.Join(baseModDir, "schema")
	headSchemaDir := filepath.Join(headModDir, "schema")
	label := fmt.Sprintf("%s@%s", factschemaModulePath, baseVer)
	_, _ = fmt.Fprintf(stdout, "factschema-diff: comparing %s@%s -> %s@%s\n", factschemaModulePath, baseVer, factschemaModulePath, headVer)
	return compareSchemaDirs(baseSchemaDir, headSchemaDir, label, stdout, stderr)
}

func parsePinnedModuleVersion(source string, data []byte, modPath string) (string, error) {
	parsed, err := modfile.Parse(source, data, nil)
	if err != nil {
		return "", fmt.Errorf("factschema-diff: parse %s: %w", source, err)
	}
	for _, rep := range parsed.Replace {
		if rep.Old.Path == modPath {
			return "", fmt.Errorf("factschema-diff: %s has forbidden replace directive for %s (fail closed: pin a published version without replace)", source, modPath)
		}
	}
	for _, req := range parsed.Require {
		if req.Mod.Path == modPath {
			if strings.TrimSpace(req.Mod.Version) == "" {
				return "", fmt.Errorf("factschema-diff: %s requires %s with an empty version", source, modPath)
			}
			return req.Mod.Version, nil
		}
	}
	return "", fmt.Errorf("factschema-diff: %s does not require %s", source, modPath)
}

func downloadModuleDir(repoRoot, modPath, version string) (string, error) {
	spec := modPath + "@" + version
	// #nosec G204 -- modPath is a package constant and version comes from modfile.Parse of go/go.mod.
	cmd := exec.Command("go", "mod", "download", "-json", spec)
	cmd.Dir = filepath.Join(repoRoot, "go")
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("go mod download -json %s: %w: %s", spec, err, strings.TrimSpace(stderr.String()))
	}
	var payload struct {
		Dir   string `json:"Dir"`
		Error string `json:"Error"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &payload); err != nil {
		return "", fmt.Errorf("decode go mod download -json %s: %w", spec, err)
	}
	if payload.Error != "" {
		return "", fmt.Errorf("go mod download -json %s: %s", spec, payload.Error)
	}
	if strings.TrimSpace(payload.Dir) == "" {
		return "", errors.New("go mod download returned empty module Dir for " + spec)
	}
	return payload.Dir, nil
}
