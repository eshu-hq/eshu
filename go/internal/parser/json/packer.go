// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package json

import (
	"github.com/eshu-hq/eshu/go/internal/parser/packer"
	"github.com/eshu-hq/eshu/go/internal/parser/shared"
)

func applyPackerJSONDocument(payload map[string]any, path string, object map[string]any, source []byte) bool {
	if !packer.IsJSONDocument(path, object) {
		return false
	}
	result := packer.ParseJSON(path, object, source)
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
