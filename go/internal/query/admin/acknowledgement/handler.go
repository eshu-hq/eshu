// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package acknowledgement

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"log/slog"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"go.opentelemetry.io/otel/metric"

	apilibadmin "github.com/eshu-hq/eshu/go/apilib/admin"
	"github.com/eshu-hq/eshu/go/internal/governanceaudit"
	"github.com/eshu-hq/eshu/go/internal/query/admin"
	"github.com/eshu-hq/eshu/go/internal/query/admin/audit"
	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/tracing"
	pgstorage "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// Paths of the routes this leaf serves. Mount registers them as literal strings
// because the OpenAPI and route-coverage gates scan the source for HandleFunc
// literals.
const (
	acknowledgeRoute = "/api/v0/admin/collector-failures/acknowledge"
	queryRoute       = "/api/v0/admin/collector-failures/acknowledgements/query"
	listRoute        = "/api/v0/admin/collector-failures/query"
)

// Fixed client-facing messages (#7674). The response body is exactly this
// text: a store error quotes SQL, relation names, hosts, and connection
// settings, so err.Error() never reaches a 5xx body. The cause is recorded on
// the request span.
const (
	acknowledgeFailedMessage = "collector terminal failure acknowledgement failed"
	claimFailedMessage       = "collector terminal failure acknowledgement idempotency claim failed"
	recordFailedMessage      = "collector terminal failure acknowledged but recording its idempotency outcome failed"
	queryFailedMessage       = "collector terminal failure acknowledgement query failed"
	listFailedMessage        = "collector terminal failure query failed"
)

// Outcomes of the acknowledgement counter, a closed set (#8830).
const (
	outcomeAcknowledged = "acknowledged"
	outcomeDuplicate    = "duplicate"
	outcomeRefused      = "refused"
)

// defaultFinalizeTimeout bounds the idempotency finalize and the accepted
// audit append, which run on a context a client cancel cannot abort.
const defaultFinalizeTimeout = 2 * time.Second

// Acknowledger resolves and records acknowledgements and lists them for the
// admin read. pgstorage.TerminalFailureAckStore satisfies it.
type Acknowledger interface {
	ResolveTarget(ctx context.Context, req pgstorage.TerminalFailureAckRequest) (pgstorage.TerminalFailureAckTarget, error)
	Acknowledge(ctx context.Context, req pgstorage.TerminalFailureAckRequest) (pgstorage.TerminalFailureAckResult, error)
	ListTerminalFailureAcks(ctx context.Context, filter pgstorage.TerminalFailureAckListFilter) ([]pgstorage.TerminalFailureAckRecord, error)
	ListTerminalFailures(ctx context.Context, filter pgstorage.TerminalFailureListFilter) (pgstorage.TerminalFailureListPage, error)
}

// Ledger is the replay idempotency ledger (admin_replay_requests) the replay,
// reopen, and recover-generations routes share. The admin Store satisfies it.
type Ledger interface {
	ClaimReplayIdempotency(ctx context.Context, key, fingerprint string, now time.Time, inProgressExpiry time.Duration) (admin.ReplayIdempotencyClaim, error)
	CompleteReplayIdempotency(ctx context.Context, key string, claimedAt time.Time, count int, workItemIDs []string, now time.Time) error
}

// Handler serves the acknowledgement routes.
type Handler struct {
	// Acknowledger writes and reads acknowledgements; nil makes the routes 503.
	Acknowledger Acknowledger
	// Ledger claims and completes the idempotency key; nil makes the write 503.
	Ledger Ledger
	// Audit records one governance audit event per decision. A nil appender
	// disables audit recording; the acknowledgement still proceeds.
	Audit audit.Appender
	// Instruments counts outcomes; nil disables the counter.
	Instruments *telemetry.Instruments
	// Logger defaults to the process default logger.
	Logger *slog.Logger
	// Clock supplies the time of audit events and ledger bookkeeping; nil uses
	// time.Now().UTC().
	Clock func() time.Time
	// FinalizeTimeout bounds the ledger finalize and the accepted audit append
	// that run after the acknowledgement committed. Zero uses 2s.
	FinalizeTimeout time.Duration
	// InProgressExpiry bounds how long an in_progress admin_replay_requests row
	// stays protected before a same-fingerprint retry may atomically reclaim it
	// via claim-time CAS (#11765). Zero uses admin.DefaultInProgressExpiry (1h).
	InProgressExpiry time.Duration
}

