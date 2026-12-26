// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package githost

import (
	"context"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/scope"
	log "github.com/eshu-hq/eshu/go/pkg/log"
)

// Default reconciliation knobs (epic #2340). Reconciliation is on by default so
// drift the delta path missed is bounded: every scope is re-observed fully at
// least once per interval, capped per cycle so a fleet does not stampede.
const (
	defaultReconcileIntervalHours = 24
	defaultReconcileMaxPerCycle   = 10
)

// reconcileIntervalFromEnv reads ESHU_REPO_RECONCILE_INTERVAL_HOURS. An explicit
// 0 disables reconciliation; an unset or invalid value uses the default. The
// value is clamped to whole hours, which is ample granularity for a safety sweep.
func reconcileIntervalFromEnv(getenv func(string) string) time.Duration {
	hours := nonNegativeIntFromEnv(getenv, "ESHU_REPO_RECONCILE_INTERVAL_HOURS", defaultReconcileIntervalHours)
	return time.Duration(hours) * time.Hour
}

// reconcileMaxPerCycleFromEnv reads ESHU_REPO_RECONCILE_MAX_PER_CYCLE. An
// explicit 0 means no per-cycle cap (still interval-gated); unset or invalid
// uses the default.
func reconcileMaxPerCycleFromEnv(getenv func(string) string) int {
	return nonNegativeIntFromEnv(getenv, "ESHU_REPO_RECONCILE_MAX_PER_CYCLE", defaultReconcileMaxPerCycle)
}

// nonNegativeIntFromEnv parses a non-negative integer env var, allowing an
// explicit 0 (unlike intFromEnv, which treats 0 as unset). Negative or
// unparseable values fall back to defaultValue.
func nonNegativeIntFromEnv(getenv func(string) string, key string, defaultValue int) int {
	raw := strings.TrimSpace(getenv(key))
	if raw == "" {
		return defaultValue
	}
	value, err := strconv.Atoi(raw)
	if err != nil || value < 0 {
		return defaultValue
	}
	return value
}

// reconcilePolicy bounds the periodic full-snapshot reconciliation sweep. A
// scope is due for reconciliation when it has gone Interval without a projected
// full observation and no recent full attempt is still in flight or backing off
// (see decide); MaxPerCycle caps how many scopes a single selection cycle may
// force to full so a fleet does not stampede into simultaneous full snapshots.
// A zero Interval disables reconciliation entirely.
type reconcilePolicy struct {
	Interval    time.Duration
	MaxPerCycle int
}

// Reconcile decision reasons. They are a closed set used as the bounded reason
// label on the reconciliation counters and in the git_reconcile_forced log.
const (
	reconcileReasonFresh                 = "fresh"
	reconcileReasonInFlight              = "reconcile_in_flight"
	reconcileReasonInFlightExpired       = "in_flight_expired"
	reconcileReasonRetryBackoff          = "reconcile_retry_backoff"
	reconcileReasonRetryAfterUnprojected = "retry_after_unprojected"
	reconcileReasonNeverReconciled       = "never_reconciled"
	reconcileReasonIntervalElapsed       = "interval_elapsed"
	// reconcileReasonInFlightExpiredHeld (ruling a9-126): a pending full older
	// than Interval is at the remote head and its work is live, so the scope
	// is held, not forced. Counted on the suppression counter.
	reconcileReasonInFlightExpiredHeld = "in_flight_expired_held"
	// reconcileReasonGraphDirty (#7389): a generation wrote the graph, never
	// activated, and no later activated full covers it.
	reconcileReasonGraphDirty = "graph_dirty"
	// reconcileReasonReindexRequested (#7620): an operator requested a reindex
	// after the scope's newest activated full generation was ingested.
	reconcileReasonReindexRequested = scope.ReconcileReasonReindexRequested
	// reconcileReasonRepositoryReindexRequested (#7620): an operator requested
	// a reindex of this repository by name, later than any fleet request, after
	// the scope's newest activated full generation was ingested.
	reconcileReasonRepositoryReindexRequested = scope.ReconcileReasonRepositoryReindexRequested
)

