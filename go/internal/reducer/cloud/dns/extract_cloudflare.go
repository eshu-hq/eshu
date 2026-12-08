// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package dns

import (
	"fmt"
	"strings"

	cloudflarev1 "github.com/eshu-hq/eshu-sdk/factschema/cloudflare/v1"
	"github.com/eshu-hq/eshu/go/internal/correlation/cloudinventory"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
	clouddns "github.com/eshu-hq/eshu/go/internal/storage/postgres/cloud/dns"
)

func (idx *resourceJoinIndex) indexCloudflareZone(zone cloudflarev1.Zone) {
	accountID := strings.TrimSpace(zone.AccountID)
	zoneID := strings.TrimSpace(zone.ZoneID)
	if accountID == "" || zoneID == "" {
		return
	}
	raw := fmt.Sprintf("cloudflare:%s:global:%s:%s", accountID, cloud.CloudflareZoneFactKind, zoneID)
	uid := cloudinventory.ResolveProviderIdentity(cloudinventory.ProviderCloudflare, raw).CloudResourceUID
	if uid == "" {
		return
	}
	addSetEntry(idx.cloudflareZones, accountKey(accountID, zoneID), uid)
	if name := clouddns.NormalizeDNSName(zone.ZoneName); name != "" {
		idx.cloudflareZoneNames[uid] = name
	}
}

func buildCloudflareDNSItem(
	intent reducercontract.Intent,
	env facts.Envelope,
	rec cloudflarev1.DNSRecord,
	idx *resourceJoinIndex,
) extractedDNSItem {
	accountID := strings.TrimSpace(rec.AccountID)
	zoneID := strings.TrimSpace(rec.ZoneID)
	recordID := strings.TrimSpace(rec.RecordID)
	recordName := strings.TrimSpace(rec.RecordName)
	normName := clouddns.NormalizeDNSName(payloadcore.FirstNonBlank(rec.NormalizedRecordName, recordName))
	recordType := strings.ToUpper(strings.TrimSpace(rec.RecordType))
	if accountID == "" || zoneID == "" || normName == "" || recordType == "" {
		return extractedDNSItem{}
	}
	uid := facts.StableID(dnsRecordLabel, map[string]any{
		"account_id":             accountID,
		"hosted_zone_id":         zoneID,
		"normalized_record_name": normName,
		"provider":               providerCloudflare,
		"record_id":              recordID,
		"record_type":            recordType,
	})
	zoneUID := idx.resolveCloudflareZoneUID(accountID, zoneID)
	zoneName := clouddns.NormalizeDNSName(payloadcore.FirstNonBlank(
		payloadcore.DerefString(rec.ZoneName),
		idx.cloudflareZoneNames[zoneUID],
	))

	isRedacted := payloadcore.DerefBool(rec.TargetRedacted)
	var targets []string
	if isRedacted {
		if fp := strings.TrimSpace(payloadcore.DerefString(rec.TargetFingerprint)); fp != "" {
			targets = []string{fp}
		}
	} else {
		rawTarget := payloadcore.FirstNonBlank(
			payloadcore.DerefString(rec.NormalizedTarget),
			payloadcore.DerefString(rec.Target),
		)
		if rawTarget != "" {
			targets = clouddns.NormalizeUnfingerprintedTargets(recordType, []string{rawTarget})
		}
	}
	if targets == nil {
		targets = []string{}
	}

	return extractedDNSItem{
		record: clouddns.Record{
			RecordUID:            uid,
			Provider:             providerCloudflare,
			ScopeID:              intent.ScopeID,
			GenerationID:         intent.GenerationID,
			AccountID:            accountID,
			Region:               "global",
			HostedZoneID:         zoneID,
			HostedZoneName:       zoneName,
			RecordName:           recordName,
			NormalizedRecordName: normName,
			RecordType:           recordType,
			TTL:                  rec.TTLSeconds,
			Targets:              targets,
			ZoneCloudResourceUID: zoneUID,
			IsFingerprinted:      isRedacted,
		},
		orderKey:       payloadcore.SourceOrderKey(env),
		zoneUnresolved: zoneUID == "",
	}
}
