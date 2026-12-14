// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package dns

import (
	"strings"

	gcpv1 "github.com/eshu-hq/eshu-sdk/factschema/gcp/v1"
	"github.com/eshu-hq/eshu/go/internal/facts"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
	clouddns "github.com/eshu-hq/eshu/go/internal/storage/postgres/cloud/dns"
)

func buildGCPDNSItem(intent reducercontract.Intent, env facts.Envelope, rec gcpv1.DNSRecord, idx *resourceJoinIndex) extractedDNSItem {
	zoneFullName := strings.TrimSpace(rec.ManagedZoneFullResourceName)
	recordName := strings.TrimSpace(rec.RecordNameFingerprint)
	recordType := strings.ToUpper(strings.TrimSpace(rec.RecordType))
	if zoneFullName == "" || recordName == "" || recordType == "" {
		return extractedDNSItem{}
	}
	projectID := strings.TrimSpace(payloadcore.FirstNonBlank(
		payloadcore.DerefString(rec.ManagedZoneProjectID),
		gcpProjectIDFromFullName(zoneFullName),
	))
	uid := facts.StableID(dnsRecordLabel, map[string]any{
		"account_id":             projectID,
		"hosted_zone_id":         zoneFullName,
		"normalized_record_name": recordName,
		"provider":               providerGCP,
		"record_type":            recordType,
	})
	zoneUID := idx.resolveGCPZoneUID(projectID, zoneFullName)
	zoneName := payloadcore.FirstNonBlank(idx.gcpZoneNames[zoneUID], gcpManagedZoneNameFromFullName(zoneFullName))
	// rc.25 producers add plaintext record_name and targets beside the
	// required fingerprints (eshu-hq/eshu-sdk#111). The record UID above stays
	// anchored on the fingerprint so an upgraded producer replaces its legacy
	// row. IsFingerprinted describes the targets, as for redacted Cloudflare
	// records: a plaintext name with fingerprint-only targets (TXT-style free
	// text) keeps IsFingerprinted=true, and plaintext targets beside a blank
	// record_name stay fingerprints so a fingerprint-named row stays true.
	plaintextName := strings.TrimSpace(payloadcore.DerefString(rec.RecordName))
	displayName := payloadcore.FirstNonBlank(plaintextName, recordName)
	targets := payloadcore.CleanFactFilterValues(rec.TargetFingerprints)
	fingerprinted := true
	if plaintextTargets := payloadcore.CleanFactFilterValues(rec.Targets); plaintextName != "" && len(plaintextTargets) > 0 {
		targets = clouddns.NormalizeUnfingerprintedTargets(recordType, plaintextTargets)
		fingerprinted = false
	}
	// Only plaintext A, AAAA, and CNAME targets can name a resource exactly.
	var candidates []string
	if !fingerprinted && (recordType == "A" || recordType == "AAAA" || recordType == "CNAME") {
		candidates = targets
	}
	projectKeys := idx.gcpLookupProjectKeys(projectID, zoneUID)
	targetUID, targetAmbig := idx.resolveGCPTargetUID(projectKeys, clouddns.NormalizeDNSName(plaintextName), candidates)
	return extractedDNSItem{
		record: clouddns.Record{
			RecordUID: uid, Provider: providerGCP, ScopeID: intent.ScopeID, GenerationID: intent.GenerationID,
			AccountID: projectID, Region: "global", HostedZoneID: zoneFullName, HostedZoneName: zoneName,
			RecordName: displayName, NormalizedRecordName: clouddns.NormalizeDNSName(displayName), RecordType: recordType,
			TTL: rec.TTLSeconds, Targets: targets,
			TargetCloudResourceUID: targetUID, ZoneCloudResourceUID: zoneUID, IsFingerprinted: fingerprinted,
		},
		orderKey:       payloadcore.SourceOrderKey(env),
		zoneUnresolved: zoneUID == "",
		targetMissing:  targetUID == "" && !targetAmbig && len(candidates) > 0,
		targetAmbig:    targetAmbig,
	}
}
