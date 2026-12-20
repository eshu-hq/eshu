// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package admin

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/governanceaudit"
	"github.com/eshu-hq/eshu/go/internal/query/admin/audit"
	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// idempotencyKeyHeader carries the optional client-stable key of a
// backfill, dead-letter, skip, or reindex request (#11759). Absent, the
// request runs as it always has. Present, it dedupes on the
// admin_replay_requests ledger that replay, reopen, and acknowledge share.
const idempotencyKeyHeader = "Idempotency-Key"

// maxIdempotencyKeyBytes bounds a header key, so an oversized value is a 400
// instead of a ledger primary-key insert failure.
const maxIdempotencyKeyBytes = 255

// Client-facing answers of the keyed path. Each echoes no caller input.
const (
	invalidIdempotencyKeyMessage    = "Idempotency-Key must be a single value of 1 to 255 visible ASCII characters"
	idempotencyKeyReusedMessage     = "Idempotency-Key was already used with a different request"
	idempotencyKeyInProgressMessage = "a request for this Idempotency-Key is already in progress"
)

// errInvalidIdempotencyKey reports a present Idempotency-Key header that is
// not exactly one value of 1 to 255 visible ASCII bytes after trimming.
var errInvalidIdempotencyKey = errors.New("invalid Idempotency-Key header")

// keyedOperation names one of the four mutations that accept the optional
// Idempotency-Key: its audit reason-code prefix, its operation name in the
// finalize-after-cancel log, its fixed claim and record failure text, and
// whether a stale in_progress row may be reclaimed via claim-time CAS (#11765).
type keyedOperation struct {
	reasonPrefix        string
	logName             string
	claimFailedMessage  string
	recordFailedMessage string
	// allowReclaim is false for backfill: fact_backfill_requests is insert-only
	// with a freshly generated backfill_request_id per call, and
	// RequestBackfillKeyed commits the ledger claim and backfill insert in one
	// transaction (#11778). An in_progress backfill row in Postgres therefore
	// only exists when the backfill row already committed and only the
	// post-commit finalize failed; reclaiming it would insert a duplicate row.
	allowReclaim bool
}

var (
	backfillOperation   = keyedOperation{"backfill", "backfill", backfillClaimFailedMessage, backfillRecordFailedMessage, false}
	deadLetterOperation = keyedOperation{"dead_letter", "dead-letter", deadLetterClaimFailedMessage, deadLetterRecordFailedMessage, true}
	skipOperation       = keyedOperation{"skip", "skip", skipClaimFailedMessage, skipRecordFailedMessage, true}
	reindexOperation    = keyedOperation{"reindex", "reindex", reindexClaimFailedMessage, reindexRecordFailedMessage, true}
)

// mutationAudit is the caller identity every audit event of one request
// carries.
type mutationAudit struct {
	authCtx       auth.AuthContext
	correlationID string
}

// newMutationAudit reads the auth context and the sanitized correlation id.
func newMutationAudit(r *http.Request) mutationAudit {
	authCtx, _ := auth.AuthContextFromContext(r.Context())
	return mutationAudit{authCtx: authCtx, correlationID: audit.SafeCorrelationID(audit.CorrelationID(r))}
}

// parseIdempotencyKey reads the optional Idempotency-Key header. present is
// false only when the header field is absent; a present header that is
// blank, repeated, longer than 255 bytes, or holds a byte outside 0x21-0x7E
// returns errInvalidIdempotencyKey, never a silent keyless fall back.
func parseIdempotencyKey(header http.Header) (key string, present bool, err error) {
	values := header.Values(idempotencyKeyHeader)
	if len(values) == 0 {
		return "", false, nil
	}
	if len(values) != 1 {
		return "", true, errInvalidIdempotencyKey
	}
	key = strings.TrimSpace(values[0])
	if key == "" || len(key) > maxIdempotencyKeyBytes {
		return "", true, errInvalidIdempotencyKey
	}
	for i := 0; i < len(key); i++ {
		if key[i] < 0x21 || key[i] > 0x7e {
			return "", true, errInvalidIdempotencyKey
		}
	}
	return key, true, nil
}

