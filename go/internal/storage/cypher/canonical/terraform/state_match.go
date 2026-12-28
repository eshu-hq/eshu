// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package terraform

import (
	"context"
	"log/slog"

	"github.com/eshu-hq/eshu/go/internal/contract/canonical"
	tfconfigstate "github.com/eshu-hq/eshu/go/internal/contract/model/tfaddr"
)

const (
	// ResolutionMethodExactAddress marks MATCHES_STATE edges whose state
	// resource address matches the config TerraformResource name verbatim.
	ResolutionMethodExactAddress = "exact_address"
	// ResolutionMethodResolvedModuleAddress marks MATCHES_STATE edges resolved
	// by stripping leading module prefixes and/or trailing count/for_each index
	// suffixes via tfconfigstate.ResourceAddressKey.
	ResolutionMethodResolvedModuleAddress = "resolved_module_address"
)

// TerraformStateOwnershipResolver resolves the config repository that owns a
// Terraform state backend, mirroring
// tfstatebackend.Resolver.ResolveConfigCommitForBackend's own selection rule
// (single distinct owning repo, ambiguous or absent ownership both resolve
// to "not found"). Defined here rather than importing
// internal/relationships/tfstatebackend directly so this package depends on
// a narrow port, not the resolver's full Postgres-backed implementation;
// every cmd/* canonical-writer wiring site (cmd/projector, cmd/ingester,
// cmd/bootstrap-index) adapts *tfstatebackend.Resolver to this interface.
type TerraformStateOwnershipResolver interface {
	// ResolveOwningRepoID returns the single config repo ID that owns the
	// given (backend_kind, locator_hash) pair this cycle, and the outcome
	// classifying why (#5623 P1 review, second finding). repoID is
	// non-empty ONLY when outcome is canonical.TerraformStateOwnershipResolved
	// -- never guesses, never a best-effort repo ID for any other outcome.
	// The outcome distinction is load-bearing, not cosmetic:
	// TerraformStateMatchesConfigEdgeRetractParts treats
	// TerraformStateOwnershipTransientFailure as "we don't know this cycle,
	// preserve any existing MATCHES_STATE edge" but treats
	// TerraformStateOwnershipNoOwner and TerraformStateOwnershipAmbiguousOwner
	// as authoritative answers that must retract an existing edge. Collapsing
	// any of these three into the others reintroduces the tenant-visibility
	// leak #5623 closed (through the wipe-everything door) or the accuracy
	// regression the P1 follow-up closed (through the preserve-too-much
	// door) -- see that function's own doc comment for the full history.
	ResolveOwningRepoID(ctx context.Context, backendKind, locatorHash string) (repoID string, outcome canonical.TerraformStateOwnershipOutcome)
}

// TerraformStateBackendOwnershipResolver optionally extends
// TerraformStateOwnershipResolver to return both the owning repository ID and
// the uniquely resolved canonical TerraformBackend node UID for TRACKS_STATE
// projection.
type TerraformStateBackendOwnershipResolver interface {
	TerraformStateOwnershipResolver
	ResolveOwningBackend(ctx context.Context, backendKind, locatorHash string) (repoID string, backendUID string, outcome canonical.TerraformStateOwnershipOutcome)
}

// TerraformStateConfigMatchQuery identifies one #5443 MATCHES_STATE
// candidate lookup: the (repo_id, name) pair a TerraformStateResource is
// trying to match against config-declared TerraformResource nodes.
type TerraformStateConfigMatchQuery struct {
	// UID is the requesting TerraformStateResource's uid, echoed back as the
	// key of TerraformStateConfigMatchResolver's result map.
	UID string
	// OwningRepoID is the resolved config repo (row.OwningRepoID) to search
	// within.
	OwningRepoID string
	// Address is the normalized config-side candidate name produced by
	// ResolveTerraformStateMatchTarget, matched against TerraformResource.name
	// by equality, mirroring TerraformStateMatchesConfigEdgeCypher's own anchor.
	Address string
}