// RepositoryReindexWatermarkReader reads the per-repository reindex
// watermarks: for each git scope named in a repository-scoped
// POST /api/v0/admin/reindex request, the newest request time, stamped by
// Postgres and never moved backward. It returns only the rows later than
// after (the fleet watermark, or zero for every row), because a row at or
// before the fleet watermark adds nothing. Like ReindexWatermarkReader it
// only reads; rows are satisfied scope by scope as forced fulls activate.
type RepositoryReindexWatermarkReader interface {
	RepositoryReindexWatermarks(ctx context.Context, after time.Time) (map[string]time.Time, error)
}

// resolveRepositoryReindexWatermarks reads the per-repository watermarks
// newer than fleet once per selection cycle and returns, in UTC, those active
// for this cycle, keyed by scope ID. Each row is deferred on its own when it
// is later than observedAt, for the reason resolveReindexWatermark defers the
// fleet watermark. A read failure is logged and ignored for the cycle; the
// fleet watermark still applies.
func resolveRepositoryReindexWatermarks(
	ctx context.Context,
	reader RepositoryReindexWatermarkReader,
	fleet time.Time,
	observedAt time.Time,
	config RepoSyncConfig,
	logger *slog.Logger,
) map[string]time.Time {
	if reader == nil {
		return nil
	}
	rows, err := reader.RepositoryReindexWatermarks(ctx, fleet)
	if err != nil {
		if logger != nil {
			logger.WarnContext(ctx, "git_repository_reindex_read_failed",
				slog.Int("repo_shard_index", config.RepoShardIndex), log.Err(err))
		}
		return nil
	}
	observedAt = observedAt.UTC()
	active := make(map[string]time.Time, len(rows))
	deferred := 0
	for scopeID, requestedAt := range rows {
		requestedAt = requestedAt.UTC()
		if requestedAt.After(observedAt) {
			deferred++
			continue
		}
		active[scopeID] = requestedAt
	}
	if logger != nil && deferred > 0 {
		logger.InfoContext(ctx, "git_repository_reindex_deferred",
			slog.Int("repo_shard_index", config.RepoShardIndex),
			slog.Int("deferred_count", deferred),
			slog.Time("observed_at", observedAt))
	}
	if logger != nil && len(active) > 0 {
		logger.DebugContext(ctx, "git_repository_reindex_active",
			slog.Int("repo_shard_index", config.RepoShardIndex),
			slog.Int("repo_shard_count", config.RepoShardCount),
			slog.Int("active_count", len(active)))
	}
	return active
}

// prioritizeRepositoryReindex returns repositoryIDs with the repositories
// that have an active per-repository watermark moved to the front, each group
// keeping its order. The per-cycle reconcile budget fills in sync order, so
// without this a repository requested by name during a fleet reindex would
// wait behind every scope ahead of it. The budget itself is unchanged.
func prioritizeRepositoryReindex(config RepoSyncConfig, repositoryIDs []string, requested map[string]time.Time) []string {
	if len(requested) == 0 {
		return repositoryIDs
	}
	first := make([]string, 0, len(requested))
	rest := make([]string, 0, len(repositoryIDs))
	for _, repoID := range repositoryIDs {
		if scopeID := gitScopeIDForRepositoryID(config, repoID); scopeID != "" {
			if _, ok := requested[scopeID]; ok {
				first = append(first, repoID)
				continue
			}
		}
		rest = append(rest, repoID)
	}
	return append(first, rest...)
}

// ReindexWatermarkReader reads the fleet reindex watermark: the time of the
// newest POST /api/v0/admin/reindex request, stamped by Postgres and never
// moved backward. A zero time means no reindex was ever requested. The reader
// only reads; the collector never claims or completes the request, because
// the watermark is satisfied scope by scope as forced fulls activate.
type ReindexWatermarkReader interface {
	ReindexWatermark(ctx context.Context) (time.Time, error)
}

