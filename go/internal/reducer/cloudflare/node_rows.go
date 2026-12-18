// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudflare

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"

	cloudflarev1 "github.com/eshu-hq/eshu-sdk/factschema/cloudflare/v1"
	"github.com/eshu-hq/eshu/go/internal/correlation/cloudinventory"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
)

func cloudflareUID(accountID, resourceType, resourceID string) string {
	acct := strings.TrimSpace(accountID)
	rtype := strings.TrimSpace(resourceType)
	rid := strings.TrimSpace(resourceID)
	if acct == "" || rtype == "" || rid == "" {
		return ""
	}
	raw := fmt.Sprintf("cloudflare:%s:global:%s:%s", acct, rtype, rid)
	return cloudinventory.ResolveProviderIdentity(cloudinventory.ProviderCloudflare, raw).CloudResourceUID
}

func baseCloudflareNodeRow(
	env facts.Envelope,
	uid, accountID, resourceType, resourceID, name, state, serviceKind string,
	anchors []string,
) map[string]any {
	row := map[string]any{
		"uid":                           uid,
		"arn":                           "",
		"resource_id":                   strings.TrimSpace(resourceID),
		"resource_type":                 resourceType,
		"name":                          strings.TrimSpace(name),
		"state":                         strings.TrimSpace(state),
		"account_id":                    strings.TrimSpace(accountID),
		"region":                        "global",
		"service_kind":                  serviceKind,
		"correlation_anchors":           payloadcore.UniqueSortedStrings(anchors),
		"source_fact_id":                env.FactID,
		"stable_fact_key":               env.StableFactKey,
		"source_system":                 env.SourceRef.SourceSystem,
		"source_record_id":              env.SourceRef.SourceRecordID,
		"source_confidence":             string(env.SourceConfidence),
		"collector_kind":                env.CollectorKind,
		"scope_id":                      strings.TrimSpace(env.ScopeID), // source collector scope the scoped grant admits by (#12427)
		payloadcore.SourceOrderKeyField: payloadcore.SourceOrderKey(env),
	}
	// #12438 shape A': stamp the winning fact's scope/generation and verdicts.
	payloadcore.StampOwnerLiveness(row, env)
	payloadcore.StampOwnerAttributesFromPayload(row, resourceType, env.Payload)
	return row
}

func zoneNodeRow(env facts.Envelope, zone cloudflarev1.Zone) (map[string]any, string) {
	if strings.TrimSpace(zone.AccountID) == "" || strings.TrimSpace(zone.ZoneID) == "" {
		return nil, ""
	}
	uid := cloudflareUID(zone.AccountID, cloud.CloudflareZoneFactKind, zone.ZoneID)
	name := payloadcore.FirstNonBlank(zone.ZoneName, zone.ZoneID)
	return baseCloudflareNodeRow(
		env, uid, zone.AccountID, cloud.CloudflareZoneFactKind, zone.ZoneID, name, zone.Status, "dns", zone.CorrelationAnchors,
	), uid
}

func dnsRecordNodeRow(env facts.Envelope, rec cloudflarev1.DNSRecord) (map[string]any, string, dnsRecordInput) {
	if strings.TrimSpace(rec.AccountID) == "" || strings.TrimSpace(rec.ZoneID) == "" || strings.TrimSpace(rec.RecordID) == "" {
		return nil, "", dnsRecordInput{}
	}
	resourceID := fmt.Sprintf("%s/%s", strings.TrimSpace(rec.ZoneID), strings.TrimSpace(rec.RecordID))
	uid := cloudflareUID(rec.AccountID, cloud.CloudflareDNSRecordFactKind, resourceID)
	state := "dns_only"
	if rec.Proxied {
		state = "proxied"
	}
	name := payloadcore.FirstNonBlank(rec.RecordName, rec.NormalizedRecordName, resourceID)
	target := normalizeHostname(payloadcore.FirstNonBlank(
		payloadcore.DerefString(rec.NormalizedTarget),
		payloadcore.DerefString(rec.Target),
	))
	item := dnsRecordInput{
		UID:                  uid,
		AccountID:            strings.TrimSpace(rec.AccountID),
		ZoneID:               strings.TrimSpace(rec.ZoneID),
		ZoneName:             normalizeHostname(payloadcore.DerefString(rec.ZoneName)),
		RecordID:             strings.TrimSpace(rec.RecordID),
		RecordName:           strings.TrimSpace(rec.RecordName),
		NormalizedRecordName: normalizeHostname(rec.NormalizedRecordName),
		RecordType:           strings.ToUpper(strings.TrimSpace(rec.RecordType)),
		Proxied:              rec.Proxied,
		NormalizedTarget:     target,
		TargetRedacted:       payloadcore.DerefBool(rec.TargetRedacted),
	}
	return baseCloudflareNodeRow(
		env, uid, rec.AccountID, cloud.CloudflareDNSRecordFactKind, resourceID, name, state, "dns", rec.CorrelationAnchors,
	), uid, item
}

// MaxProjectedWAFRuleSummaries bounds rule_summaries persisted onto a single
// cloudflare_waf_ruleset :CloudResource node so large managed rulesets cannot
// create unbounded graph properties or response payloads (#12491).
const MaxProjectedWAFRuleSummaries = 64

