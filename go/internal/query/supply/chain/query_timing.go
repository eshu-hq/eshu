// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package chain

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/eshu-hq/eshu/go/internal/query/pagination"
	"github.com/eshu-hq/eshu/go/internal/query/supply/chain/impact"
	"github.com/eshu-hq/eshu/go/internal/query/tracing"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	log "github.com/eshu-hq/eshu/go/pkg/log"
	"go.opentelemetry.io/otel/trace"
)

// stageFailedErrorMaxBytes bounds the error attribute of the stage_failed
// event (#7546). The guarded reader's errors already carry a fixed site
// string, so the cap is a backstop against an unbounded driver message, not a
// routine truncation.
const stageFailedErrorMaxBytes = 256

// supplyChainQueryStageTimer emits per-backing-read stage timings for
// supply-chain query routes, mirroring the repository_query/service_query
// stage-timer convention (go/internal/query/repository/query_timing.go,
// go/internal/query/service/query_timing.go). Issue #7007: the
// impact/findings route combined a Postgres findings read, a Postgres
// readiness-snapshot read, and up to three graph probes with no stage-level
// signal, so a 13-25s request had nothing to attribute the time to.
type supplyChainQueryStageTimer struct {
	logger    *slog.Logger
	operation string
	repoID    string
	stage     string
	startedAt time.Time
}

// startSupplyChainQueryStage logs a bounded stage start and returns a timer
// for the matching completion event. A nil logger makes every call a no-op.
func startSupplyChainQueryStage(
	ctx context.Context,
	logger *slog.Logger,
	operation string,
	repoID string,
	stage string,
) supplyChainQueryStageTimer {
	timer := supplyChainQueryStageTimer{
		logger:    logger,
		operation: operation,
		repoID:    repoID,
		stage:     stage,
		startedAt: time.Now(),
	}
	if logger != nil {
		logger.InfoContext(
			ctx, "supply chain query stage started",
			telemetry.EventAttr("supply_chain_query.stage_started"),
			log.Operation(operation),
			slog.String("stage", stage),
			slog.String("repo_id", repoID),
		)
	}
	return timer
}

// Done emits a bounded completion event with duration and caller-owned
// attributes (row counts, truncation, error class, and similar bounded
// values — never raw payloads or unbounded identifiers).
func (t supplyChainQueryStageTimer) Done(ctx context.Context, attrs ...slog.Attr) {
	t.DoneAt(ctx, slog.LevelInfo, attrs...)
}

// DoneAt emits the same completion event as Done at level. A stage that
// completes by failing closed (it still answers, but on a degraded path) uses
// it to raise the event to WARN without the stage_failed record a 5xx earns.
func (t supplyChainQueryStageTimer) DoneAt(ctx context.Context, level slog.Level, attrs ...slog.Attr) {
	if t.logger == nil {
		return
	}
	base := []slog.Attr{
		telemetry.EventAttr("supply_chain_query.stage_completed"),
		log.Operation(t.operation),
		slog.String("stage", t.stage),
		slog.String("repo_id", t.repoID),
		slog.Float64("duration_seconds", time.Since(t.startedAt).Seconds()),
	}
	base = append(base, attrs...)
	t.logger.LogAttrs(ctx, level, "supply chain query stage completed", base...)
}

// readerStageAttrs returns the four guarded-reader stage attributes for a stage
// Done line, or nil when the read never went through the guarded reader. Each
// value is the SUM of that stage's durations across the reads the guarded
// reader performed inside the stage: a stage that ran several times reports its
// total, not one latency (#7545).
func readerStageAttrs(timings *db.StageTimings) []slog.Attr {
	if !timings.Recorded() {
		return nil
	}
	return []slog.Attr{
		slog.Float64("reader_borrow_seconds", timings.Seconds(db.ReaderStageBorrow)),
		slog.Float64("reader_identity_seconds", timings.Seconds(db.ReaderStageIdentity)),
		slog.Float64("reader_replay_seconds", timings.Seconds(db.ReaderStageReplay)),
		slog.Float64("business_query_seconds", timings.Seconds(db.ReaderStageBusinessQuery)),
	}
}

