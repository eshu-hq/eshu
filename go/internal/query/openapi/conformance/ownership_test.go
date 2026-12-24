// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package conformance

// Route channels in testdata/route_channels.json.
const (
	channelRead     = "read"
	channelMutation = "mutation"
)

// specLessRoutes are the only ownership rows with no OpenAPI operation by
// design: the two browser viewers of the spec itself.
var specLessRoutes = []string{"GET /api/v0/docs", "GET /api/v0/redoc"}
