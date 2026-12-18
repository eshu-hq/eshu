// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ownership

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	reducertfstatecloud "github.com/eshu-hq/eshu/go/internal/reducer/cloud/tfstate"
	"github.com/eshu-hq/eshu/go/internal/relationships/tfstatebackend"
)

// terraformStateResourceLabel is the synthetic Leg 1b anchor label for an ARN
// selector that Leg 1 did not anchor to a graph node but that an active
// terraform_state_resource fact claims. It is not a graph node label the
// anchor Cypher reads; it only keys the synthetic anchoredResource entries
// the fallback merges so the existing tier ladder, grant filter, and
// zero-oracle redaction apply unchanged.
const terraformStateResourceLabel = "TerraformStateResource"

// mergeTerraformStateFallback runs the Leg 1b Terraform-state ARN fallback
// (#12977): for every trimmed ARN selector Leg 1 left unanchored, it performs
// one bounded batched lookup against active terraform_state_resource facts via
// migration 180's ARN index, resolves each match's state backend to its owning
// config repository through the same tfstatebackend.Resolver the graph writer
// uses, and merges synthetic anchors plus tier-16 ownership claims into the
// batch maps so the standard resolution path decides them.
//
// A match whose state scope does not parse, whose backend has no unique owner
// (absent or ambiguous, mirroring the TRACKS_STATE edge rule), or whose owner
// a scoped caller is not granted contributes no claim; the anchor is still
// recorded so an unscoped caller sees no_repository_owner (the resource
// provably exists in state) instead of not_found, while a scoped caller still
// gets a clean not_found with zero existence oracle. Selectors that Leg 1
// anchored, non-ARN selectors, and unwired handlers (either lookup nil) skip
// the fallback entirely with zero extra reads.
func (h *Handler) mergeTerraformStateFallback(
	ctx context.Context,
	trimmedSelectors []string,
	anchoredBySel map[string][]anchoredResource,
	provenanceByResource map[string][]ownershipClaim,
	access querycontract.RepositoryAccessFilter,
) error {
	if h.TerraformStateARNs == nil || h.TerraformStateBackends == nil {
		return nil
	}
	unanchored := unanchoredARNSelectors(trimmedSelectors, anchoredBySel)
	if len(unanchored) == 0 {
		return nil
	}
	matches, err := h.TerraformStateARNs.LoadActiveTerraformStateMatchesByARN(ctx, "", "", unanchored)
	if err != nil {
		return fmt.Errorf("query terraform state matches by arn: %w", err)
	}
	byARN := make(map[string][]matchRef, len(matches))
	keys := make([]tfstatebackend.BackendLocatorKey, 0, len(matches))
	seenKey := make(map[tfstatebackend.BackendLocatorKey]struct{}, len(matches))
	for i := range matches {
		match := matches[i]
		arn := strings.TrimSpace(match.ARN)
		if arn == "" {
			continue
		}
		byARN[arn] = append(byARN[arn], matchRef{index: i})
		key, ok := parseTerraformStateScopeLocator(match.StateScopeID)
		if !ok {
			continue
		}
		if _, dup := seenKey[key]; !dup {
			seenKey[key] = struct{}{}
			keys = append(keys, key)
		}
	}
	resolutions := map[tfstatebackend.BackendLocatorKey]tfstatebackend.BackendCommitResolution{}
	if len(keys) > 0 {
		resolutions, err = h.TerraformStateBackends.ResolveConfigCommitsForBackends(ctx, keys)
		if err != nil {
			return fmt.Errorf("resolve terraform state backend owners: %w", err)
		}
	}
	for _, sel := range unanchored {
		// Order matches deterministically so the single per-ARN anchor below
		// always carries the same canonical match's metadata (address, type)
		// regardless of lookup order. The production ARN index already orders
		// by (arn, scope_id, address); sorting here keeps fakes and future
		// ports deterministic too.
		ordered := append([]matchRef(nil), byARN[sel]...)
		slices.SortFunc(ordered, func(a, b matchRef) int {
			ma, mb := matches[a.index], matches[b.index]
			if ma.StateScopeID != mb.StateScopeID {
				return strings.Compare(ma.StateScopeID, mb.StateScopeID)
			}
			return strings.Compare(ma.Address, mb.Address)
		})
		seenAnchor := make(map[string]struct{})
		for _, a := range anchoredBySel[sel] {
			seenAnchor[a.meta.Label+"\x00"+a.meta.UID] = struct{}{}
		}
		seenClaim := make(map[string]struct{})
		for _, ref := range ordered {
			match := matches[ref.index]
			anchor := tfstateFallbackAnchor(match)
			physKey := anchor.meta.Label + "\x00" + anchor.meta.UID
			if _, dup := seenAnchor[physKey]; !dup {
				seenAnchor[physKey] = struct{}{}
				anchoredBySel[sel] = append(anchoredBySel[sel], anchor)
			}
			key, ok := parseTerraformStateScopeLocator(match.StateScopeID)
			if !ok {
				continue
			}
			resolution, ok := resolutions[key]
			if !ok || resolution.Err != nil {
				continue
			}
			repoID := strings.TrimSpace(resolution.Anchor.RepoID)
			if repoID == "" {
				continue
			}
			// Scoped grant filter BEFORE ambiguity evaluation, mirroring
			// decodeProvenanceClaims: an ungranted owner contributes no
			// claim, so the selector stays indistinguishable from
			// non-existent for that caller.
			if access.Scoped() && !access.AllowsRepositoryID(repoID) {
				continue
			}
			claimKey := physKey + "\x00" + repoID
			if _, dup := seenClaim[claimKey]; dup {
				continue
			}
			seenClaim[claimKey] = struct{}{}
			provenanceByResource[physKey] = append(provenanceByResource[physKey], ownershipClaim{
				tierRank:     tierTerraformStateARN,
				matchBasis:   MatchBasisTerraformStateARN,
				confidence:   ConfidenceExact,
				repositoryID: repoID,
			})
		}
	}
	return nil
}

