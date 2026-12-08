// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudflare

import (
	"sort"
	"strings"

	cloudflarev1 "github.com/eshu-hq/eshu-sdk/factschema/cloudflare/v1"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
	"github.com/eshu-hq/eshu/go/internal/reducer/schemadecode"
)

var cloudflareFactKinds = []string{
	cloud.CloudflareZoneFactKind,
	cloud.CloudflareDNSRecordFactKind,
	cloud.CloudflareWAFRulesetFactKind,
	cloud.CloudflareEdgeRuleFactKind,
	cloud.CloudflareZeroTrustTunnelFactKind,
	cloud.CloudflareAccessAppFactKind,
	cloud.CloudflareLogpushJobFactKind,
	cloud.CloudflareCollectionWarningFactKind,
}

type dnsRecordInput struct {
	UID                  string
	AccountID            string
	ZoneID               string
	ZoneName             string
	RecordID             string
	RecordName           string
	NormalizedRecordName string
	RecordType           string
	Proxied              bool
	NormalizedTarget     string
	TargetRedacted       bool
}

type collectionWarningRecord struct {
	AccountID   string
	WarningKind string
	Outcome     string
	ZoneID      string
	Endpoint    string
	HTTPStatus  int
	Reason      string
	Retryable   bool
	HiddenCount int
}

type cloudflareExtraction struct {
	NodeRows                  []map[string]any
	DNSRecords                []dnsRecordInput
	EdgeHeadersByZone         map[string]map[string]struct{}
	EdgeHeadersByHost         map[string]map[string]struct{}
	Warnings                  []collectionWarningRecord
	Quarantined               []factdecode.QuarantinedFact
	ZonesProcessed            int
	DNSRecordsProcessed       int
	WAFRulesetsProcessed      int
	TunnelsProcessed          int
	EdgeRulesProcessed        int
	AccessAppsProcessed       int
	LogpushJobsProcessed      int
	CollectionWarningsDecoded int
}

func extractCloudflareFacts(envelopes []facts.Envelope) (cloudflareExtraction, error) {
	out := cloudflareExtraction{
		EdgeHeadersByZone: make(map[string]map[string]struct{}),
		EdgeHeadersByHost: make(map[string]map[string]struct{}),
	}
	nodeByUID := make(map[string]map[string]any, len(envelopes))
	dnsByUID := make(map[string]dnsRecordInput)
	dnsOrder := make(map[string]string)

	for _, env := range envelopes {
		if err := applyCloudflareEnvelope(env, &out, nodeByUID, dnsByUID, dnsOrder); err != nil {
			return cloudflareExtraction{}, err
		}
	}

	uids := make([]string, 0, len(nodeByUID))
	for uid := range nodeByUID {
		uids = append(uids, uid)
	}
	sort.Strings(uids)
	out.NodeRows = make([]map[string]any, 0, len(uids))
	for _, uid := range uids {
		out.NodeRows = append(out.NodeRows, nodeByUID[uid])
	}

	dnsUIDs := make([]string, 0, len(dnsByUID))
	for uid := range dnsByUID {
		dnsUIDs = append(dnsUIDs, uid)
	}
	sort.Strings(dnsUIDs)
	out.DNSRecords = make([]dnsRecordInput, 0, len(dnsUIDs))
	for _, uid := range dnsUIDs {
		out.DNSRecords = append(out.DNSRecords, dnsByUID[uid])
	}

	return out, nil
}