// TerraformStateConfigMatchResolver counts, for a batch of (repo_id, name)
// candidate lookups, how many TerraformResource config nodes match each pair
// (#5443 P1 review finding). No uniqueness constraint backs (repo_id, name)
// -- tf_resource_unique is (name, path, line_number) -- so two Terraform
// roots in one monorepo can both declare the same address (e.g. two
// "aws_instance.web" resources under different environments), and the MERGE
// in TerraformStateMatchesConfigEdgeCypher would otherwise fan an
// edge out to every match. Defined here rather than importing a graph driver
// directly so this package depends on a narrow port, not a Bolt client;
// every cmd/* canonical-writer wiring site (cmd/projector, cmd/ingester,
// cmd/bootstrap-index) adapts a read session to this interface, running the
// count as a genuinely separate single-clause query (never a
// WITH/aggregate/WHERE chain fused into the same statement as the write --
// see docs/internal/the graph backend/query-pitfalls.md's "Multi-Clause Read
// Queries Silently Corrupt The Projection": that exact chained shape was
// probed against the graph backend backend while building this fix and
// silently dropped every row).
type TerraformStateConfigMatchResolver interface {
	// CountConfigMatchCandidates returns a map keyed by each query's UID to
	// the number of TerraformResource nodes matching its (OwningRepoID,
	// Address) pair. A UID absent from the result map on a nil error means
	// zero candidates matched (absent, never ambiguous). An error means the
	// whole batch could not be resolved this cycle; callers MUST treat every
	// queried row as ambiguous (fail closed) rather than risk writing a
	// wrong edge.
	CountConfigMatchCandidates(ctx context.Context, queries []TerraformStateConfigMatchQuery) (map[string]int, error)
}

// TerraformStateMatchesConfigEdgeCypher writes the MATCHES_STATE edge from a
// config-declared TerraformResource to the TerraformStateResource it matches
// (exact address or uniquely resolved normalized module/indexed address) and
// records the resolution_method provenance on the relationship. Both anchors are
// indexed: `s` on TerraformStateResource.uid (uid uniqueness constraint) and
// `c` on TerraformResource.name (tf_resource_name index, graph/schema_tables.go),
// filtered further by repo_id to stay within the owning repo.
const TerraformStateMatchesConfigEdgeCypher = `UNWIND $rows AS row
MATCH (c:TerraformResource {repo_id: row.owning_repo_id, name: row.address})
MATCH (s:TerraformStateResource {uid: row.uid})
MERGE (c)-[e:MATCHES_STATE]->(s)
SET e.evidence_source = 'projector/tfstate',
    e.resolution_method = row.resolution_method,
    e.generation_id = row.generation_id`

// ResolveTerraformStateMatchTarget normalizes a state resource address to its
// candidate TerraformResource name using tfconfigstate.ResourceAddressKey and
// reports the corresponding resolution_method ("exact_address" when unchanged,
// "resolved_module_address" when a module prefix or trailing index suffix was
// stripped). Malformed or non-resource addresses return ("", "", false) so
// callers fail closed.
func ResolveTerraformStateMatchTarget(address string) (targetAddress string, resolutionMethod string, ok bool) {
	if address == "" {
		return "", "", false
	}
	normalized, ok := tfconfigstate.ResourceAddressKey(address)
	if !ok {
		return "", "", false
	}
	if normalized == address {
		return normalized, ResolutionMethodExactAddress, true
	}
	return normalized, ResolutionMethodResolvedModuleAddress, true
}

// ResolveTerraformStateOwnership enriches rows with OwningRepoID,
// OwningBackendUID (when supported by the resolver), and OwnershipOutcome
// before the pure Cypher builders run. Memoized per distinct (backend_kind,
// locator_hash) pair within this batch -- one resolver call per distinct
// backend, not one per resource. A nil resolver or blank backend identity leaves
// OwningRepoID and OwningBackendUID empty and OwnershipOutcome at its zero
// value (canonical.TerraformStateOwnershipTransientFailure).
func ResolveTerraformStateOwnership(
	ctx context.Context,
	rows []canonical.TerraformStateResourceRow,
	resolver TerraformStateOwnershipResolver,
) []canonical.TerraformStateResourceRow {
	if resolver == nil || len(rows) == 0 {
		return rows
	}

	type ownerKey struct{ backendKind, locatorHash string }
	type ownerResult struct {
		repoID     string
		backendUID string
		outcome    canonical.TerraformStateOwnershipOutcome
	}
	backendResolver, hasBackendResolver := resolver.(TerraformStateBackendOwnershipResolver)
	memo := make(map[ownerKey]ownerResult, len(rows))
	out := make([]canonical.TerraformStateResourceRow, len(rows))
	for i, row := range rows {
		out[i] = row
		locatorHash := row.ScopeLocatorHash
		if locatorHash == "" {
			locatorHash = row.LocatorHash
		}
		if row.BackendKind == "" || locatorHash == "" {
			continue
		}
		key := ownerKey{row.BackendKind, locatorHash}
		result, cached := memo[key]
		if !cached {
			if hasBackendResolver {
				repoID, backendUID, outcome := backendResolver.ResolveOwningBackend(ctx, row.BackendKind, locatorHash)
				result = ownerResult{repoID: repoID, backendUID: backendUID, outcome: outcome}
			} else {
				repoID, outcome := resolver.ResolveOwningRepoID(ctx, row.BackendKind, locatorHash)
				result = ownerResult{repoID: repoID, outcome: outcome}
			}
			memo[key] = result
		}
		out[i].OwningRepoID = result.repoID
		out[i].OwningBackendUID = result.backendUID
		out[i].OwnershipOutcome = result.outcome
	}
	return out
}

