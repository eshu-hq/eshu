// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package freshness

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/pagination"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/status/changedsince"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"go.opentelemetry.io/otel/attribute"
)

const changedSinceRoute = "GET /api/v0/freshness/changed-since"

// ChangedSinceReader computes one bounded changed-since delta summary that diffs
// a prior generation's fact set against the current active generation's fact
// set. It is implemented by the Postgres status store and consumed here so the
// handler does not depend on a concrete database driver.
type ChangedSinceReader interface {
	ComputeChangedSinceDelta(context.Context, changedsince.Filter) (changedsince.Summary, error)
}

func (h *Handler) listChangedSince(w http.ResponseWriter, r *http.Request) {
	r, span := startQueryHandlerSpan(
		r,
		telemetry.SpanQueryFreshnessChangedSince,
		changedSinceRoute,
		ChangedSinceCapability,
	)
	defer span.End()

	if querycontract.QueryParam(r, "scope_id") != "" && querycontract.QueryParam(r, "repository") != "" {
		err := fmt.Errorf("scope_id and repository are mutually exclusive")
		span.RecordError(err)
		querycontract.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}

	if querycontract.CapabilityUnsupported(h.profile(), ChangedSinceCapability) {
		querycontract.WriteContractError(
			w,
			r,
			http.StatusNotImplemented,
			"changed-since summaries are not supported in this profile",
			querycontract.ErrorCodeUnsupportedCapability,
			ChangedSinceCapability,
			h.profile(),
			querycontract.RequiredProfile(ChangedSinceCapability),
		)
		return
	}

	filter, ok := h.parseChangedSinceFilter(w, r)
	if !ok {
		return
	}

	if h.ChangedSince == nil {
		querycontract.WriteContractError(
			w,
			r,
			http.StatusServiceUnavailable,
			"changed-since reader is not configured",
			querycontract.ErrorCodeBackendUnavailable,
			ChangedSinceCapability,
			h.profile(),
			querycontract.RequiredProfile(ChangedSinceCapability),
		)
		return
	}

	// #5167 F-6. The grant binds the SCOPE ROW in the query rather than the
	// selector the caller typed: a repository grant authorizes a
	// repository-kind scope through source_key, and the raw scope_id normally
	// differs from that key, so a string comparison here would deny a
	// repository-granted token its own scope. An ungranted scope resolves to
	// no row and falls into the not-found path below, which is byte-identical
	// to what a caller sees for a scope that does not exist.
	access := querycontract.RepositoryAccessFilterFromContext(r.Context())
	filter.Scoped = access.Scoped()
	filter.AllowedRepositoryIDs = access.GrantedRepositoryIDs()
	filter.AllowedScopeIDs = access.GrantedScopeIDs()

	summary, err := h.ChangedSince.ComputeChangedSinceDelta(r.Context(), filter)
	if err != nil {
		writeFreshnessReadFailure(w, r, err, ChangedSinceCapability, changedSinceFailedMessage)
		return
	}

	// An empty resolved scope means the named scope/repository matched nothing.
	if summary.ScopeID == "" {
		querycontract.WriteContractError(
			w,
			r,
			http.StatusNotFound,
			changedSinceScopeNotFoundMessage(filter),
			querycontract.ErrorCodeScopeNotFound,
			ChangedSinceCapability,
			h.profile(),
			querycontract.RequiredProfile(ChangedSinceCapability),
		)
		return
	}

	// The scope resolved but the since reference matched no prior generation.
	if summary.SinceGenerationID == "" && !summary.Unavailable {
		querycontract.WriteContractError(
			w,
			r,
			http.StatusNotFound,
			changedSinceGenerationNotFoundMessage(filter),
			querycontract.ErrorCodeNotFound,
			ChangedSinceCapability,
			h.profile(),
			querycontract.RequiredProfile(ChangedSinceCapability),
		)
		return
	}

	span.SetAttributes(changedSinceSpanAttributes(summary)...)

	effectiveSampleLimit := summary.SampleLimit
	if effectiveSampleLimit <= 0 {
		effectiveSampleLimit = filter.SampleLimit
	}
	meta, nextOffset := changedSincePagination(summary.Categories, effectiveSampleLimit, filter.Offset, summary.Unavailable)

	body := map[string]any{
		"scope_id":                     summary.ScopeID,
		"scope_kind":                   summary.ScopeKind,
		"since_generation_id":          summary.SinceGenerationID,
		"current_active_generation_id": summary.CurrentActiveGenerationID,
		"sample_limit":                 effectiveSampleLimit,
		"offset":                       filter.Offset,
		"categories":                   summary.Categories,
		"unavailable":                  summary.Unavailable,
		"pagination":                   meta,
	}
	if nextOffset != nil {
		body["next_offset"] = *nextOffset
	}
	if summary.UnavailableReason != "" {
		body["unavailable_reason"] = summary.UnavailableReason
	}
	if summary.SinceIsDelta {
		body["since_is_delta"] = true
	}
	if summary.CurrentIsDelta {
		body["current_is_delta"] = true
	}
	if summary.Repository != "" {
		body["repository"] = summary.Repository
	}
	if summary.SinceObservedAt != "" {
		body["since_observed_at"] = summary.SinceObservedAt
	}
	if summary.CurrentObservedAt != "" {
		body["current_observed_at"] = summary.CurrentObservedAt
	}

	querycontract.WriteSuccess(w, r, http.StatusOK, body, h.changedSinceTruthEnvelope(summary))
}

