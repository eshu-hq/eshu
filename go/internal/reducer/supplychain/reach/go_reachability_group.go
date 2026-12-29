// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reach

import (
	"sort"
	"strings"

	packageidentity "github.com/eshu-hq/eshu/go/internal/contract/pkg/identity"
)

// GroupGoModuleEvidence executes supply-chain reducer logic in the reach package.
func GroupGoModuleEvidence(rows []GoModuleEvidenceRow) map[string][]GoModuleEvidenceRow {
	out := make(map[string][]GoModuleEvidenceRow, len(rows))
	for _, row := range rows {
		key := row.RepositoryID + "\x00" + packageidentity.LowerASCII(row.ModulePath)
		out[key] = append(out[key], row)
	}
	return out
}

func groupGoReachability(rows []GoReachabilityRow) map[string][]GoReachabilityRow {
	out := make(map[string][]GoReachabilityRow, len(rows))
	for _, row := range rows {
		key := row.repositoryID + "\x00" + row.osvID
		out[key] = append(out[key], row)
	}
	return out
}

// GoReachabilityRowsForModule executes supply-chain reducer logic in the reach package.
func GoReachabilityRowsForModule(rows []GoReachabilityRow, modulePath string) []GoReachabilityRow {
	modulePath = packageidentity.LowerASCII(strings.TrimSpace(modulePath))
	if modulePath == "" {
		return nil
	}
	out := make([]GoReachabilityRow, 0, len(rows))
	for _, row := range rows {
		if packageidentity.LowerASCII(strings.TrimSpace(row.DeepestModule)) != modulePath {
			continue
		}
		out = append(out, row)
	}
	return out
}

// GroupGoAdvisoryByModule executes supply-chain reducer logic in the reach package.
func GroupGoAdvisoryByModule(rows []GoAffectedPackageRow) map[string][]string {
	out := make(map[string][]string, len(rows))
	seen := make(map[string]struct{}, len(rows))
	for _, row := range rows {
		key := packageidentity.LowerASCII(row.ModulePath)
		dedupKey := key + "\x00" + row.OsvID
		if _, ok := seen[dedupKey]; ok {
			continue
		}
		seen[dedupKey] = struct{}{}
		out[key] = append(out[key], row.OsvID)
	}
	for key := range out {
		sort.Strings(out[key])
	}
	return out
}

func selectGoModuleEvidence(rows []GoModuleEvidenceRow) GoModuleEvidenceRow {
	if len(rows) == 1 {
		return rows[0]
	}
	sort.SliceStable(rows, func(i, j int) bool {
		if rows[i].replacementPath != rows[j].replacementPath {
			return rows[i].replacementPath != ""
		}
		if rows[i].indirect != rows[j].indirect {
			return !rows[i].indirect
		}
		if rows[i].lineNumber != rows[j].lineNumber {
			return rows[i].lineNumber < rows[j].lineNumber
		}
		return rows[i].factID < rows[j].factID
	})
	return rows[0]
}

func selectGoReachability(rows []GoReachabilityRow) GoReachabilityRow {
	sort.SliceStable(rows, func(i, j int) bool {
		pi := goReachabilityLevelPriority(rows[i].level)
		pj := goReachabilityLevelPriority(rows[j].level)
		if pi != pj {
			return pi < pj
		}
		if rows[i].deepestPackage != rows[j].deepestPackage {
			return rows[i].deepestPackage < rows[j].deepestPackage
		}
		return rows[i].factID < rows[j].factID
	})
	return rows[0]
}

// The raw-payload-any trace decoder decodeGoReachabilityTrace (and its
// decodeGoReachabilityFrames helper) was replaced by the typed contracts-seam
// equivalent goVulnerabilityCallFramesFromTyped in
// go_reachability_extract.go (Contract System v1
// vulnerability_intelligence migration); every trace read now goes through
// the typed vulnerability.go_call_reachability decode, so the raw-payload
// path has no caller left.
