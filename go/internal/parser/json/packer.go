// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package json

import (
	packercontract "github.com/eshu-hq/eshu-sdk/parsercontract/packer"
	"github.com/eshu-hq/eshu/go/internal/parser/packer"
	"github.com/eshu-hq/eshu/go/internal/parser/shared"
)

func applyPackerJSONDocument(payload map[string]any, path string, object map[string]any, source, original []byte) bool {
	if !packercontract.IsJSONDocument(path, object) {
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
	if packer.IsRuntimeJSONPath(path) {
		payload["iac_runtime_evidence"] = shared.NewRuntimeEvidence(original)
	}
}