// ResolveTerraformStateConfigMatchAmbiguity validates that each owned state
// resource's normalized address matches exactly one config TerraformResource
// node inside OwningRepoID. Rows with count > 1 or query failure are flagged
// ConfigMatchAmbiguous; rows with count == 0 or malformed addresses are flagged
// ConfigMatchNoCandidate. Both flags fail closed by excluding the row from
// MATCHES_STATE edge emission.
func ResolveTerraformStateConfigMatchAmbiguity(
	ctx context.Context,
	rows []canonical.TerraformStateResourceRow,
	resolver TerraformStateConfigMatchResolver,
) []canonical.TerraformStateResourceRow {
	if resolver == nil || len(rows) == 0 {
		return rows
	}

	out := make([]canonical.TerraformStateResourceRow, len(rows))
	copy(out, rows)

	queries := make([]TerraformStateConfigMatchQuery, 0, len(rows))
	queriedIndices := make([]int, 0, len(rows))
	dirty := false
	for i, row := range out {
		if row.OwningRepoID == "" || row.Address == "" {
			continue
		}
		targetAddress, _, ok := ResolveTerraformStateMatchTarget(row.Address)
		if !ok {
			out[i].ConfigMatchNoCandidate = true
			dirty = true
			continue
		}
		queries = append(queries, TerraformStateConfigMatchQuery{
			UID:          row.UID,
			OwningRepoID: row.OwningRepoID,
			Address:      targetAddress,
		})
		queriedIndices = append(queriedIndices, i)
	}
	if len(queries) == 0 {
		if dirty {
			return out
		}
		return rows
	}

	counts, err := resolver.CountConfigMatchCandidates(ctx, queries)
	if err != nil {
		slog.WarnContext(
			ctx, "terraform state config-match ambiguity resolution failed; flagging this batch's MATCHES_STATE candidates ambiguous (fail closed)",
			"error", err.Error(),
			"candidate_count", len(queries),
		)
		for _, idx := range queriedIndices {
			out[idx].ConfigMatchAmbiguous = true
		}
		return out
	}

	extResolver, hasExtResolver := resolver.(TerraformStateExternalModuleMatchResolver)
	var (
		extQueries []TerraformStateExternalModuleMatchQuery
		extIndices []int
	)
	for _, idx := range queriedIndices {
		count := counts[out[idx].UID]
		if count > 1 {
			out[idx].ConfigMatchAmbiguous = true
			continue
		}
		if count == 1 {
			continue
		}
		if hasExtResolver {
			moduleNames, moduleAddr, hasMod := ExtractModuleCallNames(out[idx].Address)
			targetAddress, _, addrOK := ResolveTerraformStateMatchTarget(out[idx].Address)
			if hasMod && addrOK {
				extQueries = append(extQueries, TerraformStateExternalModuleMatchQuery{
					UID:           out[idx].UID,
					OwningRepoID:  out[idx].OwningRepoID,
					BackendUID:    out[idx].OwningBackendUID,
					ModuleAddress: moduleAddr,
					ModuleNames:   moduleNames,
					ResourceName:  targetAddress,
				})
				extIndices = append(extIndices, idx)
				continue
			}
		}
		out[idx].ConfigMatchNoCandidate = true
	}
	if len(extQueries) == 0 {
		return out
	}

	extResults, err := extResolver.ResolveExternalModuleConfigMatches(ctx, extQueries)
	if err != nil {
		slog.WarnContext(
			ctx, "terraform state external-module config-match resolution failed; flagging candidates ambiguous (fail closed)",
			"error", err.Error(),
			"candidate_count", len(extQueries),
		)
		for _, idx := range extIndices {
			out[idx].ConfigMatchAmbiguous = true
		}
		return out
	}

	for _, idx := range extIndices {
		res, ok := extResults[out[idx].UID]
		if !ok {
			out[idx].ConfigMatchNoCandidate = true
			continue
		}
		if res.Ambiguous {
			out[idx].ConfigMatchAmbiguous = true
			continue
		}
		if res.TargetUID == "" || (res.TargetKind != ConfigMatchTargetResource && res.TargetKind != ConfigMatchTargetModule) {
			out[idx].ConfigMatchNoCandidate = true
			continue
		}
		out[idx].ConfigMatchTargetKind = res.TargetKind
		out[idx].ConfigMatchTargetUID = res.TargetUID
		out[idx].ConfigMatchResolutionMethod = res.ResolutionMethod
	}
	return out
}

