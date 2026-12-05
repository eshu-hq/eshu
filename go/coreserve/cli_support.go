// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coreserve

import (
	"net/http"

	"github.com/eshu-hq/eshu/go/internal/cli/support"
)

// MountServiceReportCompose registers ONLY the POST
// /api/v0/service/report/compose route on mux through core's existing
// CLI-support handler, leaving the other four CLI-support routes and core's
// query routes unmounted. It adds no SQL, auth guard, or telemetry of its
// own.
//
// The handler is a pure function of the request body: it strictly decodes a
// single JSON object (requiring dossier and accepting optional truth,
// supply_chain, and supply_chain_truth), rejects unknown fields, trailing
// JSON values, or a missing dossier with 400, rejects request bodies over 1
// MiB with 413, and negotiates plain JSON or application/eshu.envelope+json
// via the Accept header. A nil mux returns core's error and registers
// nothing; mounting twice on one mux panics in http.ServeMux.
func MountServiceReportCompose(mux *http.ServeMux) error {
	return support.MountServiceReportCompose(mux) //nolint:wrapcheck // identity forwarder: callers get core's error unchanged.
}