// readRouteAttrs returns the closed-set read_route attribute for a stage Done
// line when the impact store recorded a route on observer, or nil when none
// was recorded (#11493).
func readRouteAttrs(observer *impact.ReadRouteObserver) []slog.Attr {
	if route := observer.Route(); route != "" {
		return []slog.Attr{slog.String("read_route", string(route))}
	}
	return nil
}

// Failed emits ONE ERROR-level supply_chain_query.stage_failed event for a
// handler-owned 5xx on this stage (#7546), never for a client cancel, which
// writeStageFailure sends to Canceled instead. It carries the stage, repository,
// the error text bounded to 256 bytes, and the closed-set error_site and
// error_cause classes from classifyReaderFailure. querycontract.WriteError
// never logs, so without this event a 500 left no attributable log line. A nil
// logger makes the call a no-op, like Done.
func (t supplyChainQueryStageTimer) Failed(ctx context.Context, err error) {
	if t.logger == nil || err == nil {
		return
	}
	site, cause := classifyReaderFailure(err)
	t.logger.LogAttrs(
		ctx, slog.LevelError, "supply chain query stage failed",
		telemetry.EventAttr("supply_chain_query.stage_failed"),
		log.Operation(t.operation),
		slog.String("stage", t.stage),
		slog.String("repo_id", t.repoID),
		slog.Float64("duration_seconds", time.Since(t.startedAt).Seconds()),
		slog.String("error", boundedErrorText(err, stageFailedErrorMaxBytes)),
		slog.String("error_site", site),
		slog.String("error_cause", cause),
	)
}

// Canceled emits ONE INFO-level supply_chain_query.stage_canceled event when
// the caller canceled its own request during this stage (#7674). It is the
// stage's terminal line in place of stage_failed, so an operator can tell a
// client walking away from a hung stage without an ERROR page. It carries no
// error text and no error classes. A nil logger makes the call a no-op.
func (t supplyChainQueryStageTimer) Canceled(ctx context.Context) {
	if t.logger == nil {
		return
	}
	t.logger.LogAttrs(
		ctx, slog.LevelInfo, "supply chain query stage canceled",
		telemetry.EventAttr("supply_chain_query.stage_canceled"),
		log.Operation(t.operation),
		slog.String("stage", t.stage),
		slog.String("repo_id", t.repoID),
		slog.Float64("duration_seconds", time.Since(t.startedAt).Seconds()),
	)
}

// writeStageFailure answers a handler-owned failure of timer's stage with the
// route's fixed message (#7674). A client cancel (tracing.ClientCanceled on
// the request context) logs stage_canceled; anything else, including a
// context.Canceled from an inner context on a live request, logs
// stage_failed. tracing.WriteServerFailure then writes 499 or 500 and is the
// only thing that marks the handler span, so the log line and the status
// share one cancel predicate. Call it after querycontract.WriteGraphReadError
// and the route's own 4xx sentinels.
func writeStageFailure(w http.ResponseWriter, r *http.Request, timer supplyChainQueryStageTimer, err error, message string) {
	if tracing.ClientCanceled(r.Context(), err) {
		timer.Canceled(r.Context())
	} else {
		timer.Failed(r.Context(), err)
	}
	tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, message)
}

