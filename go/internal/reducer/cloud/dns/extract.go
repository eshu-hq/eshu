// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package dns

import (
	"context"
	"fmt"
	"sort"
	"strings"

	awsv1 "github.com/eshu-hq/eshu-sdk/factschema/aws/v1"
	azurev1 "github.com/eshu-hq/eshu-sdk/factschema/azure/v1"
	cloudflarev1 "github.com/eshu-hq/eshu-sdk/factschema/cloudflare/v1"
	gcpv1 "github.com/eshu-hq/eshu-sdk/factschema/gcp/v1"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/graph/edgetype"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
	"github.com/eshu-hq/eshu/go/internal/reducer/schemadecode"
	clouddns "github.com/eshu-hq/eshu/go/internal/storage/postgres/cloud/dns"
)

type providerAccountKey struct {
	provider  string
	accountID string
}

type extractedDNSItem struct {
	record         clouddns.Record
	orderKey       string
	zoneUnresolved bool
	targetMissing  bool
	targetAmbig    bool
}

type dnsTally struct {
	records           map[string]int
	fingerprinted     map[string]int
	skippedInvalid    map[string]int
	inZoneEdges       map[string]int
	routesToEdges     map[string]int
	zoneUnresolved    map[string]int
	targetUnresolved  map[string]int
	targetAmbiguous   map[string]int
	totalMaterialized int
	totalEdges        int
}

func newDNSTally() dnsTally {
	return dnsTally{
		records:          make(map[string]int),
		fingerprinted:    make(map[string]int),
		skippedInvalid:   make(map[string]int),
		inZoneEdges:      make(map[string]int),
		routesToEdges:    make(map[string]int),
		zoneUnresolved:   make(map[string]int),
		targetUnresolved: make(map[string]int),
		targetAmbiguous:  make(map[string]int),
	}
}

type decodedDNSEnvelope struct {
	env      facts.Envelope
	provider string
	awsRec   *awsv1.DNSRecord
	gcpRec   *gcpv1.DNSRecord
	azureRec *azurev1.DNSRecord
	cfRec    *cloudflarev1.DNSRecord
}

func decodeDNSRecordEnvelopes(envelopes []facts.Envelope) ([]decodedDNSEnvelope, []factdecode.QuarantinedFact, error) {
	var decoded []decodedDNSEnvelope
	var quarantined []factdecode.QuarantinedFact
	for _, env := range envelopes {
		switch env.FactKind {
		case cloud.AWSDNSRecordFactKind:
			rec, err := schemadecode.DecodeAWSDNSRecord(env)
			if err != nil {
				q, ok, fatal := factdecode.PartitionDecodeFailures(env, err)
				if fatal != nil {
					return nil, nil, fatal
				}
				if ok {
					quarantined = append(quarantined, q)
				}
				continue
			}
			decoded = append(decoded, decodedDNSEnvelope{env: env, provider: providerAWS, awsRec: &rec})
		case cloud.GCPDNSRecordFactKind:
			rec, err := schemadecode.DecodeGCPDNSRecord(env)
			if err != nil {
				q, ok, fatal := factdecode.PartitionDecodeFailures(env, err)
				if fatal != nil {
					return nil, nil, fatal
				}
				if ok {
					quarantined = append(quarantined, q)
				}
				continue
			}
			decoded = append(decoded, decodedDNSEnvelope{env: env, provider: providerGCP, gcpRec: &rec})
		case cloud.AzureDNSRecordFactKind:
			rec, err := schemadecode.DecodeAzureDNSRecord(env)
			if err != nil {
				q, ok, fatal := factdecode.PartitionDecodeFailures(env, err)
				if fatal != nil {
					return nil, nil, fatal
				}
				if ok {
					quarantined = append(quarantined, q)
				}
				continue
			}
			decoded = append(decoded, decodedDNSEnvelope{env: env, provider: providerAzure, azureRec: &rec})
		case cloud.CloudflareDNSRecordFactKind:
			rec, err := schemadecode.DecodeCloudflareDNSRecord(env)
			if err != nil {
				q, ok, fatal := factdecode.PartitionDecodeFailures(env, err)
				if fatal != nil {
					return nil, nil, fatal
				}
				if ok {
					quarantined = append(quarantined, q)
				}
				continue
			}
			decoded = append(decoded, decodedDNSEnvelope{env: env, provider: providerCloudflare, cfRec: &rec})
		}
	}
	return decoded, quarantined, nil
}

