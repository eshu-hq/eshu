// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudflare

import (
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	projectorintent "github.com/eshu-hq/eshu/go/internal/projector/intent"
	"github.com/eshu-hq/eshu/go/internal/reducer"
)

// BuildCloudflareResourceMaterializationReducerIntent enqueues one reducer
// intent for DomainCloudflareResourceMaterialization whenever a scope
// generation contains any cloudflare_* fact.
func BuildCloudflareResourceMaterializationReducerIntent(
	scopeID string,
	generationID string,
	lookup projectorintent.FactLookup,
) (projectorintent.ReducerIntent, bool) {
	envelope, ok := lookup.FirstAcrossKinds(
		func(facts.Envelope) bool { return true },
		cloud.CloudflareZoneFactKind,
		cloud.CloudflareDNSRecordFactKind,
		cloud.CloudflareWAFRulesetFactKind,
		cloud.CloudflareEdgeRuleFactKind,
		cloud.CloudflareZeroTrustTunnelFactKind,
		cloud.CloudflareAccessAppFactKind,
		cloud.CloudflareLogpushJobFactKind,
		cloud.CloudflareCollectionWarningFactKind,
	)
	if !ok {
		return projectorintent.ReducerIntent{}, false
	}
	return projectorintent.ReducerIntent{
		ScopeID:      scopeID,
		GenerationID: generationID,
		Domain:       reducer.DomainCloudflareResourceMaterialization,
		EntityKey:    string(reducer.DomainCloudflareResourceMaterialization) + ":" + scopeID,
		Reason:       "cloudflare facts observed",
		FactID:       envelope.FactID,
		SourceSystem: projectorintent.SourceSystem(envelope),
	}, true
}
