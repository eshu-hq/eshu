// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package admin

import (
	"net/http"

	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

// Fixed answers of RequireSharedPrincipal.
const (
	sharedPrincipalUnconfiguredMessage = "admin mutation authorization context is not configured"
	sharedPrincipalRequiredMessage     = "this admin mutation requires the shared admin token"
)

// RequireSharedPrincipal admits a request only when its context carries the
// shared admin principal: Mode auth.AuthModeShared with AllScopes. It wraps
// a per-route admin mutation mount for a host that does not run core's
// middleware route policy, which is what keeps scoped callers out of those
// handlers in core.
//
// A request with no auth context, or one whose Mode is empty, answers 503
// with a fixed detail: the host did not wire authentication, which is a
// configuration fault, not a client credential problem. Any other principal
// (a scoped token, a browser session, or a shared context without
// AllScopes) answers 403. The guard reads only the context: it runs before
// the body is read and before any store call or audit append, and it emits
// no telemetry of its own.
func RequireSharedPrincipal(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		authCtx, ok := auth.AuthContextFromContext(r.Context())
		if !ok || authCtx.Mode == "" {
			querycontract.WriteError(w, http.StatusServiceUnavailable, sharedPrincipalUnconfiguredMessage)
			return
		}
		if authCtx.Mode != auth.AuthModeShared || !authCtx.AllScopes {
			querycontract.WriteError(w, http.StatusForbidden, sharedPrincipalRequiredMessage)
			return
		}
		next(w, r)
	}
}

// The per-route mounts below register one admin mutation each, wrapped in
// RequireSharedPrincipal, for a host that serves a chosen subset of the
// admin family. Mount stays unguarded and byte-stable for core, which
// authorizes through its middleware route policy. Never call Mount and a
// per-route mount on one mux: the duplicate pattern panics at registration.

// MountRefinalize registers POST /api/v0/admin/refinalize behind
// RequireSharedPrincipal.
func (h *Handler) MountRefinalize(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/v0/admin/refinalize", RequireSharedPrincipal(h.refinalize))
}

// MountRecoverGenerations registers POST /api/v0/admin/recover-generations
// behind RequireSharedPrincipal.
func (h *Handler) MountRecoverGenerations(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/v0/admin/recover-generations", RequireSharedPrincipal(h.recoverGenerations))
}

// MountReplay registers POST /api/v0/admin/replay behind
// RequireSharedPrincipal.
func (h *Handler) MountReplay(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/v0/admin/replay", RequireSharedPrincipal(h.replay))
}

// MountReopen registers POST /api/v0/admin/reopen behind
// RequireSharedPrincipal.
func (h *Handler) MountReopen(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/v0/admin/reopen", RequireSharedPrincipal(h.reopen))
}

// MountRetireUnclaimedWorkflowItems registers
// POST /api/v0/admin/workflow-retire-unclaimed behind RequireSharedPrincipal.
func (h *Handler) MountRetireUnclaimedWorkflowItems(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/v0/admin/workflow-retire-unclaimed", RequireSharedPrincipal(h.retireUnclaimedWorkflowItems))
}

// MountDeadLetter registers POST /api/v0/admin/dead-letter behind
// RequireSharedPrincipal.
func (h *Handler) MountDeadLetter(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/v0/admin/dead-letter", RequireSharedPrincipal(h.deadLetter))
}

// MountSkip registers POST /api/v0/admin/skip behind RequireSharedPrincipal.
func (h *Handler) MountSkip(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/v0/admin/skip", RequireSharedPrincipal(h.skip))
}

// MountBackfill registers POST /api/v0/admin/backfill behind
// RequireSharedPrincipal.
func (h *Handler) MountBackfill(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/v0/admin/backfill", RequireSharedPrincipal(h.backfill))
}

// MountReindex registers POST /api/v0/admin/reindex behind
// RequireSharedPrincipal. It covers both the fleet and the repository scope
// of the route.
func (h *Handler) MountReindex(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/v0/admin/reindex", RequireSharedPrincipal(h.reindex))
}

// MountCloseNVDBaselineTrip registers POST /api/v0/admin/nvd-baseline-trip/close
// behind RequireSharedPrincipal.
func (h *Handler) MountCloseNVDBaselineTrip(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/v0/admin/nvd-baseline-trip/close", RequireSharedPrincipal(h.closeNVDBaselineTrip))
}

// MountPauseNVDBaseline registers POST /api/v0/admin/nvd-baseline/pause
// behind RequireSharedPrincipal.
func (h *Handler) MountPauseNVDBaseline(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/v0/admin/nvd-baseline/pause", RequireSharedPrincipal(h.pauseNVDBaseline))
}

// MountResumeNVDBaseline registers POST /api/v0/admin/nvd-baseline/resume
// behind RequireSharedPrincipal.
func (h *Handler) MountResumeNVDBaseline(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/v0/admin/nvd-baseline/resume", RequireSharedPrincipal(h.resumeNVDBaseline))
}

// MountNVDBaselineStatus registers GET /api/v0/admin/nvd-baseline/status
// behind RequireSharedPrincipal.
func (h *Handler) MountNVDBaselineStatus(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v0/admin/nvd-baseline/status", RequireSharedPrincipal(h.nvdBaselineStatus))
}
