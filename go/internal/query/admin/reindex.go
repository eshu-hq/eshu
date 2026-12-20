// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package admin

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/runtime"
)

// reindexScopeWorkspace, the default scope, records the fleet watermark for
// every repository the git ingesters own.
const reindexScopeWorkspace = "workspace"

// reindexAcceptedDetail states the watermark contract the 202 response
// promises (#7620).
const reindexAcceptedDetail = "Reindex recorded. requested_at is the fleet reindex watermark: " +
	"on each sync cycle every git ingester shard forces a full re-parse of each repository whose " +
	"newest activated full generation was ingested before requested_at, within " +
	"ESHU_REPO_RECONCILE_MAX_PER_CYCLE per shard per cycle. The request is satisfied repository by " +
	"repository as those full generations activate; there is no separate completion status."

// reindexRequest is the POST /api/v0/admin/reindex body. Force is a pointer so
// an omitted field defaults to true while an explicit false is rejected.
// Repositories holds the selectors of a repository-scoped request.
type reindexRequest struct {
	Ingester     string   `json:"ingester"`
	Scope        string   `json:"scope"`
	Repositories []string `json:"repositories"`
	Force        *bool    `json:"force"`
}

// reindex records a fleet-wide reindex watermark, or per-repository
// watermarks for a repository-scoped request, and returns them. An optional
// Idempotency-Key header dedupes the request on the shared
// admin_replay_requests ledger and answers a same-key retry with the
// recorded watermarks (#11759); without it the request runs as it always
// has. Either way the accepted audit event follows the upsert.
// POST /api/v0/admin/reindex
func (h *Handler) reindex(w http.ResponseWriter, r *http.Request) {
	req, err := decodeReindexRequest(r)
	if err != nil {
		querycontract.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	if req.Scope == reindexScopeRepository {
		h.reindexRepositories(w, r, req)
		return
	}
	if h.Reindexer == nil {
		querycontract.WriteError(w, http.StatusServiceUnavailable, "reindex handler not configured")
		return
	}
	ma := newMutationAudit(r)
	key, keyed, ok := h.readReindexKey(w, r, ma)
	if !ok {
		return
	}
	var claimedAt time.Time
	if keyed {
		var prior *ReplayIdempotencyClaim
		var proceed bool
		prior, claimedAt, proceed = h.claimIdempotencyKey(w, r, reindexOperation, key, reindexFingerprint(req), ma)
		if !proceed {
			return
		}
		if prior != nil {
			body, err := workspaceReindexReplayBody(*prior, req, key)
			if err != nil {
				// A read of the completed row only: nothing is recorded.
				writeMutationFailure(w, r, err, idempotencyOutcomeUnreadableMessage)
				return
			}
			h.answerIdempotentReplay(w, r, reindexOperation, http.StatusAccepted, body, ma)
			return
		}
	}
	requestedAt, err := h.Reindexer.RequestReindex(r.Context(), req.Ingester)
	if err != nil {
		// One upsert that never lowers the watermark: a cancel observed after
		// it committed answers 499 with the watermark recorded, and a re-run
		// only moves it forward. With a key, the claim stays in_progress until expiry.
		writeMutationFailure(w, r, err, reindexFailedMessage)
		return
	}
	formatted := requestedAt.UTC().Format(time.RFC3339Nano)
	if !h.finishMutation(w, r, reindexOperation, key, claimedAt, 1, []string{formatted}, "reindex_accepted", ma) {
		return
	}

	querycontract.WriteJSON(w, http.StatusAccepted, withKey(workspaceReindexBody(req, formatted), key))
}

// readReindexKey reads the optional Idempotency-Key of either reindex scope.
// A keyed request needs the admin store that holds the ledger: without it
// the answer is 503, never a silent drop of the key.
func (h *Handler) readReindexKey(w http.ResponseWriter, r *http.Request, ma mutationAudit) (string, bool, bool) {
	key, keyed, ok := h.readIdempotencyKey(w, r, reindexOperation, ma)
	if ok && keyed && h.Store == nil {
		querycontract.WriteError(w, http.StatusServiceUnavailable, "admin store not configured")
		return "", false, false
	}
	return key, keyed, ok
}

// decodeReindexRequest decodes and validates the reindex body, filling the
// defaults. Unknown fields and trailing values are rejected so the retired
// workspace {scope, path, action} body fails instead of being accepted and
// ignored.
func decodeReindexRequest(r *http.Request) (reindexRequest, error) {
	var req reindexRequest
	if r.Body == nil {
		return req, errors.New("request body is required")
	}
	defer func() { _ = r.Body.Close() }()
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&req); err != nil {
		return req, fmt.Errorf("invalid JSON: %w", err)
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return req, errors.New("invalid JSON: unexpected trailing data after the request object")
	}
	if req.Ingester == "" {
		req.Ingester = runtime.ReindexIngesterRepository
	}
	if req.Ingester != runtime.ReindexIngesterRepository {
		return req, fmt.Errorf("ingester must be %q: only the git repository ingesters honor reindex requests", runtime.ReindexIngesterRepository)
	}
	if req.Scope == "" {
		req.Scope = reindexScopeWorkspace
	}
	switch req.Scope {
	case reindexScopeWorkspace:
		if req.Repositories != nil {
			return req, fmt.Errorf("repositories requires scope %q; scope %q reindexes every repository", reindexScopeRepository, reindexScopeWorkspace)
		}
	case reindexScopeRepository:
		if err := validateReindexRepositories(req.Repositories); err != nil {
			return req, err
		}
	default:
		return req, fmt.Errorf("scope must be %q or %q", reindexScopeWorkspace, reindexScopeRepository)
	}
	if req.Force != nil && !*req.Force {
		return req, errors.New("force must be true or omitted: a reindex always forces a full re-parse")
	}
	return req, nil
}

// validateReindexRepositories bounds a repository-scoped request to 1 to
// maxReindexRepositories selectors, none blank.
func validateReindexRepositories(selectors []string) error {
	if len(selectors) == 0 || len(selectors) > maxReindexRepositories {
		return fmt.Errorf("scope %q requires repositories with 1 to %d selectors, got %d", reindexScopeRepository, maxReindexRepositories, len(selectors))
	}
	for i, selector := range selectors {
		if strings.TrimSpace(selector) == "" {
			return fmt.Errorf("repositories[%d] is blank", i)
		}
	}
	return nil
}