func collectDistinctProviderAccounts(items []decodedDNSEnvelope) []providerAccountKey {
	seen := make(map[providerAccountKey]struct{})
	for _, item := range items {
		accountID := ""
		switch item.provider {
		case providerAWS:
			accountID = strings.TrimSpace(item.awsRec.AccountID)
		case providerGCP:
			accountID = strings.TrimSpace(payloadcore.FirstNonBlank(
				payloadcore.DerefString(item.gcpRec.ManagedZoneProjectID),
				gcpProjectIDFromFullName(item.gcpRec.ManagedZoneFullResourceName),
			))
		case providerAzure:
			accountID = strings.ToLower(strings.TrimSpace(azureSubscriptionIDFromARMID(payloadcore.FirstNonBlank(
				payloadcore.DerefString(item.azureRec.ZoneNormalizedID),
				item.azureRec.ZoneARMResourceID,
			))))
		case providerCloudflare:
			accountID = strings.TrimSpace(item.cfRec.AccountID)
		}
		if accountID != "" {
			seen[providerAccountKey{provider: item.provider, accountID: accountID}] = struct{}{}
		}
	}
	out := make([]providerAccountKey, 0, len(seen))
	for k := range seen {
		out = append(out, k)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].provider != out[j].provider {
			return out[i].provider < out[j].provider
		}
		return out[i].accountID < out[j].accountID
	})
	return out
}

func buildMaterializedDNSRows(
	intent reducercontract.Intent,
	items []decodedDNSEnvelope,
	idx *resourceJoinIndex,
	quarantined []factdecode.QuarantinedFact,
) ([]clouddns.Record, []map[string]any, []map[string]any, dnsTally) {
	tally := newDNSTally()
	for _, q := range quarantined {
		if provider := providerForFactKind(q.FactKind); provider != "" {
			tally.skippedInvalid[provider]++
		}
	}

	byUID := make(map[string]extractedDNSItem, len(items))
	for _, item := range items {
		var ex extractedDNSItem
		switch item.provider {
		case providerAWS:
			ex = buildAWSDNSItem(intent, item.env, *item.awsRec, idx)
		case providerGCP:
			ex = buildGCPDNSItem(intent, item.env, *item.gcpRec, idx)
		case providerAzure:
			ex = buildAzureDNSItem(intent, item.env, *item.azureRec, idx)
		case providerCloudflare:
			ex = buildCloudflareDNSItem(intent, item.env, *item.cfRec, idx)
		}
		if ex.record.RecordUID == "" {
			tally.skippedInvalid[item.provider]++
			continue
		}
		if prev, exists := byUID[ex.record.RecordUID]; !exists || ex.orderKey > prev.orderKey {
			byUID[ex.record.RecordUID] = ex
		}
	}

	selected := make([]extractedDNSItem, 0, len(byUID))
	for _, ex := range byUID {
		selected = append(selected, ex)
	}
	sort.Slice(selected, func(i, j int) bool {
		a, b := selected[i].record, selected[j].record
		if a.NormalizedRecordName != b.NormalizedRecordName {
			return a.NormalizedRecordName < b.NormalizedRecordName
		}
		if a.RecordType != b.RecordType {
			return a.RecordType < b.RecordType
		}
		if a.HostedZoneID != b.HostedZoneID {
			return a.HostedZoneID < b.HostedZoneID
		}
		return a.RecordUID < b.RecordUID
	})

	pgRecords := make([]clouddns.Record, 0, len(selected))
	nodeRows := make([]map[string]any, 0, len(selected))
	edgeRows := make([]map[string]any, 0, len(selected)*2)
	for _, ex := range selected {
		r := ex.record
		pgRecords = append(pgRecords, r)
		var ttlVal any
		if r.TTL != nil {
			ttlVal = *r.TTL
		}
		nodeRows = append(nodeRows, map[string]any{
			"uid":                         r.RecordUID,
			"provider":                    r.Provider,
			"account_id":                  r.AccountID,
			"region":                      r.Region,
			"hosted_zone_id":              r.HostedZoneID,
			"hosted_zone_name":            r.HostedZoneName,
			"record_name":                 r.RecordName,
			"normalized_record_name":      r.NormalizedRecordName,
			"record_type":                 r.RecordType,
			"ttl":                         ttlVal,
			"targets":                     r.Targets,
			"alias_target_dns_name":       r.AliasTargetDNSName,
			"alias_target_hosted_zone_id": r.AliasTargetHostedZoneID,
			"target_cloud_resource_uid":   r.TargetCloudResourceUID,
			"zone_cloud_resource_uid":     r.ZoneCloudResourceUID,
			"is_fingerprinted":            r.IsFingerprinted,
			"owning_repo_id":              r.OwningRepoID,
		})
		tally.totalMaterialized++
		if r.IsFingerprinted {
			tally.fingerprinted[r.Provider]++
		} else {
			tally.records[r.Provider]++
		}
		if r.ZoneCloudResourceUID != "" {
			edgeRows = append(edgeRows, map[string]any{
				"source_uid":        r.RecordUID,
				"target_uid":        r.ZoneCloudResourceUID,
				"relationship_type": string(edgetype.InZone),
				"provider":          r.Provider,
				"account_id":        r.AccountID,
				"resolution_mode":   "exact",
			})
			tally.inZoneEdges[r.Provider]++
			tally.totalEdges++
		} else if ex.zoneUnresolved {
			tally.zoneUnresolved[r.Provider]++
		}
		if r.TargetCloudResourceUID != "" {
			edgeRows = append(edgeRows, map[string]any{
				"source_uid":        r.RecordUID,
				"target_uid":        r.TargetCloudResourceUID,
				"relationship_type": string(edgetype.RoutesTo),
				"provider":          r.Provider,
				"account_id":        r.AccountID,
				"resolution_mode":   "exact",
			})
			tally.routesToEdges[r.Provider]++
			tally.totalEdges++
		} else if ex.targetAmbig {
			tally.targetAmbiguous[r.Provider]++
		} else if ex.targetMissing {
			tally.targetUnresolved[r.Provider]++
		}
	}
	return pgRecords, nodeRows, edgeRows, tally
}