// readIdempotencyKey parses the header for op. An invalid key is refused
// with 400 and a deny audit event before any side effect, and ok is false.
// keyed is false for a request that sent no header.
func (h *Handler) readIdempotencyKey(
	w http.ResponseWriter, r *http.Request, op keyedOperation, ma mutationAudit,
) (key string, keyed bool, ok bool) {
	key, keyed, err := parseIdempotencyKey(r.Header)
	if err != nil {
		h.recordRecoveryAction(r.Context(), governanceaudit.DecisionDenied, op.reasonPrefix+"_refused_invalid_idempotency_key", ma.authCtx, ma.correlationID)
		querycontract.WriteError(w, http.StatusBadRequest, invalidIdempotencyKeyMessage)
		return "", false, false
	}
	return key, keyed, true
}

// claimIdempotencyKey claims key on the shared ledger in one autocommit
// INSERT ... ON CONFLICT DO NOTHING. It returns proceed with a nil prior
// when this request won the claim and must run the mutation, and proceed
// with the recorded claim when the key already completed for the same
// request, so the caller answers the replay. Otherwise it answered the
// request itself: the claim failed, the key was used for a different
// request (409 plus a deny event), or the first request has not finalized
// (409, no event, as replay).
type keyedBackfillStore interface {
	RequestBackfillKeyed(
		ctx context.Context,
		key, fingerprint string,
		now time.Time,
		input BackfillInput,
	) (ReplayIdempotencyClaim, *BackfillRequest, error)
}

func (h *Handler) claimOrRunBackfill(
	w http.ResponseWriter, r *http.Request, key string, input BackfillInput, ma mutationAudit,
) (row *BackfillRequest, prior *ReplayIdempotencyClaim, claimedAt time.Time, proceed bool) {
	fingerprint := backfillFingerprint(input)
	if atomicStore, ok := h.Store.(keyedBackfillStore); ok {
		claim, inserted, err := atomicStore.RequestBackfillKeyed(r.Context(), key, fingerprint, h.now(), input)
		if err != nil {
			if !claim.Claimed {
				writeMutationFailure(w, r, err, backfillClaimFailedMessage)
				return nil, nil, time.Time{}, false
			}
			h.writeBackfillFailure(w, r, err, ma)
			return nil, nil, time.Time{}, false
		}
		if !claim.Claimed {
			prior, ok := h.classifyClaimOutcome(w, r, backfillOperation, claim, fingerprint, ma)
			return nil, prior, time.Time{}, ok
		}
		h.recordReplayLedgerOutcome(r.Context(), backfillOperation.reasonPrefix, telemetry.AdminReplayLedgerOutcomeClaimed)
		return inserted, nil, claim.ClaimedAt, true
	}
	prior, claimedAt, ok := h.claimIdempotencyKey(w, r, backfillOperation, key, fingerprint, ma)
	return nil, prior, claimedAt, ok
}

func (h *Handler) recordReplayLedgerOutcome(ctx context.Context, operation, outcome string) {
	if h.Instruments == nil || h.Instruments.AdminReplayLedgerOutcomes == nil {
		return
	}
	h.Instruments.RecordAdminReplayLedgerOutcome(ctx, operation, outcome)
}

func (h *Handler) recordClaimedLedgerOutcome(
	r *http.Request,
	operation, auditReasonPrefix string,
	claim ReplayIdempotencyClaim,
	authCtx auth.AuthContext,
	correlationID string,
) {
	if claim.Reclaimed {
		h.recordReplayLedgerOutcome(r.Context(), operation, telemetry.AdminReplayLedgerOutcomeExpiredReclaimed)
		h.recordRecoveryAction(r.Context(), governanceaudit.DecisionAllowed, auditReasonPrefix+"_idempotency_claim_reclaimed", authCtx, correlationID)
		logReclaimedIdempotencyClaim(r, operation, correlationID, h.inProgressExpiry())
		return
	}
	h.recordReplayLedgerOutcome(r.Context(), operation, telemetry.AdminReplayLedgerOutcomeClaimed)
}