func (h *Handler) now() time.Time {
	if h.Clock != nil {
		return h.Clock()
	}
	return time.Now().UTC()
}

func (h *Handler) inProgressExpiry() time.Duration {
	if h.InProgressExpiry > 0 {
		return h.InProgressExpiry
	}
	return admin.DefaultInProgressExpiry
}

func (h *Handler) logger() *slog.Logger {
	if h.Logger != nil {
		return h.Logger
	}
	return slog.Default()
}

// Mount registers the acknowledgement routes on mux.
func (h *Handler) Mount(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/v0/admin/collector-failures/acknowledge", h.acknowledge)
	mux.HandleFunc("POST /api/v0/admin/collector-failures/acknowledgements/query", h.queryAcknowledgements)
	mux.HandleFunc("POST /api/v0/admin/collector-failures/query", h.queryCollectorFailures)
}

// MountAcknowledge registers only POST
// /api/v0/admin/collector-failures/acknowledge, wrapped in
// admin.RequireSharedPrincipal, for a host that does not run core's
// middleware route policy. The two acknowledgement reads stay on Mount.
// Mount stays unguarded and byte-stable for core; never call Mount and
// MountAcknowledge on one mux, because the duplicate pattern panics at
// registration.
func (h *Handler) MountAcknowledge(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/v0/admin/collector-failures/acknowledge", admin.RequireSharedPrincipal(h.acknowledge))
}

// acknowledgeRequest is the operator's body: the failed target, the reason, and
// the idempotency key. The acknowledgement names the newest unresolved failure
// on the scope at the time of the write and stores its observed raw class.
type acknowledgeRequest struct {
	CollectorKind  string `json:"collector_kind"`
	InstanceID     string `json:"instance_id"`
	ScopeID        string `json:"scope_id"`
	Reason         string `json:"reason"`
	IdempotencyKey string `json:"idempotency_key"`
}

func (r *acknowledgeRequest) normalize() {
	r.CollectorKind = strings.TrimSpace(r.CollectorKind)
	r.InstanceID = strings.TrimSpace(r.InstanceID)
	r.ScopeID = strings.TrimSpace(r.ScopeID)
	r.Reason = strings.TrimSpace(r.Reason)
	r.IdempotencyKey = strings.TrimSpace(r.IdempotencyKey)
}

