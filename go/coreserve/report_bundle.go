// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coreserve

import (
	"errors"
	"net/http"

	"github.com/eshu-hq/eshu/go/internal/cli/support"
)

// MountReportBundleCapture registers ONLY the POST
// /api/v0/report/bundle/capture route on mux by delegating to core's existing
// CLI-support handler through a private inner mux, leaving the other four
// CLI-support routes and core's query routes unmounted. It adds no SQL, graph
// read, auth guard, or telemetry of its own.
//
// The handler is a pure function of the request body: it strictly decodes a
// single JSON object (requiring surface, target, and envelope), rejects
// empty/malformed bodies, missing required fields, unknown fields, or trailing
// JSON values with 400, rejects request bodies over 8 MiB with 413, refuses
// targets with embedded credentials or share-safe gate failures with 422
// without echoing secrets, and negotiates plain JSON or
// application/eshu.envelope+json via the Accept header. A nil mux returns a
// non-nil error and registers nothing; mounting twice on one mux panics in
// http.ServeMux.
func MountReportBundleCapture(mux *http.ServeMux) error {
	if mux == nil {
		return errors.New("coreserve: MountReportBundleCapture requires a non-nil mux")
	}
	inner := http.NewServeMux()
	(&support.Handlers{}).Mount(inner)
	mux.Handle("POST /api/v0/report/bundle/capture", inner)
	return nil
}

// MountReportBundleValidate registers ONLY the POST
// /api/v0/report/bundle/validate route on mux by delegating to core's existing
// CLI-support handler through a private inner mux, leaving the other four
// CLI-support routes and core's query routes unmounted. It adds no SQL, graph
// read, auth guard, or telemetry of its own.
//
// The handler is a pure function of the request body: it strictly decodes a
// single JSON object (bundle plus optional require_public), rejects
// empty/malformed bodies, unknown fields, or trailing JSON values with 400,
// rejects request bodies over 1 MiB with 413, answers 200 with a {valid,
// message} verdict for both valid and invalid bundles without echoing secrets,
// and negotiates plain JSON or application/eshu.envelope+json via the Accept
// header. A nil mux returns a non-nil error and registers nothing; mounting
// twice on one mux panics in http.ServeMux.
func MountReportBundleValidate(mux *http.ServeMux) error {
	if mux == nil {
		return errors.New("coreserve: MountReportBundleValidate requires a non-nil mux")
	}
	inner := http.NewServeMux()
	(&support.Handlers{}).Mount(inner)
	mux.Handle("POST /api/v0/report/bundle/validate", inner)
	return nil
}
