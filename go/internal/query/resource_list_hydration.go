// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"fmt"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

// Span attributes recording each GET /api/v0/cloud/resources stage's wall
// time on the query.cloud_resource_list handler span (#12489), so an operator
// reading one slow trace sees which stage spent the time.
const (
	cloudResourceListPageSelectionSecondsAttr  = "eshu.cloud_resource_list.page_selection_seconds"
	cloudResourceListGraphHydrationSecondsAttr = "eshu.cloud_resource_list.graph_hydration_seconds"
	cloudResourceListEnrichmentSecondsAttr     = "eshu.cloud_resource_list.enrichment_seconds"
	cloudResourceListGraphOwnershipSecondsAttr = "eshu.cloud_resource_list.graph_ownership_seconds"
)

// cloudResourcePageHydration is the graph and Postgres hydration of one
// selected identity page.
type cloudResourcePageHydration struct {
	rows           []map[string]any
	enrichment     map[string]CloudResourceEnrichment
	graphErr       error
	enrichErr      error
	graphDuration  time.Duration
	enrichDuration time.Duration
	enriched       bool
}

// hydrateCloudResourcePage reads the page's CloudResource graph rows and its
// Postgres enrichment at the same time (#12489). Both depend only on the
// identities the owner-ledger page selection already authorized and ordered,
// so overlapping them takes the request's wall time from graph + enrichment
// to the slower of the two; the graph ownership pass that needs the merged
// rows still runs after both.
//
// The failure contract matches the sequential order it replaces: a graph
// hydration error wins (the old order never started enrichment after it) and
// cancels the in-flight enrichment, whose error is then ignored; an
// enrichment error alone is reported as the store failure. The enrichment
// goroutine converts a panic into its error, because a panic outside the
// handler goroutine is not recovered by net/http and would stop the process.
func (h *InfraHandler) hydrateCloudResourcePage(
	ctx context.Context,
	identities []CloudResourceListIdentity,
	access querycontract.RepositoryAccessFilter,
) cloudResourcePageHydration {
	var out cloudResourcePageHydration
	cypher, params := buildCloudResourceHydrationQuery(identities)
	enrichCtx, cancelEnrich := context.WithCancel(ctx)
	defer cancelEnrich()
	var enrichDone chan struct{}
	if enricher, ok := h.CloudResources.(CloudResourceEnrichmentStore); ok {
		out.enriched = true
		enrichDone = make(chan struct{})
		go func() {
			defer close(enrichDone)
			start := time.Now()
			defer func() {
				out.enrichDuration = time.Since(start)
				if recovered := recover(); recovered != nil {
					out.enrichment, out.enrichErr = nil, fmt.Errorf("enrich cloud resources panicked: %v", recovered)
				}
			}()
			out.enrichment, out.enrichErr = enricher.EnrichCloudResources(
				enrichCtx,
				identities,
				!access.Scoped(),
				access.GrantedRepositoryIDs(),
				access.GrantedScopeIDs(),
			)
		}()
	}

	start := time.Now()
	out.rows, out.graphErr = h.Neo4j.Run(ctx, cypher, params)
	out.graphDuration = time.Since(start)
	if out.graphErr != nil {
		cancelEnrich()
	}
	if enrichDone != nil {
		<-enrichDone
	}
	return out
}

// recordCloudResourceHydrationStages puts the overlapped stage durations on
// the handler span.
func recordCloudResourceHydrationStages(span trace.Span, hydration cloudResourcePageHydration) {
	attrs := []attribute.KeyValue{
		attribute.Float64(cloudResourceListGraphHydrationSecondsAttr, hydration.graphDuration.Seconds()),
	}
	if hydration.enriched {
		attrs = append(attrs, attribute.Float64(cloudResourceListEnrichmentSecondsAttr, hydration.enrichDuration.Seconds()))
	}
	span.SetAttributes(attrs...)
}
