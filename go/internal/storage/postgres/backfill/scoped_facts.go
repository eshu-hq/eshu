// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package backfill

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/relationships"
)

// RelationshipFactLoadBudget bounds one anchor-scoped relationship fact load by
// the raw payload bytes it may decode. A zero value is unbounded. The budget is
// a per-call safety net, not shared state: concurrent passes each carry their
// own budget, so the bound never serializes workers (#9781). It exists so the
// load cannot silently grow with the corpus when the anchor filter regresses;
// exceeding it fails the pass loudly rather than OOM-killing the reducer.
type RelationshipFactLoadBudget struct {
	// MaxBytes is the maximum sum of raw payload column bytes the load may
	// scan before it returns ErrRelationshipFactLoadBudgetExceeded. Zero
	// means unbounded.
	MaxBytes int64
}

// RelationshipFactLoadStats reports what one anchor-scoped relationship fact
// load read: the number of fact rows and the sum of their raw payload bytes.
// Bytes counts the payload column as the driver delivered it, before JSON
// decoding (ScanFactEnvelopeWithPayloadSize), so it is the inbound figure the
// #9781 heap reading tracks without re-encoding decoded payloads.
type RelationshipFactLoadStats struct {
	Rows  int64
	Bytes int64
}

// ErrRelationshipFactLoadBudgetExceeded is returned by a budgeted anchor-scoped
// fact load when the cumulative raw payload bytes reach the budget. It is a
// fail-loud bound: callers must propagate it and fail the pass, never silently
// truncate the loaded set.
var ErrRelationshipFactLoadBudgetExceeded = errors.New(
	"anchor-scoped relationship fact load exceeded its inbound byte budget",
)

// anchorScopedRelationshipFactSelectBody is the shared SELECT body behind the
// anchor-scoped relationship fact reads. The unpaged corpus query and both
// keyset pages derive from it by appending their own tail, so the three
// statements cannot drift apart (issue #11460).
//
// Legacy LIKE ANY fallback over fact_records (WHERE fact_kind IN ('content',
// 'file', 'gcp_cloud_relationship')) verifying each matching fact's active
// generation through a direct ingestion_scopes PK join plus a single-row
// LATERAL probe on scope_generations_scope_latest_lookup_idx (issues #11830,
// #11986). Migrations 532i-532k (#12920) retired the 13 GB
// fact_records_anchor_payload_trgm_idx trigram GIN; normal anchor loads run
// through relationship_reference_candidate_keys v3 (scoped_facts_keyed.go),
// while this query remains strictly as the bounded fail-open fallback for
// pre-v3 rollout/revocation and oversized (> MaxCatalogReferenceTokenBytes)
// anchors.
const anchorScopedRelationshipFactSelectBody = `SELECT
    fact.fact_id,
    fact.scope_id,
    fact.generation_id,
    fact.fact_kind,
    fact.stable_fact_key,
    fact.schema_version,
    fact.collector_kind,
    fact.fencing_token,
    fact.source_confidence,
    fact.source_system,
    fact.source_fact_key,
    COALESCE(fact.source_uri, ''),
    COALESCE(fact.source_record_id, ''),
    fact.observed_at,
    fact.is_tombstone,
    fact.payload
FROM fact_records AS fact
JOIN ingestion_scopes AS scope
  ON scope.scope_id = fact.scope_id
JOIN LATERAL (
    SELECT generation.generation_id
    FROM scope_generations AS generation
    WHERE generation.scope_id = scope.scope_id
    ORDER BY generation.ingested_at DESC, generation.generation_id DESC
    LIMIT 1
) AS latest_gen ON TRUE
WHERE COALESCE(scope.active_generation_id, latest_gen.generation_id) = fact.generation_id
  AND fact.fact_kind IN ('content', 'file', 'gcp_cloud_relationship')
  AND fact.is_tombstone = FALSE
  AND lower(fact.payload::text) LIKE ANY($1)`