func (h *Handler) parseChangedSinceFilter(w http.ResponseWriter, r *http.Request) (changedsince.Filter, bool) {
	filter := changedsince.Filter{
		ScopeID:           querycontract.QueryParam(r, "scope_id"),
		Repository:        querycontract.QueryParam(r, "repository"),
		SinceGenerationID: querycontract.QueryParam(r, "since_generation_id"),
	}

	if !filter.HasScopeSelector() {
		querycontract.WriteError(w, http.StatusBadRequest, "scope_id or repository is required")
		return changedsince.Filter{}, false
	}

	if raw := querycontract.QueryParam(r, "since_observed_at"); raw != "" {
		parsed, err := time.Parse(time.RFC3339, raw)
		if err != nil {
			querycontract.WriteError(w, http.StatusBadRequest, "since_observed_at must be an RFC3339 timestamp")
			return changedsince.Filter{}, false
		}
		filter.SinceObservedAt = parsed
	}

	if !filter.HasSinceReference() {
		querycontract.WriteError(w, http.StatusBadRequest, "since_generation_id or since_observed_at is required")
		return changedsince.Filter{}, false
	}

	limit, ok := h.parseChangedSinceLimit(w, r)
	if !ok {
		return changedsince.Filter{}, false
	}
	filter.SampleLimit = limit

	offset, ok := h.parseChangedSinceOffset(w, r)
	if !ok {
		return changedsince.Filter{}, false
	}
	filter.Offset = offset

	return filter.Normalize(), true
}

func (h *Handler) parseChangedSinceLimit(w http.ResponseWriter, r *http.Request) (int, bool) {
	raw := querycontract.QueryParam(r, "sample_limit")
	if raw == "" {
		return changedsince.DefaultSampleLimit, true
	}
	limit := querycontract.QueryParamInt(r, "sample_limit", -1)
	if limit <= 0 || limit > changedsince.MaxSampleLimit {
		querycontract.WriteError(w, http.StatusBadRequest, fmt.Sprintf("sample_limit must be between 1 and %d", changedsince.MaxSampleLimit))
		return 0, false
	}
	return limit, true
}