// resolveReindexWatermark reads the fleet reindex watermark once per selection
// cycle and returns it in UTC when it is active for this cycle, or a zero time.
//
// A watermark later than the cycle's observedAt is deferred: every generation
// the cycle produces is ingested at observedAt, so a full forced now would be
// stamped before the watermark it answers and be forced again next cycle. The
// shard honors the watermark once its own clock passes it. A read failure is
// logged and ignored for the cycle: an outage must not force a fleet of fulls,
// and the request is read again next cycle.
func resolveReindexWatermark(
	ctx context.Context,
	reader ReindexWatermarkReader,
	observedAt time.Time,
	config RepoSyncConfig,
	logger *slog.Logger,
) time.Time {
	if reader == nil {
		return time.Time{}
	}
	watermark, err := reader.ReindexWatermark(ctx)
	if err != nil {
		if logger != nil {
			logger.WarnContext(ctx, "git_reindex_watermark_read_failed",
				slog.Int("repo_shard_index", config.RepoShardIndex), log.Err(err))
		}
		return time.Time{}
	}
	if watermark.IsZero() {
		return time.Time{}
	}
	watermark = watermark.UTC()
	observedAt = observedAt.UTC()
	if watermark.After(observedAt) {
		if logger != nil {
			logger.InfoContext(ctx, "git_reindex_watermark_deferred",
				slog.Int("repo_shard_index", config.RepoShardIndex),
				slog.Time("reindex_requested_at", watermark),
				slog.Time("observed_at", observedAt))
		}
		return time.Time{}
	}
	if logger != nil {
		logger.DebugContext(ctx, "git_reindex_watermark_active",
			slog.Int("repo_shard_index", config.RepoShardIndex),
			slog.Int("repo_shard_count", config.RepoShardCount),
			slog.Time("reindex_requested_at", watermark))
	}
	return watermark
}

// decide reports whether a scope in state s is due for a forced full
// reconciliation snapshot at now, and the bounded reason. It is pure: no clock
// read and no I/O.
//
// The obligation is measured on the last projected (activated) full
// generation; the throttle on the latest full attempt of any status:
//   - a projected full younger than Interval keeps the scope fresh;
//   - a pending full younger than Interval is still in flight, so forcing
//     another full of the same commit would only supersede it; at Interval it
//     stops suppressing and one new full is forced;
//   - a failed, or superseded-before-activation, full holds the sweep off for
//     Interval/4 (retry backoff), then one new full is forced.
//
// A negative age (clock skew) compares as less than every bound and
// suppresses. No single generation suppresses the sweep for longer than
// Interval; four forced fulls per Interval while they keep failing. A pending
// full older than Interval returns in_flight_expired here, but the sync holds
// the scope (in_flight_expired_held, ruling a9-126) while that full's commit
// equals the remote head and its projector work is live: no snapshot, no
// parse, no budget slot (see expiredPendingHoldHead). It is forced when the
// head moved or the work is gone; worst case one forced full per Interval.
// The hold covers an explicit reindex too (ruling a9-128): the re-parse waits
// one activation of the pending full, then decideReindex forces it.
func (p reconcilePolicy) decide(now time.Time, s scope.FullReconcileState) (bool, string) {
	if pending, stale := p.reprojectionRequest(now, s); pending {
		if !stale {
			return false, reconcileReasonInFlight
		}
		// The full a stale request forced is the newest full: the shared
		// throttle holds the scope while it is in flight or backing off, so a
		// stale request forces at most one full per Interval, not per cycle.
		if suppressed, reason := p.throttle(now, s); suppressed {
			return false, reason
		}
		return true, scope.ReconcileReasonRequestStale
	}
	if s.HasProjectedFull && now.Sub(s.LastProjectedFullAt) < p.Interval {
		return false, reconcileReasonFresh
	}
	if suppressed, reason := p.throttle(now, s); suppressed {
		return false, reason
	}
	if s.HasLatestFull && !s.LatestFullProjected {
		if s.LatestFullStatus == scope.GenerationStatusPending {
			return true, reconcileReasonInFlightExpired
		}
		return true, reconcileReasonRetryAfterUnprojected
	}
	if !s.HasProjectedFull {
		return true, reconcileReasonNeverReconciled
	}
	return true, reconcileReasonIntervalElapsed
}

// reprojectionRequest reports whether the active full generation carries an
// unacknowledged re-projection request (#7978): an unchanged reconcile
// re-opened its projector work and no Ack has stamped it since. Such a request
// holds the sweep off like a pending full (reconcile_in_flight) for one
// interval. It is stale at the interval, or at once when the re-projection was
// dead-lettered after the request; a stale request forces a full that the
// store stores (scope.ReconcileReasonRequestStale). It is pure.
func (p reconcilePolicy) reprojectionRequest(now time.Time, s scope.FullReconcileState) (pending bool, stale bool) {
	if !s.HasProjectedFull || s.ReconcileRequestedAt.IsZero() || !s.ReconcileRequestedAt.After(s.ReconcileProjectedAt) {
		return false, false
	}
	deadLettered := !s.ReconcileDeadLetteredAt.IsZero() && !s.ReconcileDeadLetteredAt.Before(s.ReconcileRequestedAt)
	return true, deadLettered || now.Sub(s.ReconcileRequestedAt) >= p.Interval
}

