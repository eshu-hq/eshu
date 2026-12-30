// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

import (
	"context"
	"fmt"
	"path"
	"sort"
	"strings"

	tfstatecloud "github.com/eshu-hq/eshu/go/internal/contract/cloud/tfstate"
)

// hclRemoteStateLocator is the HCL-side locator for one remote-state address:
// locatorHash set when bucket and key are both literal, stateKey (with
// bucket/bucketExact) whenever the key is literal, stateKeyTemplate for an
// each.key/count.index key resolved per instance at enrichment. stackDir
// preserves cleanStackDir(filePath) so multi-environment repositories can
// narrow anchored declarations to the owning backend stack directory before
// falling back to live scope-context disambiguation.
type hclRemoteStateLocator struct {
	backendKind      string
	locatorHash      string
	stateKey         string
	stateKeyTemplate string
	bucket           string
	bucketExact      bool
	readerAccount    string
	readerEnv        string
	stackDir         string
	ambiguous        bool
}

type hclTargetKey struct {
	backendKind      string
	locatorHash      string
	stateKey         string
	stateKeyTemplate string
	bucket           string
	bucketExact      bool
	readerAccount    string
	readerEnv        string
}

func makeHCLTargetKey(c hclRemoteStateLocator) hclTargetKey {
	return hclTargetKey{
		backendKind:      strings.ToLower(strings.TrimSpace(c.backendKind)),
		locatorHash:      strings.TrimSpace(c.locatorHash),
		stateKey:         strings.TrimSpace(c.stateKey),
		stateKeyTemplate: strings.TrimSpace(c.stateKeyTemplate),
		bucket:           strings.TrimSpace(c.bucket),
		bucketExact:      c.bucketExact,
		readerAccount:    strings.ToLower(strings.TrimSpace(c.readerAccount)),
		readerEnv:        normalizeCorpusEnvironment(c.readerEnv),
	}
}

func cleanStackDir(filePath string) string {
	trimmed := strings.TrimSpace(strings.ReplaceAll(filePath, "\\", "/"))
	if trimmed == "" {
		return ""
	}
	dir := path.Clean(path.Dir(trimmed))
	switch dir {
	case "/", ".":
		return ""
	}
	return dir
}

func stackDirMatchesAnchor(candDir, anchorDir string) bool {
	if anchorDir == "" {
		return false
	}
	return candDir == anchorDir || strings.HasSuffix(candDir, "/"+anchorDir)
}

func narrowHCLCandidatesByStackDir(cands []hclRemoteStateLocator, anchorDir string) []hclRemoteStateLocator {
	if anchorDir == "" {
		return cands
	}
	var matched []hclRemoteStateLocator
	for _, c := range cands {
		if stackDirMatchesAnchor(c.stackDir, anchorDir) {
			matched = append(matched, c)
		}
	}
	if len(matched) == 0 {
		return cands
	}
	return matched
}

func (s CrossStackStore) ensureScopeContextsForMultiCandidateHCL(
	ctx context.Context,
	indices []int,
	locatorsByAddr map[string][]hclRemoteStateLocator,
	anchorDirByIdx map[int]string,
	scopeContexts map[string]stateSnapshotScopeContext,
	reads []tfstatecloud.RemoteStateReadEvidence,
) error {
	var missing []string
	seen := make(map[string]struct{})
	for _, idx := range indices {
		cands, ok := lookupHCLRemoteStateLocators(locatorsByAddr, reads[idx].Address)
		if !ok {
			continue
		}
		if len(narrowHCLCandidatesByStackDir(cands, anchorDirByIdx[idx])) <= 1 {
			continue
		}
		sc := strings.TrimSpace(reads[idx].StateScopeID)
		if sc == "" {
			continue
		}
		if _, cached := scopeContexts[sc]; cached {
			continue
		}
		if _, dup := seen[sc]; !dup {
			seen[sc] = struct{}{}
			missing = append(missing, sc)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	sort.Strings(missing)
	loaded, err := s.loadStateScopeContexts(ctx, missing)
	if err != nil {
		return fmt.Errorf("load reader state scope contexts for anchored HCL disambiguation: %w", err)
	}
	for sc, scCtx := range loaded {
		scopeContexts[sc] = scCtx
	}
	return nil
}

// selectHCLRemoteStateLocator resolves one unique HCL locator for an anchored
// remote-state address, narrowing first by exact anchor stack directory
// (CommitAnchor.BackendRelativePath) and then by live state-snapshot scope
// context (environment/account). Any disagreement or unresolved ambiguity
// fails closed by returning hclRemoteStateLocator{ambiguous: true}.
func selectHCLRemoteStateLocator(
	cands []hclRemoteStateLocator,
	anchorDir string,
	scCtx stateSnapshotScopeContext,
) hclRemoteStateLocator {
	if len(cands) == 1 {
		out := cands[0]
		out.backendKind = strings.ToLower(strings.TrimSpace(out.backendKind))
		return out
	}
	cands = narrowHCLCandidatesByStackDir(cands, anchorDir)
	if len(cands) == 1 {
		out := cands[0]
		out.backendKind = strings.ToLower(strings.TrimSpace(out.backendKind))
		return out
	}
	scEnv := normalizeCorpusEnvironment(scCtx.environment)
	filteredByEnv := false
	filteredByAcct := false
	seen := make(map[hclTargetKey]struct{}, 2)
	var chosen hclRemoteStateLocator
	for _, c := range cands {
		candEnv := normalizeCorpusEnvironment(c.readerEnv)
		if scEnv != "" && candEnv != "" && scEnv != candEnv {
			filteredByEnv = true
			continue
		}
		if scCtx.account != "" && c.readerAccount != "" && !strings.EqualFold(scCtx.account, c.readerAccount) {
			filteredByAcct = true
			continue
		}
		k := makeHCLTargetKey(c)
		if _, dup := seen[k]; dup {
			continue
		}
		seen[k] = struct{}{}
		if len(seen) > 1 {
			return hclRemoteStateLocator{ambiguous: true}
		}
		chosen = c
	}
	if len(seen) != 1 {
		return hclRemoteStateLocator{ambiguous: true}
	}
	if filteredByEnv && strings.TrimSpace(chosen.readerEnv) == "" {
		return hclRemoteStateLocator{ambiguous: true}
	}
	if filteredByAcct && strings.TrimSpace(chosen.readerAccount) == "" {
		return hclRemoteStateLocator{ambiguous: true}
	}
	chosen.backendKind = strings.ToLower(strings.TrimSpace(chosen.backendKind))
	return chosen
}