// acknowledge validates the request, authorizes the caller, resolves the
// failure, claims the idempotency key, and records the acknowledgement. It
// follows the reopen contract: every expected refusal happens before the claim,
// so a refused request leaves its key unconsumed for a corrected retry.
func (h *Handler) acknowledge(w http.ResponseWriter, r *http.Request) {
	if h.Acknowledger == nil || h.Ledger == nil {
		querycontract.WriteError(w, http.StatusServiceUnavailable, "collector terminal failure acknowledgement is not configured")
		return
	}
	var req acknowledgeRequest
	if err := querycontract.ReadJSON(r, &req); err != nil {
		querycontract.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	req.normalize()
	authCtx, _ := auth.AuthContextFromContext(r.Context())
	correlationID := audit.SafeCorrelationID(audit.CorrelationID(r))
	scopeHash := ackScopeHash(req.CollectorKind, req.InstanceID, req.ScopeID)

	if req.CollectorKind == "" || req.InstanceID == "" || req.ScopeID == "" ||
		utf8.RuneCountInString(req.Reason) > pgstorage.MaxTerminalFailureAckReasonLength {
		h.refuse(r.Context(), "ack_refused_invalid_request", authCtx, correlationID, scopeHash)
		querycontract.WriteError(w, http.StatusBadRequest,
			"collector_kind, instance_id, and scope_id are required, and reason is at most 512 characters")
		return
	}
	if req.Reason == "" {
		h.refuse(r.Context(), "ack_refused_missing_reason", authCtx, correlationID, scopeHash)
		querycontract.WriteError(w, http.StatusBadRequest, "reason is required and must say why the failure is expected")
		return
	}
	if req.IdempotencyKey == "" {
		h.refuse(r.Context(), "ack_refused_missing_idempotency_key", authCtx, correlationID, scopeHash)
		querycontract.WriteError(w, http.StatusBadRequest, "idempotency_key is required to make acknowledgement safe under retries")
		return
	}
	// Authorization mirrors replay, reopen, and recover-generations: an admin
	// (all-scopes) principal may acknowledge, unauthenticated dev mode
	// (auth.Mode == "") is intentionally open, and a scoped token is denied.
	if authCtx.Mode != "" && !authCtx.AllScopes {
		h.refuse(r.Context(), "ack_refused_unauthorized", authCtx, correlationID, scopeHash)
		querycontract.WriteError(w, http.StatusForbidden, "acknowledging a collector terminal failure requires an admin (all-scopes) token")
		return
	}

	actorClass, actorIDHash := audit.RecoveryActor(authCtx)
	storeReq := pgstorage.TerminalFailureAckRequest{
		CollectorKind: req.CollectorKind, InstanceID: req.InstanceID, ScopeID: req.ScopeID,
		Reason:     req.Reason,
		ActorClass: string(actorClass), ActorIDHash: actorIDHash, CorrelationID: correlationID,
	}

	// Resolve before the claim: an unknown instance or a scope with nothing to
	// acknowledge is an expected, side-effect-free refusal,
	// and refusing it here leaves the idempotency key unconsumed. The store
	// re-resolves authoritatively inside the acknowledgement transaction.
	if _, err := h.Acknowledger.ResolveTarget(r.Context(), storeReq); err != nil {
		h.answerStoreError(w, r, err, false, authCtx, correlationID, scopeHash)
		return
	}

	fingerprint := ackFingerprint(req.CollectorKind, req.InstanceID, req.ScopeID)
	claim, err := h.Ledger.ClaimReplayIdempotency(r.Context(), req.IdempotencyKey, fingerprint, h.now(), h.inProgressExpiry())
	if err != nil {
		// One INSERT ... ON CONFLICT DO NOTHING (plus CAS reclaim if stale):
		// a cancel observed after the claim committed leaves the key
		// in_progress until expiry.
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, claimFailedMessage)
		return
	}
	if !claim.Claimed {
		h.respondDuplicate(w, r, req, claim, fingerprint, authCtx, correlationID, scopeHash)
		return
	}
	if claim.Reclaimed {
		h.countLedgerOutcome(r.Context(), telemetry.AdminReplayLedgerOutcomeExpiredReclaimed)
		h.record(r.Context(), governanceaudit.DecisionAllowed, "ack_idempotency_claim_reclaimed", authCtx, correlationID, scopeHash)
		h.logger().LogAttrs(r.Context(), slog.LevelWarn, "admin idempotency claim reclaimed after expiry",
			telemetry.EventAttr(admin.ReclaimExpiredInProgressEvent),
			slog.String("operation", telemetry.AdminReplayLedgerOperationAcknowledge),
			slog.String("route", r.URL.Path),
			slog.String("correlation_id", correlationID),
			slog.Int64("expiry_seconds", int64(h.inProgressExpiry().Seconds())),
		)
	} else {
		h.countLedgerOutcome(r.Context(), telemetry.AdminReplayLedgerOutcomeClaimed)
	}

	result, err := h.Acknowledger.Acknowledge(r.Context(), storeReq)
	if err != nil {
		// One transaction with a deferred rollback: an error return means
		// rolled back, except a commit-time error or a client cancel that
		// lands while the commit itself runs, where the acknowledgement may be
		// durable. The ledger row stays in_progress either way, so a fresh
		// retry answers 409 and a stale retry after expiry may reclaim (the
		// upsert on (kind, instance, scope) is idempotent).
		h.answerStoreError(w, r, err, true, authCtx, correlationID, scopeHash)
		return
	}

	// The acknowledgement committed: finalize on a context a client cancel
	// cannot abort, so the key never strands in_progress.
	finalizeCtx, cancel := h.finalizeContext(r)
	defer cancel()
	if err := h.Ledger.CompleteReplayIdempotency(finalizeCtx, req.IdempotencyKey, claim.ClaimedAt, 1, encodeOutcome(result), h.now()); err != nil {
		// Only the ledger finalize failed; the row stays in_progress (retry
		// returns 409). Always a server fault, client cancel or not.
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, recordFailedMessage)
		return
	}
	h.count(finalizeCtx, outcomeAcknowledged)
	h.record(finalizeCtx, governanceaudit.DecisionAllowed, "ack_recorded", authCtx, correlationID, scopeHash)
	h.logger().InfoContext(finalizeCtx, "collector terminal failure acknowledged",
		slog.String("outcome", outcomeAcknowledged),
		slog.String("collector_kind", result.CollectorKind),
		slog.String("instance_id", result.InstanceID),
		slog.String("failure_class", result.FailureClass),
	)
	querycontract.WriteJSON(w, http.StatusOK, responseBody("acknowledged", req.IdempotencyKey, result))
}

