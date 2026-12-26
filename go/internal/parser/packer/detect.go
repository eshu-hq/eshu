// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package packer

import (
	"path/filepath"
	"strings"

	packercontract "github.com/eshu-hq/eshu-sdk/parsercontract/packer"
)

// IsHCLPath reports whether path is a Packer HCL2 configuration or variable file.
func IsHCLPath(path string) bool {
	return packercontract.IsHCLPath(path)
}

// IsRuntimeJSONPath reports whether path is a Packer JSON template path
// eligible for IaC runtime evidence without colliding with package manifests,
// lockfiles, TypeScript configs, or Terraform variable JSON files.
func IsRuntimeJSONPath(path string) bool {
	slashed := strings.ToLower(filepath.ToSlash(strings.TrimSpace(path)))
	base := filepath.Base(slashed)
	if strings.HasSuffix(base, ".pkr.json") {
		return true
	}
	if !strings.HasSuffix(base, ".json") || strings.HasSuffix(base, ".tfvars.json") {
		return false
	}
	if !strings.HasPrefix(slashed, "packer/") && !strings.Contains(slashed, "/packer/") {
		return false
	}
	return !isExcludedJSONFilename(base)
}

// IsJSONDocument reports whether a decoded JSON object represents a Packer
// template without colliding with package manifests, lockfiles, TypeScript
// configs, or CloudFormation templates.
func IsJSONDocument(path string, document map[string]any) bool {
	return packercontract.IsJSONDocument(path, document)
}

func isExcludedJSONFilename(base string) bool {
	switch base {
	case "package.json", "package-lock.json", "composer.json", "composer.lock",
		"packages.lock.json", "pipfile.lock", "package.resolved", "global.json", ".fvmrc":
		return true
	}
	return strings.HasPrefix(base, "tsconfig") && strings.HasSuffix(base, ".json")
}