func (h *Handler) parseChangedSinceOffset(w http.ResponseWriter, r *http.Request) (int, bool) {
	raw := querycontract.QueryParam(r, "offset")
	if raw == "" {
		return 0, true
	}
	offset, err := strconv.Atoi(raw)
	if err != nil || offset < 0 || offset > changedsince.MaxSampleOffset {
		querycontract.WriteError(w, http.StatusBadRequest, fmt.Sprintf("offset must be between 0 and %d", changedsince.MaxSampleOffset))
		return 0, false
	}
	return offset, true
}

func changedSincePagination(
	categories []changedsince.CategoryDelta,
	sampleLimit int,
	offset int,
	unavailable bool,
) (pagination.Metadata, *int) {
	if unavailable {
		return pagination.OffsetExact(0, sampleLimit, offset, 0, false, ""), nil
	}
	maxBucketCount := 0
	maxBucketReturned := 0
	anyTruncated := false
	for _, cat := range categories {
		for _, c := range []int{
			cat.Counts.Added,
			cat.Counts.Updated,
			cat.Counts.Unchanged,
			cat.Counts.Retired,
			cat.Counts.Superseded,
		} {
			if c > maxBucketCount {
				maxBucketCount = c
			}
		}
		for _, bucket := range cat.Samples {
			if len(bucket) > maxBucketReturned {
				maxBucketReturned = len(bucket)
			}
		}
		for _, trunc := range cat.Truncated {
			if trunc {
				anyTruncated = true
			}
		}
	}
	if anyTruncated && maxBucketReturned == 0 {
		maxBucketReturned = sampleLimit
	}
	meta := pagination.OffsetExact(maxBucketReturned, sampleLimit, offset, maxBucketCount, anyTruncated, "")
	if !anyTruncated || maxBucketReturned <= 0 {
		return meta, nil
	}
	nextOffset := offset + maxBucketReturned
	if nextOffset > changedsince.MaxSampleOffset {
		meta.NextArgs = nil
		return meta, nil
	}
	return meta, &nextOffset
}

func (h *Handler) changedSinceTruthEnvelope(summary changedsince.Summary) *querycontract.TruthEnvelope {
	envelope := querycontract.BuildTruthEnvelope(
		h.profile(),
		ChangedSinceCapability,
		querycontract.TruthBasisSemanticFacts,
		"diffed from durable fact_records keyed by (scope_id, generation_id, stable_fact_key); changed-since is persisted fact truth, not graph-materialized correlation",
	)
	switch {
	case summary.Unavailable:
		envelope.Freshness.State = querycontract.FreshnessUnavailable
		switch summary.UnavailableReason {
		case changedsince.UnavailableRetentionExpired:
			envelope.Freshness.Detail = "the prior generation was pruned by the retention policy, so the changed-since diff is no longer available"
			WithCause(envelope, CauseRetentionExpired)
		case changedsince.UnavailableBaselineNotComparable:
			// No closed FreshnessCause fits: nothing is lagging. The window
			// itself cannot be diffed, and unavailable_reason carries why.
			envelope.Freshness.Detail = changedSinceNotComparableDetail(summary)
		case "":
			// The reader leaves the reason empty only when the scope has no
			// current active generation.
			envelope.Freshness.Detail = "the scope has no current active generation, so a changed-since diff cannot be computed yet"
			WithCause(envelope, CausePendingRepoGeneration)
		default:
			// A reason without its own case names itself rather than inheriting
			// another reason's explanation; add a case when adding a reason.
			envelope.Freshness.Detail = fmt.Sprintf("the changed-since diff is unavailable (%s)", summary.UnavailableReason)
		}
	case summary.Building:
		envelope.Freshness.State = querycontract.FreshnessBuilding
		envelope.Freshness.Detail = "the scope has a pending generation in flight; the current active generation may change"
		WithCause(envelope, CausePendingRepoGeneration)
	}
	return envelope
}