// respondDuplicate answers a key that was already claimed: a different target
// is a 409, a claim still in progress is a 409, and a completed one replays its
// stored outcome with status duplicate.
func (h *Handler) respondDuplicate(
	w http.ResponseWriter,
	r *http.Request,
	req acknowledgeRequest,
	claim admin.ReplayIdempotencyClaim,
	fingerprint string,
	authCtx auth.AuthContext,
	correlationID string,
	scopeHash string,
) {
	if claim.Fingerprint != "" && claim.Fingerprint != fingerprint {
		h.countLedgerOutcome(r.Context(), telemetry.AdminReplayLedgerOutcomeKeyReuse)
		h.refuse(r.Context(), "ack_idempotency_key_reused", authCtx, correlationID, scopeHash)
		querycontract.WriteError(w, http.StatusConflict, "idempotency_key was already used with a different collector_kind, instance_id, or scope_id")
		return
	}
	if claim.Status != admin.ReplayRequestStatusCompleted {
		h.countLedgerOutcome(r.Context(), telemetry.AdminReplayLedgerOutcomeInProgress)
		querycontract.WriteError(w, http.StatusConflict, "an acknowledgement for this idempotency_key is already in progress")
		return
	}
	h.countLedgerOutcome(r.Context(), telemetry.AdminReplayLedgerOutcomeDuplicate)
	h.count(r.Context(), outcomeDuplicate)
	h.record(r.Context(), governanceaudit.DecisionAllowed, "ack_idempotent_replay", authCtx, correlationID, scopeHash)
	body := map[string]any{"status": "duplicate", "idempotency_key": req.IdempotencyKey}
	if stored, ok := decodeOutcome(claim.WorkItemIDs); ok {
		body = responseBody("duplicate", req.IdempotencyKey, stored)
	}
	querycontract.WriteJSON(w, http.StatusOK, body)
}

// queryAcknowledgements is the admin-only read that returns the operator's
// reason. No status surface returns it. The read lives in apilib/admin so the
// external api serves the same bytes; core adds the all-scopes gate (after the
// body decodes, as it always answered it) and the span record of a store fault.
func (h *Handler) queryAcknowledgements(w http.ResponseWriter, r *http.Request) {
	var store apilibadmin.TerminalFailureAckReader
	if h.Acknowledger != nil {
		store = h.Acknowledger
	}
	apilibadmin.ServeAcknowledgementsQueryGated(w, r, store, markStoreFault(queryFailedMessage), adminOrDevMode)
}

// adminOrDevMode is the all-scopes rule of the operator reads: an admin
// (all-scopes) principal passes, unauthenticated dev mode (auth.Mode == "") is
// intentionally open, and a scoped token is denied.
func adminOrDevMode(r *http.Request) bool {
	authCtx, _ := auth.AuthContextFromContext(r.Context())
	return authCtx.Mode == "" || authCtx.AllScopes
}

// markStoreFault records a store fault on the request span exactly as
// tracing.WriteServerFailure does (error and status, or the client-cancel
// event) and declines the response, so apilib writes the fixed 500 or 499.
func markStoreFault(message string) apilibadmin.StoreErrorHandler {
	return func(_ http.ResponseWriter, r *http.Request, err error) bool {
		tracing.ServerFailureEnvelope(r.Context(), err, message, "")
		return false
	}
}

func (h *Handler) finalizeContext(r *http.Request) (context.Context, context.CancelFunc) {
	timeout := h.FinalizeTimeout
	if timeout <= 0 {
		timeout = defaultFinalizeTimeout
	}
	return context.WithTimeout(context.WithoutCancel(r.Context()), timeout)
}