func buildAWSDNSItem(intent reducercontract.Intent, env facts.Envelope, rec awsv1.DNSRecord, idx *resourceJoinIndex) extractedDNSItem {
	accountID := strings.TrimSpace(rec.AccountID)
	region := strings.TrimSpace(rec.Region)
	hostedZoneID := normalizeAWSZoneID(rec.HostedZoneID)
	recordName := strings.TrimSpace(rec.RecordName)
	normName := clouddns.NormalizeDNSName(payloadcore.FirstNonBlank(rec.NormalizedRecordName, recordName))
	recordType := strings.ToUpper(strings.TrimSpace(rec.RecordType))
	setID := strings.TrimSpace(payloadcore.DerefString(rec.SetIdentifier))
	if accountID == "" || hostedZoneID == "" || normName == "" || recordType == "" {
		return extractedDNSItem{}
	}
	uid := facts.StableID(dnsRecordLabel, map[string]any{
		"account_id":             accountID,
		"hosted_zone_id":         hostedZoneID,
		"normalized_record_name": normName,
		"provider":               providerAWS,
		"record_type":            recordType,
		"region":                 region,
		"set_identifier":         setID,
	})
	zoneUID := idx.resolveAWSZoneUID(accountID, hostedZoneID)
	zoneName := clouddns.NormalizeDNSName(payloadcore.FirstNonBlank(
		payloadcore.DerefString(rec.HostedZoneName),
		payloadcore.DerefString(rec.SourceHostedZoneName),
		idx.awsZoneNames[zoneUID],
	))

	var aliasDNS, aliasZone string
	var candidates []string
	targets := clouddns.NormalizeUnfingerprintedTargets(recordType, payloadcore.CleanFactFilterValues(rec.Values))
	if rec.AliasTarget != nil {
		aliasDNS = normalizeHostOrEndpointHost(payloadcore.FirstNonBlank(rec.AliasTarget.NormalizedDNSName, rec.AliasTarget.DNSName))
		aliasZone = normalizeAWSZoneID(rec.AliasTarget.HostedZoneID)
		if aliasDNS != "" {
			candidates = append(candidates, aliasDNS)
		}
	}
	if recordType == "A" || recordType == "AAAA" || recordType == "CNAME" {
		candidates = append(candidates, targets...)
	}
	targetUID, targetAmbig := idx.resolveAWSTargetUID(accountID, candidates)
	owningRepoID := idx.awsRepoByUID[targetUID]
	if owningRepoID == "" {
		owningRepoID = idx.awsRepoByUID[zoneUID]
	}
	return extractedDNSItem{
		record: clouddns.Record{
			RecordUID: uid, Provider: providerAWS, ScopeID: intent.ScopeID, GenerationID: intent.GenerationID,
			AccountID: accountID, Region: region, HostedZoneID: hostedZoneID, HostedZoneName: zoneName,
			RecordName: recordName, NormalizedRecordName: normName, RecordType: recordType, TTL: rec.TTL,
			Targets: targets, AliasTargetDNSName: aliasDNS, AliasTargetHostedZoneID: aliasZone,
			TargetCloudResourceUID: targetUID, ZoneCloudResourceUID: zoneUID,
			IsFingerprinted: false, OwningRepoID: owningRepoID,
		},
		orderKey:       payloadcore.SourceOrderKey(env),
		zoneUnresolved: zoneUID == "",
		targetMissing:  targetUID == "" && !targetAmbig && len(candidates) > 0,
		targetAmbig:    targetAmbig,
	}
}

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
	return extractedDNSItem{
		record: clouddns.Record{
			RecordUID: uid, Provider: providerGCP, ScopeID: intent.ScopeID, GenerationID: intent.GenerationID,
			AccountID: projectID, Region: "global", HostedZoneID: zoneFullName, HostedZoneName: zoneName,
			RecordName: displayName, NormalizedRecordName: clouddns.NormalizeDNSName(displayName), RecordType: recordType,
			TTL: rec.TTLSeconds, Targets: targets,
			ZoneCloudResourceUID: zoneUID, IsFingerprinted: fingerprinted,
		},
		orderKey:       payloadcore.SourceOrderKey(env),
		zoneUnresolved: zoneUID == "",
	}
}

