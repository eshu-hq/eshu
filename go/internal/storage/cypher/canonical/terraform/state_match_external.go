// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package terraform

import (
	"context"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/correlation/drift/tfconfigstate"
)

const (
	// ResolutionMethodExternalModuleResource marks MATCHES_STATE edges linking a
	// module-prefixed TerraformStateResource to a uniquely resolved
	// TerraformResource inside an indexed external module repository.
	ResolutionMethodExternalModuleResource = "external_module_resource"
	// ResolutionMethodExternalModuleDeclaration marks MATCHES_STATE edges
	// linking a module-prefixed TerraformStateResource to the owning stack's
	// uniquely resolved external TerraformModule declaration (opaque registry
	// module or non-indexed git/archive module).
	ResolutionMethodExternalModuleDeclaration = "external_module_declaration"

	// ConfigMatchTargetResource anchors MATCHES_STATE on :TerraformResource.
	ConfigMatchTargetResource = "TerraformResource"
	// ConfigMatchTargetModule anchors MATCHES_STATE on :TerraformModule.
	ConfigMatchTargetModule = "TerraformModule"
)

// TerraformStateMatchesResourceByUIDEdgeCypher writes MATCHES_STATE from a
// uniquely resolved indexed cross-repo module TerraformResource (anchored by
// its unique uid constraint) to TerraformStateResource (anchored by uid).
const TerraformStateMatchesResourceByUIDEdgeCypher = `UNWIND $rows AS row
MATCH (c:TerraformResource {uid: row.target_uid})
MATCH (s:TerraformStateResource {uid: row.uid})
MERGE (c)-[e:MATCHES_STATE]->(s)
SET e.evidence_source = 'projector/tfstate',
    e.resolution_method = row.resolution_method,
    e.generation_id = row.generation_id`

// TerraformStateMatchesModuleEdgeCypher writes MATCHES_STATE from the owning
// stack's uniquely resolved external TerraformModule declaration (anchored by
// its unique uid constraint) to TerraformStateResource (anchored by uid).
const TerraformStateMatchesModuleEdgeCypher = `UNWIND $rows AS row
MATCH (c:TerraformModule {uid: row.target_uid})
MATCH (s:TerraformStateResource {uid: row.uid})
MERGE (c)-[e:MATCHES_STATE]->(s)
SET e.evidence_source = 'projector/tfstate',
    e.resolution_method = row.resolution_method,
    e.generation_id = row.generation_id`

// TerraformStateExternalModuleResourceCandidatesCypher locates candidate
// TerraformResource nodes inside repositories linked from the owning stack via
// (:Repository)-[:USES_MODULE]->(:Repository). Anchors on Repository.id (unique)
// and TerraformResource.name (tf_resource_name index) with no intervening WITH.
const TerraformStateExternalModuleResourceCandidatesCypher = `UNWIND $rows AS row
MATCH (owner:Repository {id: row.owning_repo_id})-[:USES_MODULE]->(mod_repo:Repository)
MATCH (c:TerraformResource {name: row.address, repo_id: mod_repo.id})
RETURN row.uid AS uid, c.uid AS target_uid, c.repo_id AS target_repo_id`

// TerraformStateExternalModuleDeclarationCandidatesCypher locates candidate
// config-declared TerraformModule nodes in OwningRepoID matching a state
// resource's module call name. Restricted to projector/canonical nodes so
// state-projected TerraformModule nodes are never matched.
const TerraformStateExternalModuleDeclarationCandidatesCypher = `UNWIND $rows AS row
MATCH (m:TerraformModule {repo_id: row.owning_repo_id, name: row.module_name})
WHERE m.evidence_source = 'projector/canonical'
RETURN row.uid AS uid, row.depth AS depth, row.module_name AS module_name, m.uid AS target_uid, m.source AS module_source, m.path AS module_path`

