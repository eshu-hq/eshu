// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package dns

import (
	"strings"

	"github.com/eshu-hq/eshu-sdk/factschema"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	factenvelope "github.com/eshu-hq/eshu/go/internal/facts/envelope"
	projectorintent "github.com/eshu-hq/eshu/go/internal/projector/intent"
	"github.com/eshu-hq/eshu/go/internal/reducer"
)

const (
	awsRoute53HostedZoneResourceType = "aws_route53_hosted_zone"
	gcpDNSManagedZoneAssetType       = "dns.googleapis.com/ManagedZone"
	azureDNSZoneResourceType         = "microsoft.network/dnszones"
	azurePrivateDNSZoneResourceType  = "microsoft.network/privatednszones"
)

// BuildDNSRecordMaterializationReducerIntent enqueues one reducer intent for
// DomainDNSRecordMaterialization whenever a scope generation carries DNS record
// facts or hosted DNS zone inventory facts so empty-record generations still
// reconcile and retract stale Postgres rows and graph edges.
func BuildDNSRecordMaterializationReducerIntent(
	scopeID string,
	generationID string,
	lookup projectorintent.FactLookup,
) (projectorintent.ReducerIntent, bool) {
	envelope, ok := lookup.FirstAcrossKinds(
		func(facts.Envelope) bool { return true },
		cloud.AWSDNSRecordFactKind,
		cloud.GCPDNSRecordFactKind,
		cloud.AzureDNSRecordFactKind,
		cloud.CloudflareDNSRecordFactKind,
	)
	if !ok {
		envelope, ok = firstHostedZoneFallbackEnvelope(lookup)
	}
	if !ok {
		return projectorintent.ReducerIntent{}, false
	}
	return projectorintent.ReducerIntent{
		ScopeID:      scopeID,
		GenerationID: generationID,
		Domain:       reducer.DomainDNSRecordMaterialization,
		EntityKey:    string(reducer.DomainDNSRecordMaterialization) + ":" + scopeID,
		Reason:       "cloud dns records observed",
		FactID:       envelope.FactID,
		SourceSystem: projectorintent.SourceSystem(envelope),
	}, true
}

func firstHostedZoneFallbackEnvelope(lookup projectorintent.FactLookup) (facts.Envelope, bool) {
	if envelope, ok := lookup.FirstOfKindMatching(cloud.AWSResourceFactKind, func(env facts.Envelope) bool {
		resource, err := factschema.DecodeAWSResource(factenvelope.FactSchemaFromInternal(env))
		return err == nil && resource.ResourceType == awsRoute53HostedZoneResourceType
	}); ok {
		return envelope, true
	}
	if envelope, ok := lookup.FirstOfKindMatching(cloud.GCPCloudResourceFactKind, func(env facts.Envelope) bool {
		resource, err := factschema.DecodeGCPCloudResource(factenvelope.FactSchemaFromInternal(env))
		return err == nil && resource.AssetType == gcpDNSManagedZoneAssetType
	}); ok {
		return envelope, true
	}
	if envelope, ok := lookup.FirstOfKindMatching(cloud.AzureCloudResourceFactKind, func(env facts.Envelope) bool {
		resource, err := factschema.DecodeAzureCloudResource(factenvelope.FactSchemaFromInternal(env))
		if err != nil {
			return false
		}
		rt := strings.ToLower(strings.TrimSpace(resource.ResourceType))
		return rt == azureDNSZoneResourceType || rt == azurePrivateDNSZoneResourceType
	}); ok {
		return envelope, true
	}
	if envelope, ok := lookup.FirstOfKindMatching(cloud.CloudflareZoneFactKind, func(env facts.Envelope) bool {
		_, err := factschema.DecodeCloudflareZone(factenvelope.FactSchemaFromInternal(env))
		return err == nil
	}); ok {
		return envelope, true
	}
	return facts.Envelope{}, false
}