// TerraformStateMatchesConfigEdgeParts builds the batched MATCHES_STATE edge
// writes for every resolved row whose normalized address uniquely matched a
// same-repo TerraformResource, an indexed cross-repo module TerraformResource,
// or the owning stack's external TerraformModule declaration. Fails closed on
// unresolved owners, malformed addresses, ambiguous matches, and absent matches.
func TerraformStateMatchesConfigEdgeParts(mat canonical.CanonicalMaterialization, batchSize int) []Part {
	sameRepoRows := make([]map[string]any, 0, len(mat.TerraformStateResources))
	uidResourceRows := make([]map[string]any, 0)
	moduleRows := make([]map[string]any, 0)

	for _, row := range mat.TerraformStateResources {
		if row.OwningRepoID == "" || row.Address == "" || row.ConfigMatchAmbiguous || row.ConfigMatchNoCandidate {
			continue
		}
		switch {
		case row.ConfigMatchTargetKind == ConfigMatchTargetModule && row.ConfigMatchTargetUID != "":
			method := row.ConfigMatchResolutionMethod
			if method == "" {
				method = ResolutionMethodExternalModuleDeclaration
			}
			moduleRows = append(moduleRows, map[string]any{
				"uid":               row.UID,
				"target_uid":        row.ConfigMatchTargetUID,
				"resolution_method": method,
				"generation_id":     mat.GenerationID,
			})
		case row.ConfigMatchTargetKind == ConfigMatchTargetResource && row.ConfigMatchTargetUID != "":
			method := row.ConfigMatchResolutionMethod
			if method == "" {
				method = ResolutionMethodExternalModuleResource
			}
			uidResourceRows = append(uidResourceRows, map[string]any{
				"uid":               row.UID,
				"target_uid":        row.ConfigMatchTargetUID,
				"resolution_method": method,
				"generation_id":     mat.GenerationID,
			})
		default:
			targetAddress, method, ok := ResolveTerraformStateMatchTarget(row.Address)
			if !ok {
				continue
			}
			if row.ConfigMatchResolutionMethod != "" {
				method = row.ConfigMatchResolutionMethod
			}
			sameRepoRows = append(sameRepoRows, map[string]any{
				"uid":               row.UID,
				"address":           targetAddress,
				"owning_repo_id":    row.OwningRepoID,
				"resolution_method": method,
				"generation_id":     mat.GenerationID,
			})
		}
	}

	var parts []Part
	if len(sameRepoRows) > 0 {
		parts = append(parts, BatchedParts(TerraformStateMatchesConfigEdgeCypher, sameRepoRows, batchSize, "MATCHES_STATE", mat)...)
	}
	if len(uidResourceRows) > 0 {
		parts = append(parts, BatchedParts(TerraformStateMatchesResourceByUIDEdgeCypher, uidResourceRows, batchSize, "MATCHES_STATE", mat)...)
	}
	if len(moduleRows) > 0 {
		parts = append(parts, BatchedParts(TerraformStateMatchesModuleEdgeCypher, moduleRows, batchSize, "MATCHES_STATE", mat)...)
	}
	return parts
}

// OwningRepoIDValue converts an empty OwningRepoID to a Cypher
// null (Go nil) instead of an empty string, so config_repo_id is genuinely
// absent -- distinguishable from an (impossible but defensive) empty-string
// repo ID -- for the operator-facing "why is this applied-only" read path
// this issue requires.
func OwningRepoIDValue(ownerRepoID string) any {
	if ownerRepoID == "" {
		return nil
	}
	return ownerRepoID
}