// count moves the outcome counter once per request. Nil instruments are a
// no-op.
func (h *Handler) count(ctx context.Context, outcome string) {
	if h.Instruments == nil || h.Instruments.CollectorTerminalFailureAcknowledgements == nil {
		return
	}
	h.Instruments.CollectorTerminalFailureAcknowledgements.Add(ctx, 1,
		metric.WithAttributes(telemetry.AttrOutcome(outcome)))
}

func (h *Handler) countLedgerOutcome(ctx context.Context, outcome string) {
	if h.Instruments == nil || h.Instruments.AdminReplayLedgerOutcomes == nil {
		return
	}
	h.Instruments.RecordAdminReplayLedgerOutcome(ctx, telemetry.AdminReplayLedgerOperationAcknowledge, outcome)
}

// refuse counts a refused request and records the denial.
func (h *Handler) refuse(ctx context.Context, reasonCode string, authCtx auth.AuthContext, correlationID, scopeHash string) {
	h.count(ctx, outcomeRefused)
	h.record(ctx, governanceaudit.DecisionDenied, reasonCode, authCtx, correlationID, scopeHash)
}

// record appends one governance audit event for a decision. It never blocks the
// action and carries only the bounded reason code, the actor class, and hashes
// (the actor and the acknowledged target): never the operator's reason, the
// instance, or the scope.
func (h *Handler) record(ctx context.Context, decision governanceaudit.Decision, reasonCode string, authCtx auth.AuthContext, correlationID, scopeHash string) {
	if h.Audit == nil {
		return
	}
	actorClass, actorIDHash := audit.RecoveryActor(authCtx)
	event := governanceaudit.Event{
		Type:               governanceaudit.EventTypeAdminRecoveryAction,
		ActorClass:         actorClass,
		ActorIDHash:        actorIDHash,
		ScopeClass:         governanceaudit.ScopeClassAdmin,
		Decision:           decision,
		ReasonCode:         reasonCode,
		CorrelationID:      correlationID,
		ScopeIDHash:        scopeHash,
		PolicyRevisionHash: authCtx.PolicyRevisionHash,
		OccurredAt:         h.now(),
	}
	appendCtx, cancel := context.WithTimeout(ctx, audit.AppendTimeout)
	defer cancel()
	_ = h.Audit.Append(appendCtx, []governanceaudit.Event{event})
}

// ackFingerprint is the stable, non-sensitive fingerprint of an acknowledgement
// target, so a reused idempotency key with a different target is rejected rather
// than treated as a duplicate.
func ackFingerprint(kind, instance, scope string) string {
	sum := sha256.Sum256([]byte("collector_failure_ack\x00" + kind + "\x00" + instance + "\x00" + scope))
	return hex.EncodeToString(sum[:])
}

// ackScopeHash is the audit hash of an acknowledgement target (kind, instance,
// scope), so an audit row ties to the acknowledged scope without carrying it. A
// request with no scope has no target to hash.
func ackScopeHash(kind, instance, scope string) string {
	if scope == "" {
		return ""
	}
	return audit.IdentityHash(kind + "\x00" + instance + "\x00" + scope)
}

// queryCollectorFailures is the admin-only discovery read: the unresolved
// terminal failures of one collector instance, per scope, with the scope ids the
// acknowledge route accepts. No status surface carries a scope id (it names an
// org, repository, or account, and the status payloads reach callers outside the
// admin gate), so this is how an operator learns which scope to acknowledge. It
// is admin inspection, not a recovery action: no audit event and no ledger. Its
// answer is exactly what the status read counts, because the store builds it
// from the same window, resolved, and cover predicates. limit counts scopes
// (default 100, at most 500) and cursor is the last scope id of the previous page.
// The handler lives in apilib/admin so the external api serves the same bytes.
func (h *Handler) queryCollectorFailures(w http.ResponseWriter, r *http.Request) {
	var store apilibadmin.CollectorFailureStore
	if h.Acknowledger != nil {
		store = h.Acknowledger
	}
	apilibadmin.ServeCollectorFailuresQueryGated(w, r, store, markStoreFault(listFailedMessage), adminOrDevMode)
}
