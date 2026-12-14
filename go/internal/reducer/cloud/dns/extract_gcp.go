// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package dns

import (
	"sort"
	"strings"

	gcpv1 "github.com/eshu-hq/eshu-sdk/factschema/gcp/v1"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
	"github.com/eshu-hq/eshu/go/internal/reducer/schemadecode"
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

// expandGCPProviderAccountAliases enriches GCP provider accounts with project
// ID / numeric project-number aliases discovered on same-scope gcp_cloud_resource
// facts (such as ManagedZone). Expanding before listPendingSiblingScopes lets
// slug-keyed DNS records detect pending sibling scopes whose assets carry only
// numeric project_number / ancestors metadata (e.g. GCS buckets and App Engine).
func expandGCPProviderAccountAliases(accounts []providerAccountKey, envelopes []facts.Envelope) []providerAccountKey {
	hasGCP := false
	seen := make(map[providerAccountKey]struct{}, len(accounts))
	queue := make([]string, 0, len(accounts))
	for _, pair := range accounts {
		seen[pair] = struct{}{}
		if pair.provider == providerGCP {
			hasGCP = true
			queue = append(queue, pair.accountID)
		}
	}
	if !hasGCP {
		return accounts
	}
	aliases := make(map[string]map[string]struct{})
	for _, env := range envelopes {
		if env.FactKind != cloud.GCPCloudResourceFactKind {
			continue
		}
		resource, err := schemadecode.DecodeGCPCloudResource(env)
		if err != nil {
			continue
		}
		keys := gcpResourceProjectKeys(resource)
		for _, k := range keys {
			for _, other := range keys {
				if other != k {
					addSetEntry(aliases, k, other)
				}
			}
		}
	}
	for len(queue) > 0 {
		key := queue[0]
		queue = queue[1:]
		for alias := range aliases[key] {
			next := providerAccountKey{provider: providerGCP, accountID: alias}
			if _, ok := seen[next]; ok {
				continue
			}
			seen[next] = struct{}{}
			queue = append(queue, alias)
		}
	}
	out := make([]providerAccountKey, 0, len(seen))
	for pair := range seen {
		out = append(out, pair)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].provider != out[j].provider {
			return out[i].provider < out[j].provider
		}
		return out[i].accountID < out[j].accountID
	})
	return out
}
