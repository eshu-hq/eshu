// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"context"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
)

// l1GraphHandlerProbes drives POST /api/v0/code/visualize, the
// visualization.graph_query route, on the production CodeHandler
// (wiredCodeHandler). It runs the caller's read-only Cypher through the graph
// port (codequery/cypher.go handleVisualizeQuery), so the capability declares
// graph, not status_fixed (#11212 lane L1). It is probed in the production
// and local authoritative profiles, which both support the route.
func l1GraphHandlerProbes() []handlerProbe {
	visualize := func(profile querycontract.QueryProfile, variant, body string) handlerProbe {
		return handlerProbe{"visualization.graph_query", variant, func(ctx context.Context, sql *audit.Recorder, graph *audit.GraphRecorder) mounter {
			return serve(ctx, wiredCodeHandler(sql, graph, profile), "/api/v0/code/visualize", body)
		}}
	}
	const query = `{"cypher_query":"MATCH (n:Repository) RETURN n","limit":5}`
	return []handlerProbe{
		visualize("", "read-only cypher", query),
		visualize(querycontract.ProfileLocalAuthoritative, "read-only cypher, local authoritative", query),
	}
}
