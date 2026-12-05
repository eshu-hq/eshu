// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coreserve

import (
	"log/slog"
	"net/http"

	"github.com/eshu-hq/eshu/go/internal/askwiring"
	"github.com/eshu-hq/eshu/go/internal/status"
)

// AskDeps carries the inputs BuildAsk needs to wire POST /api/v0/ask through
// core's askwiring constructor.
//
// InProcessHandler is required whenever Ask is enabled (ESHU_ASK_ENABLED=true
// with an agent_reasoning provider profile): it is the fully-mounted
// application handler through which core's Ask engine dispatches inner
// read-only MCP tool calls in-process, and leaving it nil when Ask is enabled
// will panic on tool dispatch. A nil InProcessHandler is safe only when Ask
// stays disabled (default-off 503).
//
// Getenv (nil reads as an empty environment, default-off), APIKey (forwarded
// to askwiring.BuildAskHandler for parity; HTTP POST /api/v0/ask calls always
// reauthenticate inner reads with the caller's request credentials and never
// fall back to APIKey), and Logger (nil falls back to slog.Default) are
// optional.
type AskDeps struct {
	Getenv           func(string) string
	InProcessHandler http.Handler
	APIKey           string
	Logger           *slog.Logger
}

// AskResult bundles the mounted POST /api/v0/ask handler with core's
// readiness and governed answer-narration posture derived from the same
// BuildAsk call.
type AskResult struct {
	// Handler serves ONLY POST /api/v0/ask through a dedicated http.ServeMux
	// mounted with core's ask.Handler, preserving exact-path method matching
	// (405 for non-POST, 404 for trailing slash or foreign paths).
	Handler http.Handler

	adapterReady     bool
	narrationPosture func() status.AnswerNarrationStatus
}

// AdapterReady reports whether core constructed the Ask provider adapter and
// engine for this wiring.
func (r AskResult) AdapterReady() bool {
	return r.adapterReady
}

// NarrationPosture returns core's governed answer-narration posture resolver,
// directly assignable to CoreServeDeps.NarrationPosture without importing any
// internal package.
func (r AskResult) NarrationPosture() func() status.AnswerNarrationStatus {
	return r.narrationPosture
}

// BuildAsk constructs core's Ask handler for POST /api/v0/ask, derives the
// governed answer-narration posture from AdapterReady, installs that posture
// on the engine so callers cannot omit it, and mounts core's handler on a
// dedicated http.ServeMux.
//
// It delegates to internal/askwiring without adding middleware, auth, or HTTP
// client overrides of its own. When Ask is disabled or no usable
// agent_reasoning provider profile is configured, AdapterReady is false and
// POST /api/v0/ask answers core's default-off 503 unavailable response.
func BuildAsk(deps AskDeps) AskResult {
	getenv := deps.Getenv
	if getenv == nil {
		getenv = func(string) string { return "" }
	}
	logger := deps.Logger
	if logger == nil {
		logger = slog.Default()
	}
	res := askwiring.BuildAskHandler(getenv, deps.InProcessHandler, deps.APIKey, logger)
	ready := res.AdapterReady()
	posture := askwiring.BuildNarrationPosture(getenv, ready)
	res.SetPosture(posture)

	mux := http.NewServeMux()
	res.Handler.Mount(mux)

	return AskResult{
		Handler:          mux,
		adapterReady:     ready,
		narrationPosture: posture,
	}
}