// TerraformStateExternalModuleMatchQuery identifies one external-module
// MATCHES_STATE fallback lookup when zero same-repo TerraformResource nodes
// matched a module-prefixed state resource.
type TerraformStateExternalModuleMatchQuery struct {
	UID           string
	OwningRepoID  string
	ModuleAddress string
	// ModuleNames lists candidate HCL module block labels ordered innermost to
	// outermost (index 0 is deepest).
	ModuleNames  []string
	ResourceName string
}

// TerraformStateExternalModuleMatchResult describes the resolved target for one
// external-module state resource.
type TerraformStateExternalModuleMatchResult struct {
	TargetKind       string
	TargetUID        string
	TargetRepoID     string
	TargetAddress    string
	ResolutionMethod string
	Ambiguous        bool
}

// TerraformStateExternalModuleMatchResolver optionally extends
// TerraformStateConfigMatchResolver to resolve external-module state resources
// to either a unique indexed external-module TerraformResource or the owning
// stack's unique external TerraformModule declaration.
type TerraformStateExternalModuleMatchResolver interface {
	TerraformStateConfigMatchResolver
	ResolveExternalModuleConfigMatches(
		ctx context.Context,
		queries []TerraformStateExternalModuleMatchQuery,
	) (map[string]TerraformStateExternalModuleMatchResult, error)
}

// ExternalModuleResourceCandidate is one raw row returned by
// TerraformStateExternalModuleResourceCandidatesCypher.
type ExternalModuleResourceCandidate struct {
	UID          string
	TargetUID    string
	TargetRepoID string
}

// ExternalModuleDeclarationCandidate is one raw row returned by
// TerraformStateExternalModuleDeclarationCandidatesCypher.
type ExternalModuleDeclarationCandidate struct {
	UID          string
	Depth        int
	ModuleName   string
	TargetUID    string
	ModuleSource string
	ModulePath   string
}

// ReduceExternalModuleMatchCandidates deterministically reduces raw cross-repo
// resource candidates and owning-repo module declaration candidates into one
// TerraformStateExternalModuleMatchResult per query UID.
//
// Resolution order (strictly fail-closed on any ambiguity):
//  1. Cross-repo indexed TerraformResource candidates (via USES_MODULE):
//     - 1 distinct target_uid -> ConfigMatchTargetResource / external_module_resource
//     - >1 distinct target_uid -> Ambiguous (never falls back to TerraformModule)
//  2. Owning stack external TerraformModule declarations (filtered through
//     isExternalSource so local-module deleted resources are never mislinked):
//     - Picks the innermost (lowest Depth) module_name with >=1 external match.
//     - 1 distinct target_uid -> ConfigMatchTargetModule / external_module_declaration
//     - >1 distinct target_uid -> Ambiguous
//  3. Otherwise absent (not placed in the returned map).
func ReduceExternalModuleMatchCandidates(
	queries []TerraformStateExternalModuleMatchQuery,
	resourceCandidates []ExternalModuleResourceCandidate,
	moduleCandidates []ExternalModuleDeclarationCandidate,
	isExternalSource func(filePath, source string) bool,
) map[string]TerraformStateExternalModuleMatchResult {
	queryByUID := make(map[string]TerraformStateExternalModuleMatchQuery, len(queries))
	for _, q := range queries {
		queryByUID[q.UID] = q
	}

	resByUID := map[string]map[string]ExternalModuleResourceCandidate{}
	for _, c := range resourceCandidates {
		if c.UID == "" || c.TargetUID == "" {
			continue
		}
		if resByUID[c.UID] == nil {
			resByUID[c.UID] = map[string]ExternalModuleResourceCandidate{}
		}
		resByUID[c.UID][c.TargetUID] = c
	}

	type depthBucket map[string]ExternalModuleDeclarationCandidate
	modByUID := map[string]map[int]depthBucket{}
	for _, c := range moduleCandidates {
		if c.UID == "" || c.TargetUID == "" {
			continue
		}
		if isExternalSource != nil && !isExternalSource(c.ModulePath, c.ModuleSource) {
			continue
		}
		if modByUID[c.UID] == nil {
			modByUID[c.UID] = map[int]depthBucket{}
		}
		if modByUID[c.UID][c.Depth] == nil {
			modByUID[c.UID][c.Depth] = depthBucket{}
		}
		modByUID[c.UID][c.Depth][c.TargetUID] = c
	}

	out := make(map[string]TerraformStateExternalModuleMatchResult, len(queries))
	for _, q := range queries {
		if cands := resByUID[q.UID]; len(cands) > 0 {
			if len(cands) > 1 {
				out[q.UID] = TerraformStateExternalModuleMatchResult{Ambiguous: true}
				continue
			}
			for _, only := range cands {
				out[q.UID] = TerraformStateExternalModuleMatchResult{
					TargetKind:       ConfigMatchTargetResource,
					TargetUID:        only.TargetUID,
					TargetRepoID:     only.TargetRepoID,
					TargetAddress:    q.ResourceName,
					ResolutionMethod: ResolutionMethodExternalModuleResource,
				}
			}
			continue
		}

		byDepth := modByUID[q.UID]
		if len(byDepth) == 0 {
			continue
		}
		minDepth := -1
		for d := range byDepth {
			if minDepth == -1 || d < minDepth {
				minDepth = d
			}
		}
		cands := byDepth[minDepth]
		if len(cands) > 1 {
			out[q.UID] = TerraformStateExternalModuleMatchResult{Ambiguous: true}
			continue
		}
		for _, only := range cands {
			out[q.UID] = TerraformStateExternalModuleMatchResult{
				TargetKind:       ConfigMatchTargetModule,
				TargetUID:        only.TargetUID,
				TargetRepoID:     q.OwningRepoID,
				TargetAddress:    only.ModuleName,
				ResolutionMethod: ResolutionMethodExternalModuleDeclaration,
			}
		}
	}
	return out
}