// changedSinceNotComparableDetail explains a baseline_not_comparable refusal
// and names the side that is a delta generation (plus its generation ID and
// base full generation/commit or refusal reason when known), since the remedy
// differs: a delta baseline needs a full generation as the since reference,
// while an unresolvable delta current generation needs a full generation to
// activate.
func changedSinceNotComparableDetail(summary changedsince.Summary) string {
	const prefix = "a delta generation holds only the changed files' facts plus tombstones, not a full snapshot, so the raw diff is refused"
	baseInfo := changedSinceCurrentDeltaBaseDetail(summary)
	switch {
	case summary.SinceIsDelta && summary.CurrentIsDelta:
		return fmt.Sprintf("%s; both the since generation and the current active generation are delta generations (since=%q, current=%q%s)",
			prefix, summary.SinceGenerationID, summary.CurrentActiveGenerationID, baseInfo)
	case summary.SinceIsDelta:
		return fmt.Sprintf("%s; the since generation (%q) is a delta generation, so choose a full generation as the since reference",
			prefix, summary.SinceGenerationID)
	default:
		return fmt.Sprintf("%s; the current active generation is a delta generation (delta=%q%s), so a diff is available once a full generation activates",
			prefix, summary.CurrentActiveGenerationID, baseInfo)
	}
}

func changedSinceCurrentDeltaBaseDetail(summary changedsince.Summary) string {
	var parts []string
	if summary.CurrentDeltaBaseGenerationID != "" {
		parts = append(parts, fmt.Sprintf("base_generation=%q", summary.CurrentDeltaBaseGenerationID))
	}
	if summary.CurrentDeltaBaseCommit != "" {
		parts = append(parts, fmt.Sprintf("base_commit=%q", summary.CurrentDeltaBaseCommit))
	}
	if len(parts) == 0 && summary.CurrentDeltaBaseReason != "" {
		parts = append(parts, fmt.Sprintf("base=none (%s)", summary.CurrentDeltaBaseReason))
	} else if summary.CurrentDeltaBaseReason != "" {
		parts = append(parts, "reason="+summary.CurrentDeltaBaseReason)
	}
	if len(parts) == 0 {
		return ""
	}
	var out string
	for _, part := range parts {
		out += ", " + part
	}
	return out
}

func changedSinceScopeNotFoundMessage(filter changedsince.Filter) string {
	switch {
	case filter.ScopeID != "":
		return fmt.Sprintf("no scope found for scope_id %q", filter.ScopeID)
	case filter.Repository != "":
		return fmt.Sprintf("no repository scope found for repository %q", filter.Repository)
	default:
		return "no scope matched the requested changed-since selector"
	}
}

func changedSinceGenerationNotFoundMessage(filter changedsince.Filter) string {
	if filter.SinceGenerationID != "" {
		return fmt.Sprintf("no generation %q for the requested scope", filter.SinceGenerationID)
	}
	return "no generation observed at or before the requested since_observed_at for the scope"
}

func changedSinceSpanAttributes(summary changedsince.Summary) []attribute.KeyValue {
	changed := 0
	for _, category := range summary.Categories {
		changed += category.Counts.Added +
			category.Counts.Updated +
			category.Counts.Retired +
			category.Counts.Superseded
	}
	attributes := []attribute.KeyValue{
		attribute.String(telemetry.SpanAttrChangedSinceScopeID, summary.ScopeID),
		attribute.String(telemetry.SpanAttrChangedSinceSinceGenerationID, summary.SinceGenerationID),
		attribute.String(telemetry.SpanAttrChangedSinceCurrentGenerationID, summary.CurrentActiveGenerationID),
		attribute.Int(telemetry.SpanAttrChangedSinceChangedCount, changed),
		attribute.Bool(telemetry.SpanAttrChangedSinceUnavailable, summary.Unavailable),
	}
	if summary.UnavailableReason != "" {
		attributes = append(attributes,
			attribute.String(telemetry.SpanAttrChangedSinceUnavailableReason, string(summary.UnavailableReason)))
	}
	return attributes
}