// ListOnboardedRepoScopedRelationshipFactRecordsQuery is the content-scoped
// sibling of listLatestRelationshipFactRecordsQuery. It preserves the
// latest-generation-per-scope selection and the content/file/gcp relationship
// fact_kind filter, but additionally narrows to facts whose lowercased payload
// text matches at least one onboarding anchor (a repository alias token or
// Terraform provider suffix, plus unconditional ArgoCD over-select markers).
//
// The predicate lower(fact.payload::text) LIKE ANY($1) is a provable superset of
// the facts the in-memory catalogMatcher would match against the same scoped
// catalog: content/file/gcp payloads store candidate strings verbatim, so every
// alias token a match requires is a substring of the lowercased payload. The
// ArgoCD ApplicationSet path synthesizes candidate tokens from cross-file
// template parameters and normalized path basenames that are not guaranteed to
// appear in the fact's own payload, so ArgoCD-shaped facts are over-selected by
// always-present marker anchors (see backfillRelationshipAnchorTerms).
//
// Unlike the full-corpus query, this one's row count scales with the onboarding
// delta's alias surface rather than the fleet size, so per-commit backfill no
// longer ships and iterates every repository's facts.
const ListOnboardedRepoScopedRelationshipFactRecordsQuery = anchorScopedRelationshipFactSelectBody + `
ORDER BY fact.observed_at ASC, fact.fact_id ASC
`

// ListOnboardedRepoScopedRelationshipFactRecordsFirstPageQuery is the first
// keyset page of the anchor-scoped load: the shipped corpus query with a
// bounded LIMIT. Later pages use the cursor variant below.
const ListOnboardedRepoScopedRelationshipFactRecordsFirstPageQuery = anchorScopedRelationshipFactSelectBody + `
ORDER BY fact.observed_at ASC, fact.fact_id ASC
LIMIT $2
`

// ListOnboardedRepoScopedRelationshipFactRecordsCursorPageQuery is the
// follow-on keyset page: the shipped corpus query narrowed to rows after the
// ($2, $3) cursor with a bounded LIMIT. It is a separate statement from the
// first page — not a folded NULL-guard OR — so the row comparison stays a
// plain indexable predicate under a generic plan (the #6154 lesson).
const ListOnboardedRepoScopedRelationshipFactRecordsCursorPageQuery = anchorScopedRelationshipFactSelectBody + `
AND ((fact.observed_at, fact.fact_id) > ($2, $3))
ORDER BY fact.observed_at ASC, fact.fact_id ASC
LIMIT $4
`

// backfillRelationshipAnchorTerms returns the lowercase payload anchors the
// per-commit relationship backfill loads facts for: the alias-derived anchors of
// the newly onboarded repositories' catalog entries
// (relationships.CatalogPayloadAnchors) unioned with the unconditional
// markers (relationships.UnconditionalPayloadMarkers).
//
// When the new repositories have no usable aliases the alias-derived set is empty
// and this returns nil. That is the intended short-circuit: with no alias anchor
// no content/file/gcp fact can resolve a new repo as a match target, so loading
// the ArgoCD-shaped facts would only ever discover edges whose target repo is not
// in the new-repo-scoped catalog, which DiscoverEvidence drops anyway. Returning
// nil lets the caller skip the fact load entirely instead of scanning ArgoCD
// facts that cannot contribute new evidence.
func backfillRelationshipAnchorTerms(newRepoCatalog []relationships.CatalogEntry) []string {
	anchors := relationships.CatalogPayloadAnchors(newRepoCatalog)
	if len(anchors) == 0 {
		return nil
	}
	return append(anchors, relationships.UnconditionalPayloadMarkers()...)
}

// LoadAnchorScopedRelationshipFacts runs the two-phase anchor-scoped fact load
// used by the per-commit backfill (issue #3570). The corpus-wide deferred
// backfill uses loadDeferredAnchorScopedRelationshipFacts instead (issue #3659),
// which adds the self-repo_id exclusion the deferred pass needs; this function
// is the onboarding-delta variant where a new repo's own facts are not yet in the
// corpus, so its repo_id cannot self-match. anchorCatalog is the catalog whose
// aliases seed the content-anchor predicate (the onboarding delta for the
// per-commit path). configResolveCatalog is the catalog the
// ArgoCD phase-two config-repo resolution matches against; callers pass the full
// refreshed catalog so an ApplicationSet's git-generator config repo is
// resolvable even when it is not in anchorCatalog.
//
// Phase one loads the latest-generation content/file/gcp_cloud_relationship facts
// whose payload matches an anchor (alias-derived anchors plus the unconditional
// ArgoCD markers). The predicate is a provable superset of the facts
// DiscoverEvidence could match against anchorCatalog, so no evidence is dropped
// relative to a full-corpus load against the same catalog. When anchorCatalog has
// no usable aliases the anchor set is empty and the load short-circuits to nil
// without issuing any query: with no anchor no fact can resolve a catalog target.
//
// Phase two reloads the .yaml/.yml/.json files of the config repositories any
// loaded ArgoCD ApplicationSet's git generator targets, the control repository
// included (#7778). Those files reference the deploy repo only through
// template parameters (team/service/path basename), so neither the alias
// anchors nor the ArgoCD markers select them; without them DiscoverEvidence's
// content index is incomplete and the synthesized deploy edge is dropped. The
// phase-two load is bounded to the resolved config repos, never the whole
// fleet, and is merged (de-duplicated by FactID) into the phase-one facts.
func LoadAnchorScopedRelationshipFacts(
	ctx context.Context,
	queryer db.Queryer,
	anchorCatalog []relationships.CatalogEntry,
	configResolveCatalog []relationships.CatalogEntry,
) ([]facts.Envelope, error) {
	envelopes, _, err := LoadAnchorScopedRelationshipFactsBudget(
		ctx, queryer, anchorCatalog, configResolveCatalog, RelationshipFactLoadBudget{},
	)
	return envelopes, err
}