func buildAzureDNSItem(intent reducercontract.Intent, env facts.Envelope, rec azurev1.DNSRecord, idx *resourceJoinIndex) extractedDNSItem {
	zoneARM := strings.TrimSpace(rec.ZoneARMResourceID)
	zoneNorm := strings.TrimSpace(payloadcore.DerefString(rec.ZoneNormalizedID))
	recordName := strings.TrimSpace(rec.RecordNameFingerprint)
	recordType := strings.ToUpper(strings.TrimSpace(rec.RecordType))
	canonicalZoneID := strings.ToLower(payloadcore.FirstNonBlank(zoneNorm, zoneARM))
	if canonicalZoneID == "" || recordName == "" || recordType == "" {
		return extractedDNSItem{}
	}
	subID := strings.ToLower(strings.TrimSpace(azureSubscriptionIDFromARMID(payloadcore.FirstNonBlank(zoneNorm, zoneARM))))
	uid := facts.StableID(dnsRecordLabel, map[string]any{
		"account_id":             subID,
		"hosted_zone_id":         canonicalZoneID,
		"normalized_record_name": recordName,
		"provider":               providerAzure,
		"record_type":            recordType,
	})
	zoneUID := idx.resolveAzureZoneUID(subID, zoneARM, zoneNorm)
	zoneName := payloadcore.FirstNonBlank(idx.azureZoneNames[zoneUID], clouddns.NormalizeDNSName(azureZoneNameFromARMID(canonicalZoneID)))
	var ttlPtr *int64
	if rec.TTLSeconds != nil {
		v := int64(*rec.TTLSeconds)
		ttlPtr = &v
	}
	return extractedDNSItem{
		record: clouddns.Record{
			RecordUID: uid, Provider: providerAzure, ScopeID: intent.ScopeID, GenerationID: intent.GenerationID,
			AccountID: subID, Region: "global", HostedZoneID: canonicalZoneID, HostedZoneName: zoneName,
			RecordName: recordName, NormalizedRecordName: clouddns.NormalizeDNSName(recordName), RecordType: recordType,
			TTL: ttlPtr, Targets: payloadcore.CleanFactFilterValues(rec.TargetFingerprints),
			ZoneCloudResourceUID: zoneUID, IsFingerprinted: true,
		},
		orderKey:       payloadcore.SourceOrderKey(env),
		zoneUnresolved: zoneUID == "",
	}
}

func (h Handler) siblingScopeLister() SiblingScopeLister {
	if h.SiblingScopes != nil {
		return h.SiblingScopes
	}
	if lister, ok := h.Store.(SiblingScopeLister); ok {
		return lister
	}
	return nil
}

func (h Handler) listPendingSiblingScopes(
	ctx context.Context,
	intentScopeID string,
	accounts []providerAccountKey,
) ([]string, error) {
	lister := h.siblingScopeLister()
	if lister == nil || len(accounts) == 0 {
		return nil, nil
	}
	seen := make(map[string]struct{})
	var pending []string
	for _, pair := range accounts {
		scopes, err := lister.ListAccountSiblingScopes(ctx, pair.provider, pair.accountID, intentScopeID)
		if err != nil {
			return nil, fmt.Errorf("list sibling cloud scopes for dns join (%s/%s): %w", pair.provider, pair.accountID, err)
		}
		for _, scope := range scopes {
			if scope.GenerationActive && scope.NodesCommitted {
				continue
			}
			if !scope.GenerationPending && !scope.GenerationActive {
				continue
			}
			if _, ok := seen[scope.ScopeID]; ok {
				continue
			}
			seen[scope.ScopeID] = struct{}{}
			pending = append(pending, scope.ScopeID)
		}
	}
	sort.Strings(pending)
	return pending, nil
}

func providerForFactKind(kind string) string {
	switch kind {
	case cloud.AWSDNSRecordFactKind:
		return providerAWS
	case cloud.GCPDNSRecordFactKind:
		return providerGCP
	case cloud.AzureDNSRecordFactKind:
		return providerAzure
	case cloud.CloudflareDNSRecordFactKind:
		return providerCloudflare
	default:
		return ""
	}
}