// boundedErrorText returns err's text cut to at most maxBytes without
// splitting a UTF-8 sequence.
func boundedErrorText(err error, maxBytes int) string {
	text := err.Error()
	if len(text) <= maxBytes {
		return text
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return text[:cut]
}

// classifyReaderFailure reduces an error chain to two closed-set labels that
// never carry error text, so a fixed-text failure such as "PostgreSQL reader
// connection unavailable" still says which cause class produced it (#7546).
// It uses errors.Is and errors.As only, with no driver import.
//
// site is one of reader_stale, reader_unavailable, other. The writer-side and
// topology sentinels (ErrWriterUnavailable, ErrMissingCheckpoint,
// ErrWrongTopology) live in internal/runtime/postgres, which the query layer
// must not import, so they report as other. ErrWrongTopology is also the shared
// db.ErrWrongTopology, but this classifier deliberately leaves it as other.
//
// cause is one of deadline_exceeded, canceled, conn_done, eof, conn_refused,
// conn_reset, net_timeout, sqlstate_<two-character class>, unknown.
func classifyReaderFailure(err error) (site, cause string) {
	if err == nil {
		return "other", "unknown"
	}
	switch {
	case errors.Is(err, db.ErrReaderStale):
		site = "reader_stale"
	case errors.Is(err, db.ErrReaderUnavailable):
		site = "reader_unavailable"
	default:
		site = "other"
	}
	return site, classifyFailureCause(err)
}

func classifyFailureCause(err error) string {
	switch {
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.Is(err, context.DeadlineExceeded):
		return "deadline_exceeded"
	case errors.Is(err, sql.ErrConnDone):
		return "conn_done"
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
		return "eof"
	case errors.Is(err, syscall.ECONNREFUSED):
		return "conn_refused"
	case errors.Is(err, syscall.ECONNRESET):
		return "conn_reset"
	}
	var stateErr interface{ SQLState() string }
	if errors.As(err, &stateErr) {
		if class := sqlStateClass(stateErr.SQLState()); class != "" {
			return "sqlstate_" + class
		}
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return "net_timeout"
	}
	return "unknown"
}

// sqlStateClass returns the two-character SQLSTATE class, or "" when code is
// not a well-formed SQLSTATE, so a malformed value can never reach a log.
func sqlStateClass(code string) string {
	if len(code) < 2 {
		return ""
	}
	for _, c := range code[:2] {
		if (c < '0' || c > '9') && (c < 'A' || c > 'Z') {
			return ""
		}
	}
	return code[:2]
}

// doneReadinessStage closes a readiness_snapshot stage. A failed read answers
// readiness_unavailable without failing the route, so the completion line
// rises to WARN and names the closed-set readiness_unavailable_cause plus the
// bounded error text. A malformed, duplicate, or overflowing source-target
// configuration blocks every readiness read until it is fixed, and this line
// is how an operator tells that from a transient query error.
func doneReadinessStage(ctx context.Context, timer supplyChainQueryStageTimer, err error, evidenceSourceCount int) {
	attrs := []slog.Attr{
		slog.Bool("error", err != nil),
		slog.Int("evidence_source_count", evidenceSourceCount),
	}
	if err == nil {
		timer.Done(ctx, attrs...)
		return
	}
	attrs = append(attrs,
		slog.String("readiness_unavailable_cause", impact.ReadinessUnavailableCause(err)),
		slog.String("readiness_error", boundedErrorText(err, stageFailedErrorMaxBytes)),
	)
	timer.DoneAt(ctx, slog.LevelWarn, attrs...)
}

// donePaginationCountStage closes an aggregate total-count stage used to
// populate canonical pagination metadata. On error, it records the error on the
// active request span and emits a WARN stage-completion event with closed-set
// reader classification before the caller degrades pagination to lower_bound.
func donePaginationCountStage(ctx context.Context, timer supplyChainQueryStageTimer, err error, totalCount int) {
	if err == nil {
		timer.Done(ctx, slog.Bool("error", false), slog.Int("total_count", totalCount))
		return
	}
	site, cause := classifyReaderFailure(err)
	trace.SpanFromContext(ctx).RecordError(err)
	timer.DoneAt(ctx, slog.LevelWarn,
		slog.Bool("error", true),
		slog.String("error_site", site),
		slog.String("error_cause", cause),
		slog.String("count_error", boundedErrorText(err, stageFailedErrorMaxBytes)),
		slog.String("pagination_fallback", string(pagination.AccuracyLowerBound)),
	)
}