// LoadAnchorScopedRelationshipFactsBudget is LoadAnchorScopedRelationshipFacts
// with an inbound byte budget: it fails with ErrRelationshipFactLoadBudgetExceeded
// as soon as the cumulative raw payload bytes of the phase-one anchor-scoped load
// exceed budget.MaxBytes, instead of accumulating an unbounded slice. It reports
// the rows and bytes it read so the caller can record the inbound metric even on
// a budget failure. The phase-two ArgoCD config-repo reload stays outside the
// budget: it is bounded to the resolved config repository ids, never the fleet.
func LoadAnchorScopedRelationshipFactsBudget(
	ctx context.Context,
	queryer db.Queryer,
	anchorCatalog []relationships.CatalogEntry,
	configResolveCatalog []relationships.CatalogEntry,
	budget RelationshipFactLoadBudget,
) ([]facts.Envelope, RelationshipFactLoadStats, error) {
	return LoadAnchorScopedRelationshipFactsBudgetPaged(
		ctx, queryer, anchorCatalog, configResolveCatalog, budget, backfillFactPageSize,
	)
}

// LoadAnchorScopedRelationshipFactsBudgetPaged is
// LoadAnchorScopedRelationshipFactsBudget with an explicit page size for
// multi-page live parity verification (#12019).
func LoadAnchorScopedRelationshipFactsBudgetPaged(
	ctx context.Context,
	queryer db.Queryer,
	anchorCatalog []relationships.CatalogEntry,
	configResolveCatalog []relationships.CatalogEntry,
	budget RelationshipFactLoadBudget,
	pageSize int,
) ([]facts.Envelope, RelationshipFactLoadStats, error) {
	// The per-commit path is the default caller; the targeted closure names
	// itself upstream and that name wins here.
	ctx = ensureBackfillApplicationName(ctx, BackfillApplicationNamePerCommit)
	ctx, cancel := context.WithTimeout(ctx, anchorScopedOverallTimeout)
	defer cancel()

	catalogAnchors := relationships.CatalogPayloadAnchors(anchorCatalog)
	if len(catalogAnchors) == 0 {
		return nil, RelationshipFactLoadStats{}, nil
	}
	if pageSize <= 0 {
		pageSize = backfillFactPageSize
	}

	var (
		activeFacts []facts.Envelope
		stats       RelationshipFactLoadStats
		err         error
	)
	switch probeRelationshipReferenceCandidateKeysTier(ctx, queryer) {
	case relationshipReferenceCutoverV3Tokens:
		activeFacts, stats, err = loadAnchorScopedRelationshipFactsKeyedBudget(
			ctx, queryer, catalogAnchors, true, budget, pageSize,
		)
	case relationshipReferenceCutoverV2Markers:
		activeFacts, stats, err = loadAnchorScopedRelationshipFactsKeyedBudget(
			ctx, queryer, catalogAnchors, false, budget, pageSize,
		)
	default:
		anchors := backfillRelationshipAnchorTerms(anchorCatalog)
		activeFacts, stats, err = loadOnboardedRepoScopedRelationshipFactsBudget(
			ctx, queryer, anchors, budget, pageSize,
		)
	}
	if err != nil {
		return nil, stats, err
	}
	if len(activeFacts) == 0 {
		return nil, stats, nil
	}

	configRefs := relationships.ResolveArgoCDGeneratorConfigRepos(activeFacts, configResolveCatalog)
	if len(configRefs) > 0 {
		configRepoIDs := make([]string, 0, len(configRefs))
		for _, ref := range configRefs {
			configRepoIDs = append(configRepoIDs, ref.ConfigRepoID)
		}
		configFacts, err := LoadArgoCDGeneratorConfigFacts(ctx, queryer, configRepoIDs)
		if err != nil {
			return nil, stats, fmt.Errorf("load argocd generator config facts for relationship backfill: %w", err)
		}
		activeFacts = MergeRelationshipFacts(activeFacts, configFacts)
	}

	return activeFacts, stats, nil
}