// throttle is the one rule both reconcile paths share: a pending full younger
// than Interval is still in flight (reconcile_in_flight), and a failed or
// superseded-before-activation full younger than Interval/4 backs off
// (reconcile_retry_backoff). It is pure.
func (p reconcilePolicy) throttle(now time.Time, s scope.FullReconcileState) (bool, string) {
	if !s.HasLatestFull || s.LatestFullProjected {
		return false, ""
	}
	age := now.Sub(s.LatestFullAt)
	if s.LatestFullStatus == scope.GenerationStatusPending {
		if age < p.Interval {
			return true, reconcileReasonInFlight
		}
		return false, ""
	}
	if age < p.Interval/4 {
		return true, reconcileReasonRetryBackoff
	}
	return false, ""
}

// decideGraphDirty is decide for a scope with uncovered projection writers
// (#7389). Only the throttle can hold it off; a fresh full never does, because
// a full that activated before the writer wrote does not clean the graph.
func (p reconcilePolicy) decideGraphDirty(now time.Time, s scope.FullReconcileState) (bool, string) {
	if suppressed, reason := p.throttle(now, s); suppressed {
		return false, reason
	}
	return true, reconcileReasonGraphDirty
}

// reindexSatisfied reports whether a stored full generation answers the reindex
// watermark: the newest activated full was itself ingested at or after it. A
// re-projection Ack (#7978) never counts, because it re-projects old parse
// output instead of storing a re-parse (ruling a9-125, review r2 N1).
func reindexSatisfied(watermark time.Time, s scope.FullReconcileState) bool {
	return s.HasProjectedFull && !s.LastStoredFullAt.Before(watermark)
}

// decideReindex is decide for an active reindex watermark (#7620). A scope
// whose newest activated full was ingested (stored, not re-projected) at or
// after the watermark already reflects the request and stays fresh. Any other scope, including one with no
// activated full, is forced with reason reindex_requested unless the shared
// throttle holds it off. With reconciliation disabled (Interval 0) the
// throttle uses the default interval's bounds, so a disabled sweep still
// cannot stack fulls on one in flight or retry a failing scope every cycle.
// It is pure.
func (p reconcilePolicy) decideReindex(now, watermark time.Time, s scope.FullReconcileState) (bool, string) {
	if reindexSatisfied(watermark, s) {
		return false, reconcileReasonFresh
	}
	bounds := p
	if !bounds.enabled() {
		bounds.Interval = defaultReconcileIntervalHours * time.Hour
	}
	if suppressed, reason := bounds.throttle(now, s); suppressed {
		return false, reason
	}
	return true, reconcileReasonReindexRequested
}

func (p reconcilePolicy) enabled() bool {
	return p.Interval > 0
}

// expiredPendingHoldHead returns the commit at which a forced decision holds
// instead of forcing (rulings a9-126, a9-128); empty when it must force. It
// applies to four reasons, in_flight_expired, reconcile_request_stale,
// reindex_requested, and repository_reindex_requested, over a newest full that
// is pending, not activated, and has live projector work. For a reindex the
// hold delays the forced re-parse by one activation: once that pending full
// activates before the watermark, reindexSatisfied stays false and the next
// cycle forces it, and the store keeps the re-parse (a9-125). The sync compares it
// with the remote head after the fetch: at the same head the scope holds with
// reason in_flight_expired_held (no snapshot, no parse, no budget slot); when
// the head moved or the work is gone, the forced full proceeds and is stored.
// It is pure.
func expiredPendingHoldHead(reason string, s scope.FullReconcileState) string {
	switch reason {
	case reconcileReasonInFlightExpired, scope.ReconcileReasonRequestStale,
		scope.ReconcileReasonReindexRequested, scope.ReconcileReasonRepositoryReindexRequested:
	default:
		return ""
	}
	if !s.HasLatestFull || s.LatestFullProjected || s.LatestFullStatus != scope.GenerationStatusPending || !s.LatestFullWorkLive {
		return ""
	}
	return strings.TrimSpace(s.LatestFullSourceCommitSHA)
}

