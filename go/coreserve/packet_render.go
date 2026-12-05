// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coreserve

import (
	"net/http"

	packetrender "github.com/eshu-hq/eshu/go/internal/cli/support/packet/render"
)

// MountInvestigationPacketRender registers ONLY the POST
// /api/v0/investigation/packet/render route on mux through core's existing
// stateless packet renderer, leaving every other CLI-support and query route
// unmounted. It adds no SQL, graph read, auth guard, or telemetry of its own.
//
// The handler is a pure function of the request body: it strictly decodes a
// single JSON object (requiring packet.packet_id and accepting optional
// format: json, markdown, or html), rejects unknown fields, trailing JSON
// values, missing packet_id, or unsupported format with 400, rejects request
// bodies over 1 MiB with 413, and writes raw rendered bytes with the format's
// Content-Type. A nil mux returns core's error and registers nothing;
// mounting twice on one mux panics in http.ServeMux.
func MountInvestigationPacketRender(mux *http.ServeMux) error {
	return packetrender.Mount(mux) //nolint:wrapcheck // identity forwarder: callers get core's error unchanged.
}
