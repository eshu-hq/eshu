// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coreserve

import (
	"errors"
	"net/http"

	"github.com/eshu-hq/eshu/go/internal/cli/support"
)

// MountAnswerQualityScore registers ONLY the POST
// /api/v0/answer-quality/score route on mux by delegating to core's existing
// CLI-support handler through a private inner mux, leaving the other four
// CLI-support routes and core's query routes unmounted. It adds no SQL, graph
// read, auth guard, or telemetry of its own.
//
// The handler is a pure function of the request body: it strictly decodes a
// single JSON object against core's answer-quality evidence schema, rejects
// empty/malformed bodies, invalid evidence, unknown fields, or trailing JSON
// values with 400, rejects request bodies over 1 MiB with 413, answers 200
// with core's scored verdict, and negotiates plain JSON or
// application/eshu.envelope+json via the Accept header. A nil mux returns a
// non-nil error and registers nothing; mounting twice on one mux panics in
// http.ServeMux.
func MountAnswerQualityScore(mux *http.ServeMux) error {
	if mux == nil {
		return errors.New("coreserve: MountAnswerQualityScore requires a non-nil mux")
	}
	inner := http.NewServeMux()
	(&support.Handlers{}).Mount(inner)
	mux.Handle("POST /api/v0/answer-quality/score", inner)
	return nil
}