// matchRef is an index into the fallback's match slice, so grouping by ARN
// shares the match values instead of copying them.
type matchRef struct {
	index int
}

// unanchoredARNSelectors returns the deduplicated trimmed selectors that Leg 1
// left without an anchor and that look like ARNs, in first-seen input order.
// Only these consult the ARN index; graph anchors and non-ARN selectors never
// trigger the fallback read.
func unanchoredARNSelectors(
	trimmedSelectors []string,
	anchoredBySel map[string][]anchoredResource,
) []string {
	var out []string
	seen := make(map[string]struct{}, len(trimmedSelectors))
	for _, sel := range trimmedSelectors {
		if len(anchoredBySel[sel]) > 0 || !strings.HasPrefix(sel, "arn:") {
			continue
		}
		if _, dup := seen[sel]; dup {
			continue
		}
		seen[sel] = struct{}{}
		out = append(out, sel)
	}
	return out
}

// tfstateFallbackAnchor builds the synthetic anchor for one active-state ARN
// match. The UID is keyed by the canonical ARN alone, so one ARN produces one
// physical anchor no matter how many state scopes claim it — matching
// :CloudResource semantics, where one ARN is one node. All state-backed repo
// claims for that ARN attach to that single physKey, so same-repo multi-state
// claims collapse to resolved and cross-repo ones surface as
// ambiguous_repository_ownership instead of tripping the #12980
// ambiguous_resource_selector guard on distinct synthetic UIDs. Retries and
// replays converge trivially because the UID carries no generation.
func tfstateFallbackAnchor(match reducertfstatecloud.ActiveStateARNMatch) anchoredResource {
	arn := strings.TrimSpace(match.ARN)
	accountID, region := splitARNAccountRegion(arn)
	return anchoredResource{
		meta: ResourceMetadata{
			UID:          "terraform-state-arn:" + arn,
			Label:        terraformStateResourceLabel,
			ResourceType: strings.TrimSpace(match.ResourceType),
			Name:         strings.TrimSpace(match.Address),
			ARN:          arn,
			AccountID:    accountID,
			Region:       region,
		},
	}
}

// splitARNAccountRegion extracts the (account_id, region) segments from an
// arn:<partition>:<service>:<region>:<account>:... selector. A malformed ARN
// yields blanks rather than an error: the anchor still carries the full ARN,
// and region/account are display metadata only.
func splitARNAccountRegion(arn string) (accountID, region string) {
	parts := strings.Split(arn, ":")
	if len(parts) < 6 || parts[0] != "arn" {
		return "", ""
	}
	return strings.TrimSpace(parts[4]), strings.TrimSpace(parts[3])
}

// parseTerraformStateScopeLocator extracts the (backend_kind, locator_hash)
// backend key from a canonical state_snapshot:<backend>:<hash> scope id,
// mirroring parseStateSnapshotScopeLocator in
// internal/storage/postgres/aws/cloud. Anything else fails closed: the match
// contributes no ownership claim rather than resolving through a misparsed
// backend key.
func parseTerraformStateScopeLocator(scopeID string) (tfstatebackend.BackendLocatorKey, bool) {
	rest, ok := strings.CutPrefix(strings.TrimSpace(scopeID), "state_snapshot:")
	if !ok {
		return tfstatebackend.BackendLocatorKey{}, false
	}
	kind, hash, ok := strings.Cut(rest, ":")
	if !ok || strings.TrimSpace(kind) == "" || strings.TrimSpace(hash) == "" || strings.Contains(hash, ":") {
		return tfstatebackend.BackendLocatorKey{}, false
	}
	return tfstatebackend.BackendLocatorKey{
		BackendKind: strings.TrimSpace(kind),
		LocatorHash: strings.TrimSpace(hash),
	}, true
}
