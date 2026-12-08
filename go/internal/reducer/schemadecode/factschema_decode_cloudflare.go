// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package schemadecode

import (
	"github.com/eshu-hq/eshu-sdk/factschema"
	cloudflarev1 "github.com/eshu-hq/eshu-sdk/factschema/cloudflare/v1"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
)

// DecodeCloudflareZone decodes one cloudflare_zone envelope into cloudflarev1.Zone.
func DecodeCloudflareZone(env facts.Envelope) (cloudflarev1.Zone, error) {
	zone, err := factschema.DecodeCloudflareZone(FactschemaEnvelope(env))
	if err != nil {
		return cloudflarev1.Zone{}, factdecode.NewFactDecodeError(factschema.FactKindCloudflareZone, err)
	}
	return zone, nil
}

// DecodeCloudflareDNSRecord decodes one cloudflare_dns_record envelope into cloudflarev1.DNSRecord.
func DecodeCloudflareDNSRecord(env facts.Envelope) (cloudflarev1.DNSRecord, error) {
	rec, err := factschema.DecodeCloudflareDNSRecord(FactschemaEnvelope(env))
	if err != nil {
		return cloudflarev1.DNSRecord{}, factdecode.NewFactDecodeError(factschema.FactKindCloudflareDNSRecord, err)
	}
	return rec, nil
}

// DecodeCloudflareWAFRuleset decodes one cloudflare_waf_ruleset envelope into cloudflarev1.WAFRuleset.
func DecodeCloudflareWAFRuleset(env facts.Envelope) (cloudflarev1.WAFRuleset, error) {
	waf, err := factschema.DecodeCloudflareWAFRuleset(FactschemaEnvelope(env))
	if err != nil {
		return cloudflarev1.WAFRuleset{}, factdecode.NewFactDecodeError(factschema.FactKindCloudflareWAFRuleset, err)
	}
	return waf, nil
}

// DecodeCloudflareEdgeRule decodes one cloudflare_edge_rule envelope into cloudflarev1.EdgeRule.
func DecodeCloudflareEdgeRule(env facts.Envelope) (cloudflarev1.EdgeRule, error) {
	rule, err := factschema.DecodeCloudflareEdgeRule(FactschemaEnvelope(env))
	if err != nil {
		return cloudflarev1.EdgeRule{}, factdecode.NewFactDecodeError(factschema.FactKindCloudflareEdgeRule, err)
	}
	return rule, nil
}

// DecodeCloudflareZeroTrustTunnel decodes one cloudflare_zero_trust_tunnel envelope into cloudflarev1.ZeroTrustTunnel.
func DecodeCloudflareZeroTrustTunnel(env facts.Envelope) (cloudflarev1.ZeroTrustTunnel, error) {
	tun, err := factschema.DecodeCloudflareZeroTrustTunnel(FactschemaEnvelope(env))
	if err != nil {
		return cloudflarev1.ZeroTrustTunnel{}, factdecode.NewFactDecodeError(factschema.FactKindCloudflareZeroTrustTunnel, err)
	}
	return tun, nil
}

// DecodeCloudflareAccessApp decodes one cloudflare_access_app envelope into cloudflarev1.AccessApp.
func DecodeCloudflareAccessApp(env facts.Envelope) (cloudflarev1.AccessApp, error) {
	app, err := factschema.DecodeCloudflareAccessApp(FactschemaEnvelope(env))
	if err != nil {
		return cloudflarev1.AccessApp{}, factdecode.NewFactDecodeError(factschema.FactKindCloudflareAccessApp, err)
	}
	return app, nil
}

// DecodeCloudflareLogpushJob decodes one cloudflare_logpush_job envelope into cloudflarev1.LogpushJob.
func DecodeCloudflareLogpushJob(env facts.Envelope) (cloudflarev1.LogpushJob, error) {
	job, err := factschema.DecodeCloudflareLogpushJob(FactschemaEnvelope(env))
	if err != nil {
		return cloudflarev1.LogpushJob{}, factdecode.NewFactDecodeError(factschema.FactKindCloudflareLogpushJob, err)
	}
	return job, nil
}

// DecodeCloudflareCollectionWarning decodes one cloudflare_collection_warning envelope into cloudflarev1.CollectionWarning.
func DecodeCloudflareCollectionWarning(env facts.Envelope) (cloudflarev1.CollectionWarning, error) {
	warn, err := factschema.DecodeCloudflareCollectionWarning(FactschemaEnvelope(env))
	if err != nil {
		return cloudflarev1.CollectionWarning{}, factdecode.NewFactDecodeError(factschema.FactKindCloudflareCollectionWarning, err)
	}
	return warn, nil
}
