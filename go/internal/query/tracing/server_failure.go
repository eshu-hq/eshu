// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tracing

import (
	"context"
	"errors"
	"net/http"

	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

// ClientCanceledEvent is the span event a server-failure helper adds, with no
// attributes and no error text, when the caller canceled its own request. It
// replaces the exception event and Error status a server fault records, so a
// client walking away never reads as a backend failure on the span.
const ClientCanceledEvent = "eshu.request.client_canceled"

// WriteServerFailure answers a server-side read failure with a fixed body.
//
// message is the only text the client sees: never pass err.Error() or a
// string formatted with err, because backend errors quote SQL, Cypher, hosts,
// and credentials. status is http.StatusInternalServerError or
// http.StatusGatewayTimeout (a route's own read budget ran out); any other
// value answers 500. A server fault records err on the request span (the
// exception event) and sets the span status to Error with message as its
// description.
//
// A client cancel answers querycontract.StatusClientClosedRequest (499)
// instead, with the same fixed body: the span status stays unset, err is not
// recorded, and only ClientCanceledEvent is added. It counts as a client
// cancel only when err wraps context.Canceled AND r.Context() itself is
// canceled; a context.Canceled from some inner context on a live request is
// still a server fault.
//
// Call it last, after the route's own 503 verdicts,
// tracing.WriteGraphReadError, and the route's own 400 sentinels.
func WriteServerFailure(w http.ResponseWriter, r *http.Request, err error, status int, message string) {
	status = markServerFailure(r.Context(), err, status, message)
	querycontract.WriteError(w, status, message)
}

// WriteGraphReadError delegates HTTP contract mapping and writing to
// querycontract.WriteGraphReadError and records a shared-snapshot export
// refusal (querycontract.IsSnapshotExportRefused) on the active request span
// with Error status, keeping OpenTelemetry out of querycontract (#7957, #12136).
func WriteGraphReadError(w http.ResponseWriter, r *http.Request, err error, capability string) bool {
	if !querycontract.WriteGraphReadError(w, r, err, capability) {
		return false
	}
	if querycontract.IsSnapshotExportRefused(err) {
		span := trace.SpanFromContext(r.Context())
		span.RecordError(err)
		span.SetStatus(codes.Error, querycontract.SnapshotExportUnqualifiedReason)
	}
	return true
}

// ServerFailureEnvelope is WriteServerFailure for a seam that returns an
// envelope to its caller instead of writing the response. It returns 500, or
// querycontract.StatusClientClosedRequest for a client cancel of ctx, with an
// internal_error envelope whose Message is message and whose Capability is
// capability. It marks ctx's span exactly as WriteServerFailure marks the
// request span, so every caller of the seam, HTTP or in-process, gets the same
// signal.
func ServerFailureEnvelope(ctx context.Context, err error, message, capability string) (int, *querycontract.ErrorEnvelope) {
	status := markServerFailure(ctx, err, http.StatusInternalServerError, message)
	return status, &querycontract.ErrorEnvelope{
		Code:       querycontract.ErrorCodeInternalError,
		Message:    message,
		Capability: capability,
	}
}

// ClientCanceled reports whether err is the caller walking away from its own
// request: errors.Is(err, context.Canceled) && errors.Is(ctx.Err(),
// context.Canceled), where ctx is the request context. A context.Canceled
// from some inner context on a live request is a server fault, not a client
// cancel. WriteServerFailure answers 499 exactly when this holds, so a caller
// that also logs on it keeps its log decision and the status in step.
func ClientCanceled(ctx context.Context, err error) bool {
	return errors.Is(err, context.Canceled) && errors.Is(ctx.Err(), context.Canceled)
}

// markServerFailure records the failure on ctx's span and returns the status
// to answer: 499 for a client cancel, otherwise status (504 kept, anything
// else 500).
func markServerFailure(ctx context.Context, err error, status int, message string) int {
	span := trace.SpanFromContext(ctx)
	if ClientCanceled(ctx, err) {
		span.AddEvent(ClientCanceledEvent)
		return querycontract.StatusClientClosedRequest
	}
	span.RecordError(err)
	span.SetStatus(codes.Error, message)
	if status != http.StatusGatewayTimeout {
		return http.StatusInternalServerError
	}
	return status
}

// CapturedResponse holds an HTTP response already produced and buffered by an
// inner query handler (such as readcache middleware singleflight replay).
type CapturedResponse struct {
	Status int
	Header http.Header
	Body   []byte
}

// ReplayCapturedResponse writes a response already produced and buffered by an
// inner query handler. It lives in tracing so the #7674 direct server-status
// guard stays intact while inner handlers remain guarded on every status they emit.
func ReplayCapturedResponse(w http.ResponseWriter, r *http.Request, resp *CapturedResponse) {
	if resp == nil || resp.Status <= 0 {
		WriteServerFailure(w, r, errors.New("captured response missing status"), http.StatusInternalServerError, http.StatusText(http.StatusInternalServerError))
		return
	}
	for k, vals := range resp.Header {
		for _, v := range vals {
			w.Header().Add(k, v)
		}
	}
	w.WriteHeader(resp.Status)
	if len(resp.Body) > 0 {
		_, _ = w.Write(resp.Body)
	}
}