// loadOnboardedRepoScopedRelationshipFactsBudget loads the latest-generation
// content, file, and gcp_cloud_relationship facts whose payload text matches at
// least one supplied anchor (escaping each anchor as a wrapped LIKE term) under
// an inbound byte budget and row/byte report. It returns nil without querying
// when anchors is empty, counts raw payload bytes as it scans, and returns
// ErrRelationshipFactLoadBudgetExceeded as soon as they exceed budget.MaxBytes,
// so a caller that sets a budget never holds an unbounded slice.
//
// The load pages by the (observed_at, fact_id) keyset with a bounded LIMIT
// (issue #11460): every page runs in its own short transaction carrying the
// caller's statement timeout and application_name, committed before the next
// page begins, so no page ever holds a snapshot across client-side
// processing. A page that dies to statement_timeout — or an overall load that
// outlives its context deadline — fails with
// ErrRelationshipFactLoadBudgetExceeded and the rows and bytes read so far,
// never a silent truncation.
func loadOnboardedRepoScopedRelationshipFactsBudget(
	ctx context.Context,
	queryer db.Queryer,
	anchors []string,
	budget RelationshipFactLoadBudget,
	pageSize int,
) ([]facts.Envelope, RelationshipFactLoadStats, error) {
	if queryer == nil || len(anchors) == 0 {
		return nil, RelationshipFactLoadStats{}, nil
	}

	likeTerms := buildPayloadAnchorLikeTerms(anchors)
	if len(likeTerms) == 0 {
		return nil, RelationshipFactLoadStats{}, nil
	}
	if pageSize <= 0 {
		pageSize = backfillFactPageSize
	}
	appName := backfillApplicationName(ctx, BackfillApplicationNamePerCommit)

	var loaded []facts.Envelope
	var stats RelationshipFactLoadStats
	var cursorSet bool
	var cursorAt time.Time
	var cursorID string
	for {
		query, args := anchorScopedPageQuery(likeTerms, pageSize, cursorSet, cursorAt, cursorID)
		var page []facts.Envelope
		pageErr := runGuardedBackfillQuery(
			ctx, queryer, anchorScopedStatementTimeout, appName,
			func(q db.Queryer) error {
				rows, err := q.QueryContext(ctx, query, args...)
				if err != nil {
					return err
				}
				defer func() { _ = rows.Close() }()
				for rows.Next() {
					envelope, size, scanErr := ScanFactEnvelopeWithPayloadSize(rows)
					if scanErr != nil {
						return scanErr
					}
					stats.Rows++
					stats.Bytes += int64(size)
					if budget.MaxBytes > 0 && stats.Bytes > budget.MaxBytes {
						return ErrRelationshipFactLoadBudgetExceeded
					}
					page = append(page, envelope)
				}
				return rows.Err()
			},
		)
		if pageErr != nil {
			if errors.Is(pageErr, ErrRelationshipFactLoadBudgetExceeded) {
				return nil, stats, pageErr
			}
			if ctx.Err() != nil {
				if errors.Is(ctx.Err(), context.DeadlineExceeded) {
					return nil, stats, backfillTimeoutExceeded(
						"anchor-scoped relationship fact load", anchorScopedOverallTimeout, pageErr,
					)
				}
				return nil, stats, pageErr
			}
			if isBackfillTimeoutError(pageErr) {
				return nil, stats, backfillTimeoutExceeded(
					"anchor-scoped relationship fact load", anchorScopedStatementTimeout, pageErr,
				)
			}
			return nil, stats, pageErr
		}
		loaded = append(loaded, page...)
		if len(page) < pageSize {
			return loaded, stats, nil
		}
		last := page[len(page)-1]
		cursorAt, cursorID, cursorSet = last.ObservedAt, last.FactID, true
	}
}

// anchorScopedPageQuery builds one keyset page of the anchor-scoped load: the
// first page without a cursor, follow-on pages narrowed to rows after the
// cursor. The rows share the loader's ORDER BY, so paging never drops or
// repeats a row.
func anchorScopedPageQuery(
	likeTerms []string, pageSize int, cursorSet bool, cursorAt time.Time, cursorID string,
) (string, []any) {
	if !cursorSet {
		return ListOnboardedRepoScopedRelationshipFactRecordsFirstPageQuery,
			[]any{array.StringArray(likeTerms), pageSize}
	}
	return ListOnboardedRepoScopedRelationshipFactRecordsCursorPageQuery,
		[]any{array.StringArray(likeTerms), cursorAt, cursorID, pageSize}
}