// ExtractModuleCallNames extracts unindexed HCL module call names from a
// Terraform state resource address, ordered innermost to outermost, together
// with the full unindexed module address (e.g. "module.platform.module.db").
// Returns ok=false for root resources (no module prefix) or malformed addresses.
func ExtractModuleCallNames(address string) (moduleNames []string, moduleAddress string, ok bool) {
	remaining := strings.TrimSpace(address)
	if remaining == "" {
		return nil, "", false
	}
	var forward []string
	for {
		rest, hasPrefix := strings.CutPrefix(remaining, "module.")
		if !hasPrefix {
			break
		}
		seg, after, splitOK := splitStateModuleSegment(rest)
		if !splitOK {
			return nil, "", false
		}
		unindexed, stripOK := tfconfigstate.StripTrailingIndexSuffix(seg)
		if !stripOK || unindexed == "" || strings.ContainsAny(unindexed, `[]".`) {
			return nil, "", false
		}
		forward = append(forward, unindexed)
		remaining = after
	}
	if len(forward) == 0 {
		return nil, "", false
	}
	if _, validResource := tfconfigstate.ResourceAddressKey(remaining); !validResource {
		return nil, "", false
	}
	reversed := make([]string, len(forward))
	for i := range forward {
		reversed[i] = forward[len(forward)-1-i]
	}
	return reversed, "module." + strings.Join(forward, ".module."), true
}

func splitStateModuleSegment(rest string) (segment string, after string, ok bool) {
	depth := 0
	inQuotes := false
	for i := 0; i < len(rest); i++ {
		switch rest[i] {
		case '"':
			inQuotes = !inQuotes
		case '[':
			if !inQuotes {
				if depth == 0 && i == 0 {
					return "", "", false
				}
				depth++
			}
		case ']':
			if !inQuotes {
				depth--
				if depth < 0 {
					return "", "", false
				}
			}
		case '.':
			if !inQuotes && depth == 0 {
				if i == 0 {
					return "", "", false
				}
				return rest[:i], rest[i+1:], true
			}
		}
	}
	return "", "", false
}
