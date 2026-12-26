// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationships

import (
	"encoding/json"
	"log/slog"
	"path/filepath"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/parser/packer"

	"github.com/hashicorp/hcl/v2/hclparse"
	"github.com/hashicorp/hcl/v2/hclsyntax"
)

// PackerParseErrorStats counts malformed Packer templates skipped during
// relationship evidence discovery.
type PackerParseErrorStats struct {
	HCL  int
	JSON int
}

func isPackerArtifact(artifactType, filePath string, parsedFileData map[string]any, content string) bool {
	if artifactType == "packer" {
		return true
	}
	if len(parsedFileData) > 0 {
		if _, ok := parsedFileData["packer_metadata"].(map[string]any); ok {
			return true
		}
	}
	lower := strings.ToLower(filepath.ToSlash(filePath))
	if packer.IsHCLPath(lower) || strings.HasSuffix(lower, ".pkr.json") {
		return true
	}
	if strings.HasSuffix(lower, ".json") && strings.Contains(content, `"builders"`) {
		var doc map[string]any
		if err := json.Unmarshal([]byte(content), &doc); err != nil {
			// Route malformed Packer-like JSON into discoverPackerEvidence so
			// the decode error is counted and logged rather than silently dropped.
			return true
		}
		return packer.IsJSONDocument(filePath, doc)
	}
	return false
}

func discoverPackerEvidence(
	sourceRepoID, filePath, content string,
	parsedFileData map[string]any,
	matcher *catalogMatcher,
	seen map[evidenceKey]struct{},
	stats *DiscoveryStats,
) []EvidenceFact {
	meta := packerMetadataFromPayloadOrContent(filePath, content, parsedFileData, stats)
	if len(meta) == 0 {
		return nil
	}

	var evidence []EvidenceFact

	for _, pb := range packerMetadataMaps(meta["ansible_playbooks"]) {
		if playbookFile := strings.TrimSpace(stringValue(pb["playbook_file"])); playbookFile != "" {
			evidence = append(evidence, matchPackerAnsibleRef(sourceRepoID, filePath, "playbook_file", playbookFile, matcher, seen)...)
		}
		if playbookDir := strings.TrimSpace(stringValue(pb["playbook_dir"])); playbookDir != "" {
			evidence = append(evidence, matchPackerAnsibleRef(sourceRepoID, filePath, "playbook_dir", playbookDir, matcher, seen)...)
		}
		for _, rolePath := range packerMetadataStrings(pb["role_paths"]) {
			evidence = append(evidence, matchPackerAnsibleRef(sourceRepoID, filePath, "role_paths", rolePath, matcher, seen)...)
		}
	}

	for _, src := range packerMetadataMaps(meta["sources"]) {
		if sourceAMI := strings.TrimSpace(stringValue(src["source_ami"])); sourceAMI != "" {
			evidence = append(evidence, matchPackerBaseAMIRef(sourceRepoID, filePath, "source_ami", sourceAMI, matcher, seen)...)
		}
		if filterName := strings.TrimSpace(stringValue(src["source_ami_filter_name"])); filterName != "" {
			evidence = append(evidence, matchPackerBaseAMIRef(sourceRepoID, filePath, "source_ami_filter_name", filterName, matcher, seen)...)
		}
	}

	return evidence
}

func matchPackerAnsibleRef(
	sourceRepoID, filePath, key, rawRef string,
	matcher *catalogMatcher,
	seen map[evidenceKey]struct{},
) []EvidenceFact {
	normalized := strings.TrimSuffix(filepath.Base(strings.TrimSpace(rawRef)), filepath.Ext(strings.TrimSpace(rawRef)))
	return matchCatalog(
		sourceRepoID,
		rawRef,
		filePath,
		EvidenceKindPackerAnsiblePlaybook,
		RelDependsOn,
		DefaultConfidenceRegistry.ConfidenceFor(EvidenceKindPackerAnsiblePlaybook),
		"Packer Ansible provisioner references the target Ansible repository",
		"packer",
		matcher,
		seen,
		withFirstPartyRefDetails(
			map[string]any{
				"source_ref":     rawRef,
				"reference_key":  key,
				"reference_name": normalized,
			},
			"packer_ansible_playbook",
			normalized,
			rawRef,
			"",
			"",
			normalized,
		),
	)
}

func matchPackerBaseAMIRef(
	sourceRepoID, filePath, key, rawRef string,
	matcher *catalogMatcher,
	seen map[evidenceKey]struct{},
) []EvidenceFact {
	normalized := strings.TrimRight(strings.TrimSpace(rawRef), "*-_")
	candidate := normalized
	if candidate == "" {
		candidate = rawRef
	}
	return matchCatalog(
		sourceRepoID,
		candidate,
		filePath,
		EvidenceKindPackerBaseAMI,
		RelDependsOn,
		DefaultConfidenceRegistry.ConfidenceFor(EvidenceKindPackerBaseAMI),
		"Packer base AMI reference points at the target base AMI repository",
		"packer",
		matcher,
		seen,
		withFirstPartyRefDetails(
			map[string]any{
				"source_ref":     rawRef,
				"reference_key":  key,
				"reference_name": normalized,
			},
			"packer_base_ami",
			normalized,
			rawRef,
			"",
			"",
			normalized,
		),
	)
}

func packerMetadataFromPayloadOrContent(
	filePath, content string,
	parsedFileData map[string]any,
	stats *DiscoveryStats,
) map[string]any {
	if len(parsedFileData) > 0 {
		if meta, ok := parsedFileData["packer_metadata"].(map[string]any); ok && len(meta) > 0 {
			return meta
		}
	}
	if strings.TrimSpace(content) == "" {
		return nil
	}
	if packer.IsHCLPath(filePath) {
		p := hclparse.NewParser()
		file, diags := p.ParseHCL([]byte(content), filePath)
		if diags.HasErrors() || file == nil {
			if stats != nil {
				stats.PackerParseErrors.HCL++
			}
			slog.Warn("failed to parse packer hcl template during relationship discovery",
				slog.String("relative_path", filePath),
				slog.String("error", diags.Error()),
			)
			return nil
		}
		body, ok := file.Body.(*hclsyntax.Body)
		if !ok {
			return nil
		}
		return packer.ParseHCL(filePath, body, []byte(content)).Metadata
	}
	var doc map[string]any
	if err := json.Unmarshal([]byte(content), &doc); err != nil {
		if stats != nil {
			stats.PackerParseErrors.JSON++
		}
		slog.Warn("failed to parse packer json template during relationship discovery",
			slog.String("relative_path", filePath),
			slog.Any("error", err),
		)
		return nil
	}
	if !packer.IsJSONDocument(filePath, doc) {
		return nil
	}
	return packer.ParseJSON(filePath, doc, []byte(content)).Metadata
}

func packerMetadataMaps(raw any) []map[string]any {
	switch typed := raw.(type) {
	case []map[string]any:
		return typed
	case []any:
		out := make([]map[string]any, 0, len(typed))
		for _, item := range typed {
			if m, ok := item.(map[string]any); ok {
				out = append(out, m)
			}
		}
		return out
	default:
		return nil
	}
}

func packerMetadataStrings(raw any) []string {
	switch typed := raw.(type) {
	case []string:
		return typed
	case []any:
		out := make([]string, 0, len(typed))
		for _, item := range typed {
			if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
				out = append(out, strings.TrimSpace(s))
			}
		}
		return out
	default:
		return nil
	}
}