func applyCloudflareEnvelope(
	env facts.Envelope,
	out *cloudflareExtraction,
	nodeByUID map[string]map[string]any,
	dnsByUID map[string]dnsRecordInput,
	dnsOrder map[string]string,
) error {
	switch env.FactKind {
	case cloud.CloudflareZoneFactKind:
		zone, ok, err := decodeWithQuarantine(env, &out.Quarantined, schemadecode.DecodeCloudflareZone)
		if err != nil {
			return err
		}
		if !ok {
			return nil
		}
		out.ZonesProcessed++
		row, uid := zoneNodeRow(env, zone)
		if uid != "" && payloadcore.PreferMaxSourceOrderKey(nodeByUID[uid], row) {
			nodeByUID[uid] = row
		}

	case cloud.CloudflareDNSRecordFactKind:
		rec, ok, err := decodeWithQuarantine(env, &out.Quarantined, schemadecode.DecodeCloudflareDNSRecord)
		if err != nil {
			return err
		}
		if !ok {
			return nil
		}
		out.DNSRecordsProcessed++
		row, uid, item := dnsRecordNodeRow(env, rec)
		if uid == "" {
			return nil
		}
		if payloadcore.PreferMaxSourceOrderKey(nodeByUID[uid], row) {
			nodeByUID[uid] = row
		}
		orderKey := payloadcore.SourceOrderKey(env)
		if prev, exists := dnsOrder[uid]; !exists || orderKey > prev {
			dnsOrder[uid] = orderKey
			dnsByUID[uid] = item
		}

	case cloud.CloudflareWAFRulesetFactKind:
		waf, ok, err := decodeWithQuarantine(env, &out.Quarantined, schemadecode.DecodeCloudflareWAFRuleset)
		if err != nil {
			return err
		}
		if !ok {
			return nil
		}
		out.WAFRulesetsProcessed++
		row, uid := wafRulesetNodeRow(env, waf)
		if uid != "" && payloadcore.PreferMaxSourceOrderKey(nodeByUID[uid], row) {
			nodeByUID[uid] = row
		}

	case cloud.CloudflareZeroTrustTunnelFactKind:
		tun, ok, err := decodeWithQuarantine(env, &out.Quarantined, schemadecode.DecodeCloudflareZeroTrustTunnel)
		if err != nil {
			return err
		}
		if !ok {
			return nil
		}
		out.TunnelsProcessed++
		row, uid := tunnelNodeRow(env, tun)
		if uid != "" && payloadcore.PreferMaxSourceOrderKey(nodeByUID[uid], row) {
			nodeByUID[uid] = row
		}

	case cloud.CloudflareEdgeRuleFactKind:
		rule, ok, err := decodeWithQuarantine(env, &out.Quarantined, schemadecode.DecodeCloudflareEdgeRule)
		if err != nil {
			return err
		}
		if !ok {
			return nil
		}
		out.EdgeRulesProcessed++
		recordEdgeRuleHeaders(out, rule)

	case cloud.CloudflareAccessAppFactKind:
		app, ok, err := decodeWithQuarantine(env, &out.Quarantined, schemadecode.DecodeCloudflareAccessApp)
		if err != nil {
			return err
		}
		if !ok {
			return nil
		}
		out.AccessAppsProcessed++
		row, uid := accessAppNodeRow(env, app)
		if uid != "" && payloadcore.PreferMaxSourceOrderKey(nodeByUID[uid], row) {
			nodeByUID[uid] = row
		}

	case cloud.CloudflareLogpushJobFactKind:
		job, ok, err := decodeWithQuarantine(env, &out.Quarantined, schemadecode.DecodeCloudflareLogpushJob)
		if err != nil {
			return err
		}
		if !ok {
			return nil
		}
		out.LogpushJobsProcessed++
		row, uid := logpushJobNodeRow(env, job)
		if uid != "" && payloadcore.PreferMaxSourceOrderKey(nodeByUID[uid], row) {
			nodeByUID[uid] = row
		}

	case cloud.CloudflareCollectionWarningFactKind:
		warn, ok, err := decodeWithQuarantine(env, &out.Quarantined, schemadecode.DecodeCloudflareCollectionWarning)
		if err != nil {
			return err
		}
		if !ok {
			return nil
		}
		out.CollectionWarningsDecoded++
		httpStatus := 0
		if warn.HTTPStatus != nil {
			httpStatus = int(*warn.HTTPStatus)
		}
		hiddenCount := 0
		if warn.HiddenCount != nil {
			hiddenCount = int(*warn.HiddenCount)
		}
		out.Warnings = append(out.Warnings, collectionWarningRecord{
			AccountID:   strings.TrimSpace(warn.AccountID),
			WarningKind: strings.TrimSpace(warn.WarningKind),
			Outcome:     strings.TrimSpace(warn.Outcome),
			ZoneID:      strings.TrimSpace(payloadcore.DerefString(warn.ZoneID)),
			Endpoint:    strings.TrimSpace(payloadcore.DerefString(warn.Endpoint)),
			HTTPStatus:  httpStatus,
			Reason:      strings.TrimSpace(payloadcore.DerefString(warn.Reason)),
			Retryable:   payloadcore.DerefBool(warn.Retryable),
			HiddenCount: hiddenCount,
		})
	}
	return nil
}

func decodeWithQuarantine[T any](
	env facts.Envelope,
	quarantined *[]factdecode.QuarantinedFact,
	fn func(facts.Envelope) (T, error),
) (T, bool, error) {
	val, err := fn(env)
	if err == nil {
		return val, true, nil
	}
	q, isQuarantined, fatal := factdecode.PartitionDecodeFailures(env, err)
	if fatal != nil {
		var zero T
		return zero, false, fatal
	}
	if isQuarantined {
		*quarantined = append(*quarantined, q)
	}
	var zero T
	return zero, false, nil
}

func recordEdgeRuleHeaders(out *cloudflareExtraction, rule cloudflarev1.EdgeRule) {
	if !rule.Enabled {
		return
	}
	phase := strings.ToLower(strings.TrimSpace(payloadcore.DerefString(rule.Phase)))
	if phase != "http_request_late_transform" {
		return
	}
	if len(rule.ModifiedHeaderNames) == 0 {
		return
	}
	_ = payloadcore.DerefString(rule.OriginHostOverride)
	_ = rule.OriginPortOverride
	action := strings.ToLower(strings.TrimSpace(payloadcore.DerefString(rule.Action)))
	switch action {
	case "rewrite", "set", "add":
	default:
		return
	}

	zoneID := strings.TrimSpace(rule.ZoneID)
	hosts := rule.TargetHostnames
	if len(hosts) == 0 {
		for _, hdr := range rule.ModifiedHeaderNames {
			norm := strings.ToLower(strings.TrimSpace(hdr))
			if norm == "" {
				continue
			}
			addHeaderSet(out.EdgeHeadersByZone, zoneID, norm)
		}
		return
	}
	for _, host := range hosts {
		normHost := normalizeHostname(host)
		if normHost == "" {
			continue
		}
		for _, hdr := range rule.ModifiedHeaderNames {
			norm := strings.ToLower(strings.TrimSpace(hdr))
			if norm == "" {
				continue
			}
			addHeaderSet(out.EdgeHeadersByHost, normHost, norm)
		}
	}
}

func addHeaderSet(dst map[string]map[string]struct{}, key, val string) {
	if key == "" || val == "" {
		return
	}
	if dst[key] == nil {
		dst[key] = make(map[string]struct{})
	}
	dst[key][val] = struct{}{}
}
