// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package declaration

import (
	"strings"

	"github.com/eshu-hq/eshu/go/internal/parser/shared"
)

var allowedVMWorkloadRuntimes = map[string]struct{}{
	"ansible":    {},
	"dotnet":     {},
	"elixir":     {},
	"erlang":     {},
	"go":         {},
	"java":       {},
	"kubernetes": {},
	"node":       {},
	"packer":     {},
	"perl":       {},
	"php":        {},
	"python":     {},
	"ruby":       {},
	"rust":       {},
	"terraform":  {},
	"tomcat":     {},
}

// ExtractIACEvidence normalizes private parser values from Terraform,
// Terragrunt, Helm, Ansible, and Packer without retaining their configuration bodies.
func ExtractIACEvidence(e shared.RuntimeEvidence) Extraction {
	if e.ByteSize > MaxManifestBytesPerFile || e.State == "over_cap" {
		return Extraction{skip: Skip{Reason: SkipReasonByteCap, ByteSize: e.ByteSize, ByteCap: MaxManifestBytesPerFile}}
	}
	if e.State == "unavailable" {
		return Extraction{skip: Skip{Reason: SkipReasonManifestUnparseable, ByteSize: e.ByteSize}}
	}
	if e.State == "over_tokens" {
		return Extraction{skip: Skip{Reason: SkipReasonTokenCap, ByteSize: e.ByteSize, TokenCount: e.TokenCount}}
	}
	out := make([]declaration, 0, len(e.Values))
	rejected := e.Rejected
	for _, v := range e.Values {
		var (
			section      section
			isVMWorkload bool
		)
		switch v.SourceKind {
		case sourceKindTerraformRequired:
			section = sectionTerraformRequired
		case sourceKindTerragruntConstraint:
			section = sectionTerragruntConstraint
		case sourceKindHelmKubeVersion:
			section = sectionHelmKubeVersion
		case sourceKindAnsibleTaskRuntime:
			section = sectionAnsibleTaskRuntime
			isVMWorkload = true
		case sourceKindAnsibleVarRuntime:
			section = sectionAnsibleVarRuntime
			isVMWorkload = true
		case sourceKindPackerRuntime:
			section = sectionPackerRuntime
			isVMWorkload = true
		default:
			rejected++
			continue
		}
		if v.Line < 1 || !safeSpec(v.Value) {
			rejected++
			continue
		}
		runtime := v.Runtime
		var toolName *string
		if isVMWorkload {
			runtime, toolName = normalizeRuntime(v.Runtime)
			if _, ok := allowedVMWorkloadRuntimes[runtime]; !ok {
				rejected++
				continue
			}
		} else if runtime != "terraform" && runtime != "kubernetes" {
			rejected++
			continue
		}
		order := 0
		for _, prior := range out {
			if prior.line == v.Line && prior.runtime == runtime {
				order++
			}
		}
		d := declaration{line: v.Line, order: order, runtime: runtime, toolName: toolName, rawSpec: v.Value, section: section}
		if dist := strings.ToLower(strings.TrimSpace(v.Distribution)); dist != "" && safeSpec(dist) {
			d.distribution = &dist
		}
		out = append(out, d)
	}
	extraction := Extraction{declarations: detach(out)}
	if rejected > 0 {
		extraction.skip = Skip{Reason: SkipReasonValueRejected, ByteSize: e.ByteSize, Rejected: rejected}
	}
	return extraction
}

// UnavailableIACExtraction records a parser miss without claiming absence.
func UnavailableIACExtraction(byteSize int) Extraction {
	return ExtractIACEvidence(shared.RuntimeEvidence{State: "unavailable", ByteSize: byteSize})
}

// CappedIACExtraction records an over-cap file without retaining its body.
func CappedIACExtraction(byteSize int) Extraction {
	return ExtractIACEvidence(shared.RuntimeEvidence{State: "over_cap", ByteSize: byteSize})
}

// HasContentDetectedIACDeclarations reports whether extraction carries
// Ansible or Packer declarations identified by content inspection rather than
// fixed path rules.
func (e Extraction) HasContentDetectedIACDeclarations() bool {
	for _, d := range e.declarations {
		if d.section == sectionAnsibleTaskRuntime || d.section == sectionAnsibleVarRuntime || d.section == sectionPackerRuntime {
			return true
		}
	}
	return false
}

// IsAdmittedParsedIACPath reports whether a parsed IaC snapshot entry is
// admitted to emit runtime declarations, admitting non-vendored root playbooks
// and legacy Packer JSON templates outside packer/ while rejecting vendored
// paths and non-IaC files.
func IsAdmittedParsedIACPath(relativePath string, extraction Extraction) bool {
	if IsInDependencyDir(relativePath) {
		return false
	}
	if ClassifyPath(relativePath) == FileManifest {
		return true
	}
	if !extraction.HasContentDetectedIACDeclarations() {
		return false
	}
	lower := strings.ToLower(relativePath)
	return strings.HasSuffix(lower, ".yml") || strings.HasSuffix(lower, ".yaml") || strings.HasSuffix(lower, ".json")
}