// logReconcileHeld logs one a9-126 hold: the scope's forced reconcile was held
// because its newest full is pending at the remote head with live work. A
// repeat for one scope means the projector or reducer is behind on it.
func logReconcileHeld(ctx context.Context, logger *slog.Logger, decision reconcileDecision, head string) {
	if logger == nil {
		return
	}
	attrs := []any{
		log.ScopeID(decision.ScopeID),
		slog.String("reason", reconcileReasonInFlightExpiredHeld),
		slog.String("forced_reason", decision.Reason),
		slog.String("pending_commit_sha", head),
		slog.Time("latest_full_at", decision.State.LatestFullAt),
	}
	if !decision.ReindexRequestedAt.IsZero() {
		attrs = append(attrs, slog.Time("reindex_requested_at", decision.ReindexRequestedAt))
	}
	logger.InfoContext(ctx, "git_reconcile_held", attrs...)
}

// ReconcileSweepDecision reports whether the git collector's reconciliation
// sweep, including the #7389 graph_dirty reason and the #7620 reindex
// watermarks, would force a full snapshot for scopeID at now with the given
// interval, active fleet watermark, and active per-repository watermark for
// scopeID (each zero when none), and the bounded reason. It runs the same
// decision the sync loop runs, without a per-cycle budget, so an end-to-end
// proof can derive a generation's reconcile flag from production. It does not
// apply the post-fetch a9-126 hold, which needs the remote head; see
// ReconcileSweepDecisionAtHead.
func ReconcileSweepDecision(
	ctx context.Context,
	resolver DeltaBaselineResolver,
	interval time.Duration,
	reindexRequestedAt time.Time,
	repositoryReindexRequestedAt time.Time,
	now time.Time,
	scopeID string,
	logger *slog.Logger,
) (bool, string) {
	decision := sweepDecision(ctx, resolver, interval, reindexRequestedAt, repositoryReindexRequestedAt, now, scopeID, logger)
	return decision.Due, decision.Reason
}

// ReconcileSweepDecisionAtHead is ReconcileSweepDecision with the post-fetch
// hold the sync loop applies (rulings a9-126, a9-128): when a forced decision
// meets a newest full that is pending at remoteHead with live projector work,
// it returns (false, "in_flight_expired_held"). End-to-end proofs use it to
// drive the production hold without a git remote.
func ReconcileSweepDecisionAtHead(
	ctx context.Context,
	resolver DeltaBaselineResolver,
	interval time.Duration,
	reindexRequestedAt time.Time,
	repositoryReindexRequestedAt time.Time,
	now time.Time,
	scopeID string,
	remoteHead string,
	logger *slog.Logger,
) (bool, string) {
	decision := sweepDecision(ctx, resolver, interval, reindexRequestedAt, repositoryReindexRequestedAt, now, scopeID, logger)
	if decision.Due {
		if head := expiredPendingHoldHead(decision.Reason, decision.State); head != "" && head == remoteHead {
			return false, reconcileReasonInFlightExpiredHeld
		}
	}
	return decision.Due, decision.Reason
}

// sweepDecision builds the sync loop's baseline for one scope and decides it.
func sweepDecision(
	ctx context.Context,
	resolver DeltaBaselineResolver,
	interval time.Duration,
	reindexRequestedAt, repositoryReindexRequestedAt, now time.Time,
	scopeID string,
	logger *slog.Logger,
) reconcileDecision {
	if resolver == nil || (interval <= 0 && reindexRequestedAt.IsZero() && repositoryReindexRequestedAt.IsZero()) {
		return reconcileDecision{}
	}
	baseline := gitDeltaBaseline{
		Resolver:           resolver,
		Reconcile:          reconcilePolicy{Interval: interval},
		ReindexRequestedAt: reindexRequestedAt,
		Now:                func() time.Time { return now },
	}
	if !repositoryReindexRequestedAt.IsZero() {
		baseline.RepositoryReindexRequestedAt = map[string]time.Time{scopeID: repositoryReindexRequestedAt}
	}
	return baseline.decideForScope(ctx, scopeID, logger)
}