// buildPayloadAnchorLikeTerms lowercases each anchor, escapes the LIKE
// metacharacters (\ % _) so an anchor is matched literally, wraps it in %...%
// for a substring match, and de-duplicates the result. The escape character is
// the SQL-default backslash, matched by the ESCAPE clause Postgres applies to
// LIKE by default. Empty anchors are dropped.
func buildPayloadAnchorLikeTerms(anchors []string) []string {
	seen := make(map[string]struct{}, len(anchors))
	terms := make([]string, 0, len(anchors))
	for _, anchor := range anchors {
		anchor = strings.ToLower(strings.TrimSpace(anchor))
		if anchor == "" {
			continue
		}
		term := "%" + escapeLikeLiteral(anchor) + "%"
		if _, ok := seen[term]; ok {
			continue
		}
		seen[term] = struct{}{}
		terms = append(terms, term)
	}
	if len(terms) == 0 {
		return nil
	}
	return terms
}

// escapeLikeLiteral escapes the backslash escape character first, then the LIKE
// wildcards % and _, so the literal anchor text matches itself and cannot be
// turned into an accidental wildcard by anchor content.
func escapeLikeLiteral(value string) string {
	value = strings.ReplaceAll(value, `\`, `\\`)
	value = strings.ReplaceAll(value, "%", `\%`)
	value = strings.ReplaceAll(value, "_", `\_`)
	return value
}

// backfillNonRepoIDAnchorRawTerms returns the raw non-repo_id anchors for
// the deferred backfill's keyed $8 parameter in
// ListDeferredScopedRelationshipFactRecordsQuery: the same alias anchors the
// $1 LIKE terms wrap, without LIKE escaping, without %...% wrapping, and
// without the unconditional markers (the keyed path reads the precomputed
// um_* bits for those). The keyed anchor arm tests each raw anchor with
// position(anchor in reference_key) > 0, preserving the $1 LIKE-superset
// semantics as a substring match (issue #10875). Empty anchors are dropped:
// position(” in x) is 1, which would match every sidecar row.
func backfillNonRepoIDAnchorRawTerms(catalog []relationships.CatalogEntry) []string {
	anchors := relationships.CatalogNonRepoIDPayloadAnchors(catalog)
	seen := make(map[string]struct{}, len(anchors))
	terms := make([]string, 0, len(anchors))
	for _, anchor := range anchors {
		anchor = strings.ToLower(strings.TrimSpace(anchor))
		if anchor == "" {
			continue
		}
		if _, ok := seen[anchor]; ok {
			continue
		}
		seen[anchor] = struct{}{}
		terms = append(terms, anchor)
	}
	if len(terms) == 0 {
		return nil
	}
	return terms
}

// backfillNonRepoIDAnchorTerms returns the non-repo_id LIKE terms for the
// deferred backfill's $1 parameter in ListDeferredScopedRelationshipFactRecordsQuery:
// relationships.CatalogNonRepoIDPayloadAnchors (name and slug tokens, never the
// repo_id that sits at Aliases[0]) plus relationships.UnconditionalPayloadMarkers.
//
// Why exclude repo_ids here: CatalogPayloadAnchors over the full catalog emits
// repo_id-derived tokens, and every Git content/file payload stores its own
// repo_id field. That causes every fact to self-match the LIKE ANY predicate —
// the defeat described in issue #3659. The deferred path instead sends repo_id
// tokens separately in $2 with the self-exclusion predicate in $3.
//
// Returns nil when no usable non-repo_id aliases exist. The markers are suppressed
// in that case too: with no alias anchor the only ArgoCD facts that could match have
// no in-catalog config repo, so no evidence would result.
func backfillNonRepoIDAnchorTerms(catalog []relationships.CatalogEntry) []string {
	anchors := relationships.CatalogNonRepoIDPayloadAnchors(catalog)
	if len(anchors) == 0 {
		return nil
	}
	return append(anchors, relationships.UnconditionalPayloadMarkers()...)
}

// splitCatalogAnchorsByTokenCap partitions catalog anchors into tokens within
// MaxCatalogReferenceTokenBytes (indexed in reference_tokens GIN) and oversized
// tokens that must fall back to the legacy LIKE ANY arm (#12533).
func splitCatalogAnchorsByTokenCap(anchors []string) (indexed, oversized []string) {
	for _, anchor := range anchors {
		if len(anchor) <= relationships.MaxCatalogReferenceTokenBytes {
			indexed = append(indexed, anchor)
		} else {
			oversized = append(oversized, anchor)
		}
	}
	return indexed, oversized
}