func (h *Handler) claimIdempotencyKey(
	w http.ResponseWriter, r *http.Request, op keyedOperation, key, fingerprint string, ma mutationAudit,
) (prior *ReplayIdempotencyClaim, claimedAt time.Time, proceed bool) {
	var expiry time.Duration
	if op.allowReclaim {
		expiry = h.inProgressExpiry()
	}
	claim, err := h.Store.ClaimReplayIdempotency(r.Context(), key, fingerprint, h.now(), expiry)
	if err != nil {
		// One INSERT ... ON CONFLICT DO NOTHING and, for a loser, one
		// SELECT (plus one CAS UPDATE if stale and reclaimable): a cancel
		// observed after the insert committed leaves the key in_progress
		// with nothing mutated, so a fresh retry answers 409 and a stale
		// retry after expiry may reclaim (except backfill, which never
		// reclaims).
		writeMutationFailure(w, r, err, op.claimFailedMessage)
		return nil, time.Time{}, false
	}
	if claim.Claimed {
		h.recordClaimedLedgerOutcome(r, op.reasonPrefix, op.reasonPrefix, claim, ma.authCtx, ma.correlationID)
		return nil, claim.ClaimedAt, true
	}
	prior, proceed = h.classifyClaimOutcome(w, r, op, claim, fingerprint, ma)
	return prior, time.Time{}, proceed
}

func (h *Handler) classifyClaimOutcome(
	w http.ResponseWriter, r *http.Request, op keyedOperation, claim ReplayIdempotencyClaim, fingerprint string, ma mutationAudit,
) (prior *ReplayIdempotencyClaim, proceed bool) {
	if claim.Fingerprint != "" && claim.Fingerprint != fingerprint {
		h.recordReplayLedgerOutcome(r.Context(), op.reasonPrefix, telemetry.AdminReplayLedgerOutcomeKeyReuse)
		h.recordRecoveryAction(r.Context(), governanceaudit.DecisionDenied, op.reasonPrefix+"_idempotency_key_reused", ma.authCtx, ma.correlationID)
		querycontract.WriteError(w, http.StatusConflict, idempotencyKeyReusedMessage)
		return nil, false
	}
	// An empty status means the row vanished between the conflicting claim
	// and the read; fail closed instead of reporting a false duplicate.
	if claim.Status != ReplayRequestStatusCompleted {
		h.recordReplayLedgerOutcome(r.Context(), op.reasonPrefix, telemetry.AdminReplayLedgerOutcomeInProgress)
		querycontract.WriteError(w, http.StatusConflict, idempotencyKeyInProgressMessage)
		return nil, false
	}
	h.recordReplayLedgerOutcome(r.Context(), op.reasonPrefix, telemetry.AdminReplayLedgerOutcomeDuplicate)
	return &claim, true
}

// answerIdempotentReplay answers a completed key's recorded outcome with an
// allowed replay audit event.
func (h *Handler) answerIdempotentReplay(
	w http.ResponseWriter, r *http.Request, op keyedOperation, status int, body map[string]any, ma mutationAudit,
) {
	h.recordRecoveryAction(r.Context(), governanceaudit.DecisionAllowed, op.reasonPrefix+"_idempotent_replay", ma.authCtx, ma.correlationID)
	querycontract.WriteJSON(w, status, body)
}

