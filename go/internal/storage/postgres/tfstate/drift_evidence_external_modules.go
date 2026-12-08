// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

import (
	"context"
	"fmt"
	"path"
	"sort"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/content"
	"github.com/eshu-hq/eshu/go/internal/relationships/tfstatebackend"
)

// ExternalModuleCall preserves metadata for a non-repo-local Terraform
// module call (`external_registry`, `external_git`, `external_archive`, or
// `cross_repo_local`) discovered from `parsed_file_data.terraform_modules`
// facts for a sealed config commit so state resources with module-prefixed
// addresses (e.g. `module.app.aws_autoscaling_group.this`) can bridge to
// their owning `:TerraformModule` node via `APPLIED_FROM_MODULE` without
// guessing across ambiguous duplicate declarations.
type ExternalModuleCall struct {
	ModuleAddress  string
	ModuleSource   string
	Classification string
	OwningRepoID   string
	ModuleUID      string
	SourceFilePath string
	Ambiguous      bool
}

func (l PostgresDriftEvidenceLoader) loadModuleCallEntries(
	ctx context.Context,
	scopeID string,
	generationID string,
) ([]moduleCallEntry, error) {
	if l.DB == nil {
		return nil, fmt.Errorf("tfstate drift loader database is required")
	}
	rows, err := l.DB.QueryContext(ctx, listModuleCallsForCommitQuery, scopeID, generationID)
	if err != nil {
		return nil, fmt.Errorf("list config terraform_modules: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var entries []moduleCallEntry
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return nil, fmt.Errorf("scan config terraform_modules: %w", err)
		}
		decoded, err := decodeJSONArray(raw, "terraform_modules")
		if err != nil {
			return nil, err
		}
		entries = append(entries, moduleCallEntriesFromDecoded(decoded)...)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate config terraform_modules: %w", err)
	}
	return entries, nil
}

// LoadExternalModuleCalls reads `terraform_modules` facts for the committed
// config snapshot named by anchor and returns non-local external module call
// metadata keyed to each expanded Terraform module address.
func (l PostgresDriftEvidenceLoader) LoadExternalModuleCalls(
	ctx context.Context,
	anchor tfstatebackend.CommitAnchor,
) ([]ExternalModuleCall, error) {
	if strings.TrimSpace(anchor.ScopeID) == "" || strings.TrimSpace(anchor.CommitID) == "" {
		return nil, nil
	}
	if l.OverlaidConfig != nil {
		overlaid, err := l.OverlaidConfig(ctx, anchor.ScopeID, anchor.CommitID)
		if err != nil {
			return nil, err
		}
		if overlaid.hasModules {
			return extractExternalModuleCalls(ctx, anchor.RepoID, overlaid.moduleEntries)
		}
	}
	entries, err := l.loadModuleCallEntries(ctx, anchor.ScopeID, anchor.CommitID)
	if err != nil {
		return nil, err
	}
	return extractExternalModuleCalls(ctx, anchor.RepoID, entries)
}

func extractExternalModuleCalls(
	ctx context.Context,
	owningRepoID string,
	entries []moduleCallEntry,
) ([]ExternalModuleCall, error) {
	if len(entries) == 0 {
		return nil, nil
	}
	prefixes, _, err := buildModulePrefixMapFromEntries(ctx, entries, nopUnresolvedRecorder{})
	if err != nil {
		return nil, err
	}

	byAddr := make(map[string]ExternalModuleCall)
	repoID := strings.TrimSpace(owningRepoID)
	for _, entry := range entries {
		source := strings.TrimSpace(entry.source)
		if source == "" || strings.TrimSpace(entry.name) == "" {
			continue
		}
		callSiteDir := path.Dir(entry.path)
		if callSiteDir == "" {
			callSiteDir = "."
		}
		_, reason := classifyModuleSource(callSiteDir, source)
		if !isPreservedExternalModuleClassification(reason) {
			continue
		}

		callerPrefixes := prefixes[callSiteDir]
		if len(callerPrefixes) == 0 {
			callerPrefixes = []string{""}
		}
		moduleUID := resolveExternalModuleUID(repoID, entry)

		for _, prefix := range callerPrefixes {
			moduleAddr := "module." + strings.TrimSpace(entry.name)
			if prefix != "" {
				moduleAddr = prefix + "." + moduleAddr
			}
			next := ExternalModuleCall{
				ModuleAddress:  moduleAddr,
				ModuleSource:   source,
				Classification: reason,
				OwningRepoID:   repoID,
				ModuleUID:      moduleUID,
				SourceFilePath: strings.TrimSpace(entry.path),
			}
			prev, exists := byAddr[moduleAddr]
			if !exists {
				byAddr[moduleAddr] = next
				continue
			}
			if prev.Ambiguous || prev.ModuleUID != next.ModuleUID || prev.ModuleSource != next.ModuleSource {
				byAddr[moduleAddr] = ExternalModuleCall{
					ModuleAddress: moduleAddr,
					OwningRepoID:  repoID,
					Ambiguous:     true,
				}
			}
		}
	}

	out := make([]ExternalModuleCall, 0, len(byAddr))
	for _, call := range byAddr {
		out = append(out, call)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].ModuleAddress < out[j].ModuleAddress
	})
	return out, nil
}

func isPreservedExternalModuleClassification(reason string) bool {
	switch reason {
	case unresolvedReasonExternalRegistry,
		unresolvedReasonExternalGit,
		unresolvedReasonExternalArchive,
		unresolvedReasonCrossRepoLocal:
		return true
	default:
		return false
	}
}

func resolveExternalModuleUID(repoID string, entry moduleCallEntry) string {
	if uid := strings.TrimSpace(entry.uid); uid != "" {
		return uid
	}
	cleanPath := strings.TrimSpace(entry.path)
	cleanName := strings.TrimSpace(entry.name)
	if repoID == "" || cleanPath == "" || cleanName == "" || entry.lineNumber <= 0 {
		return ""
	}
	return content.CanonicalEntityID(repoID, cleanPath, "TerraformModule", cleanName, entry.lineNumber)
}

func coerceJSONInt(raw any) int {
	switch typed := raw.(type) {
	case int:
		return typed
	case int64:
		return int(typed)
	case float64:
		return int(typed)
	default:
		return 0
	}
}