func wafRulesetNodeRow(env facts.Envelope, waf cloudflarev1.WAFRuleset) (map[string]any, string) {
	if strings.TrimSpace(waf.AccountID) == "" || strings.TrimSpace(waf.RulesetID) == "" {
		return nil, ""
	}
	uid := cloudflareUID(waf.AccountID, cloud.CloudflareWAFRulesetFactKind, waf.RulesetID)
	state := waf.Phase
	if waf.Enabled != nil {
		if *waf.Enabled {
			state = "enabled"
		} else {
			state = "disabled"
		}
	}
	name := payloadcore.FirstNonBlank(waf.Name, waf.RulesetID)
	row := baseCloudflareNodeRow(
		env, uid, waf.AccountID, cloud.CloudflareWAFRulesetFactKind, waf.RulesetID, name, state, "waf", waf.CorrelationAnchors,
	)
	// #12491: project zone/phase/rule metadata so WAF rulesets render with
	// their target zone and inspectable rules instead of opaque name/state.
	// Absent values stay present-but-empty/nil so the property writer clears
	// stale graph properties on superseding generations.
	zoneID := strings.TrimSpace(payloadcore.DerefString(waf.ZoneID))
	row["zone_id"] = zoneID
	row["zone_name"] = strings.TrimSpace(payloadcore.DerefString(waf.ZoneName))
	row["zone_uid"] = ""
	if zoneID != "" {
		row["zone_uid"] = cloudflareUID(waf.AccountID, cloud.CloudflareZoneFactKind, zoneID)
	}
	row["phase"] = strings.TrimSpace(waf.Phase)
	row["ruleset_kind"] = strings.TrimSpace(waf.Kind)
	row["rule_count"] = int32PtrValue(waf.RuleCount)
	row["enabled_rule_count"] = int32PtrValue(waf.EnabledRuleCount)
	row["managed_ruleset_refs"] = payloadcore.UniqueSortedStrings(waf.ManagedRulesetRefs)
	row["action_counts_json"] = marshalJSONOrEmpty(env, "action_counts_json", waf.ActionCounts)
	summaries := waf.RuleSummaries
	truncated := len(summaries) > MaxProjectedWAFRuleSummaries
	if truncated {
		summaries = summaries[:MaxProjectedWAFRuleSummaries]
	}
	row["rule_summaries_json"] = marshalJSONOrEmpty(env, "rule_summaries_json", summaries)
	row["rule_summaries_truncated"] = truncated
	return row, uid
}

// int32PtrValue returns the pointed-to value as int64, or nil when absent so
// the Cypher property writer removes the graph property instead of stamping 0.
func int32PtrValue(v *int32) any {
	if v == nil {
		return nil
	}
	return int64(*v)
}

// marshalJSONOrEmpty JSON-encodes v, returning "" for nil/empty inputs so
// the Cypher property writer clears any stale value. Unexpected marshal
// failures are logged with scope/fact context instead of dropped silently.
func marshalJSONOrEmpty(env facts.Envelope, field string, v any) string {
	switch typed := v.(type) {
	case map[string]int32:
		if len(typed) == 0 {
			return ""
		}
	case []cloudflarev1.WAFRuleSummary:
		if len(typed) == 0 {
			return ""
		}
	}
	raw, err := json.Marshal(v)
	if err != nil {
		slog.Warn("cloudflare reducer failed to marshal WAF metadata",
			"scope_id", env.ScopeID,
			"fact_id", env.FactID,
			"field", field,
			"error", err,
		)
		return ""
	}
	return string(raw)
}

func tunnelNodeRow(env facts.Envelope, tun cloudflarev1.ZeroTrustTunnel) (map[string]any, string) {
	if strings.TrimSpace(tun.AccountID) == "" || strings.TrimSpace(tun.TunnelID) == "" {
		return nil, ""
	}
	uid := cloudflareUID(tun.AccountID, cloud.CloudflareZeroTrustTunnelFactKind, tun.TunnelID)
	name := payloadcore.FirstNonBlank(tun.Name, tun.TunnelID)
	return baseCloudflareNodeRow(
		env, uid, tun.AccountID, cloud.CloudflareZeroTrustTunnelFactKind, tun.TunnelID, name, tun.Status, "zero_trust", tun.CorrelationAnchors,
	), uid
}

func accessAppNodeRow(env facts.Envelope, app cloudflarev1.AccessApp) (map[string]any, string) {
	if strings.TrimSpace(app.AccountID) == "" || strings.TrimSpace(app.AppID) == "" {
		return nil, ""
	}
	uid := cloudflareUID(app.AccountID, cloud.CloudflareAccessAppFactKind, app.AppID)
	domain := normalizeHostname(payloadcore.DerefString(app.Domain))
	name := payloadcore.FirstNonBlank(app.Name, domain, app.AppID)
	appType := strings.TrimSpace(app.AppType)
	state := payloadcore.FirstNonBlank(appType, "configured")

	anchors := make([]string, 0, len(app.CorrelationAnchors)+len(app.SelfHostedDomains)+1)
	anchors = append(anchors, app.CorrelationAnchors...)
	if domain != "" {
		anchors = append(anchors, domain)
	}
	anchors = append(anchors, app.SelfHostedDomains...)

	return baseCloudflareNodeRow(
		env, uid, app.AccountID, cloud.CloudflareAccessAppFactKind, app.AppID, name, state, "access", anchors,
	), uid
}

func logpushJobNodeRow(env facts.Envelope, job cloudflarev1.LogpushJob) (map[string]any, string) {
	if strings.TrimSpace(job.AccountID) == "" || strings.TrimSpace(job.JobID) == "" {
		return nil, ""
	}
	uid := cloudflareUID(job.AccountID, cloud.CloudflareLogpushJobFactKind, job.JobID)
	name := payloadcore.FirstNonBlank(payloadcore.DerefString(job.Name), job.Dataset, job.JobID)
	state := "disabled"
	if job.Enabled {
		state = "enabled"
	}
	return baseCloudflareNodeRow(
		env, uid, job.AccountID, cloud.CloudflareLogpushJobFactKind, job.JobID, name, state, "logpush", job.CorrelationAnchors,
	), uid
}
