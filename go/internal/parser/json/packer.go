// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package json

import (
	"path/filepath"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/parser/packer"
	"github.com/eshu-hq/eshu/go/internal/parser/shared"
)

func applyPackerJSONDocument(payload map[string]any, path string, object map[string]any, source, original []byte) bool {
	if !packer.IsJSONDocument(path, object) {
		return false
	}
	result := packer.ParseJSON(path, object, source)
	result.RuntimeEvidence.BindOriginal(original)
	if len(result.Variables) > 0 {
		payload["variables"] = result.Variables
		shared.SortNamedBucket(payload, "variables")
	}
	payload["iac_runtime_evidence"] = result.RuntimeEvidence
	if len(result.Metadata) > 0 {
		payload["packer_metadata"] = result.Metadata
	}
	return true
}

func attachEmptyPackerRuntimeEvidenceIfNeeded(payload map[string]any, path string, original []byte) {
	if _, present := payload["iac_runtime_evidence"]; present {
		return
	}
	if isPackerRuntimeJSONPath(path) {
		payload["iac_runtime_evidence"] = shared.NewRuntimeEvidence(original)
	}
}

func isPackerRuntimeJSONPath(path string) bool {
	slashed := strings.ToLower(filepath.ToSlash(path))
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
	switch base {
	case "package.json", "package-lock.json", "composer.json", "composer.lock",
		"packages.lock.json", "pipfile.lock", "package.resolved", "global.json", ".fvmrc":
		return false
	}
	return !strings.HasPrefix(base, "tsconfig")
}