// finishMutation runs the post-commit steps of a committed mutation on the
// finalize context, which a client cancel cannot abort and
// Handler.FinalizeTimeout bounds: with a key, the ledger finalize (one
// autocommit UPDATE by primary key) and the finalize-after-cancel log; then,
// keyed or not, the accepted audit event. A failed finalize answers 500
// through writeFinalizeFailure with no accepted event and leaves the key
// in_progress, and finishMutation returns false. key is empty for a keyless
// request.
func (h *Handler) finishMutation(
	w http.ResponseWriter, r *http.Request, op keyedOperation, key string, claimedAt time.Time,
	count int, outcome []string, acceptedReason string, ma mutationAudit,
) bool {
	finalizeCtx, cancel := h.finalizeContext(r)
	defer cancel()
	if key != "" {
		if err := h.Store.CompleteReplayIdempotency(finalizeCtx, key, claimedAt, count, outcome, h.now()); err != nil {
			// The mutation applied; only its ledger record failed (or the
			// claim was displaced by a reclaimer). This is always a 500.
			writeFinalizeFailure(w, r, finalizeCtx, err, op.recordFailedMessage)
			return false
		}
		logFinalizeAfterClientCancel(r, finalizeCtx, op.logName, ma.correlationID)
	}
	h.recordRecoveryAction(finalizeCtx, governanceaudit.DecisionAllowed, acceptedReason, ma.authCtx, ma.correlationID)
	return true
}

// withKey adds the keyed first-answer fields to body; a keyless body is
// returned unchanged.
func withKey(body map[string]any, key string) map[string]any {
	if key != "" {
		body["idempotency_key"] = key
		body["duplicate"] = false
	}
	return body
}

// keyedFingerprint is the hex sha256 of the canonical JSON encoding of a
// fixed-field struct that starts with the operation name. JSON escapes every
// separator byte, so values holding commas or newlines stay unambiguous,
// and the decoded request strings it encodes are already valid UTF-8.
func keyedFingerprint(fields any) string {
	// Marshal cannot fail for the string, int, and string-slice fields the
	// fingerprint structs below hold.
	encoded, _ := json.Marshal(fields)
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:])
}

// backfillFingerprint covers every input a backfill row persists.
func backfillFingerprint(in BackfillInput) string {
	return keyedFingerprint(struct {
		Operation    string `json:"operation"`
		ScopeID      string `json:"scope_id"`
		GenerationID string `json:"generation_id"`
		OperatorNote string `json:"operator_note"`
	}{"backfill", in.ScopeID, in.GenerationID, in.OperatorNote})
}

// deadLetterFingerprint covers every selector and the note. work_item_ids
// stay untrimmed, as the store matches them, and are sorted on a copy.
func deadLetterFingerprint(f DeadLetterFilter) string {
	ids := slices.Clone(f.WorkItemIDs)
	slices.Sort(ids)
	return keyedFingerprint(struct {
		Operation    string   `json:"operation"`
		WorkItemIDs  []string `json:"work_item_ids"`
		ScopeID      string   `json:"scope_id"`
		Stage        string   `json:"stage"`
		FailureClass string   `json:"failure_class"`
		Limit        int      `json:"limit"`
		OperatorNote string   `json:"operator_note"`
	}{"dead_letter", ids, f.ScopeID, f.Stage, f.FailureClass, f.Limit, f.OperatorNote})
}

// skipFingerprint covers the repository selector and the note.
func skipFingerprint(repositoryID, operatorNote string) string {
	return keyedFingerprint(struct {
		Operation    string `json:"operation"`
		RepositoryID string `json:"repository_id"`
		OperatorNote string `json:"operator_note"`
	}{"skip", repositoryID, operatorNote})
}

// reindexFingerprint covers the ingester, the scope, and the repository
// selectors trimmed, sorted, and deduplicated, since order and repeats do
// not change which watermarks are recorded.
func reindexFingerprint(req reindexRequest) string {
	var selectors []string
	for _, selector := range req.Repositories {
		selectors = append(selectors, strings.TrimSpace(selector))
	}
	slices.Sort(selectors)
	return keyedFingerprint(struct {
		Operation    string   `json:"operation"`
		Ingester     string   `json:"ingester"`
		Scope        string   `json:"scope"`
		Repositories []string `json:"repositories"`
	}{"reindex", req.Ingester, req.Scope, slices.Compact(selectors)})
}
