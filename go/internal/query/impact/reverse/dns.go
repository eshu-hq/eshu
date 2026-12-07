// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reverse

import (
	"context"
	"sort"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/query/impact/deployment"
	"github.com/eshu-hq/eshu/go/internal/query/impact/ownership"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

// LookupDNSCandidatesCypher seeks DNSRecord nodes by uid/id, normalized_record_name,
// or exact record_name using dedicated indexes without NodeByLabelScan.
const LookupDNSCandidatesCypher = `
CALL {
  MATCH (d:DNSRecord {id: $selector})
  RETURN d
  UNION
  MATCH (d:DNSRecord {normalized_record_name: $normalized_selector})
  RETURN d
  UNION
  MATCH (d:DNSRecord {record_name: $selector})
  RETURN d
}
RETURN DISTINCT coalesce(d.id, d.uid, '') AS id,
       coalesce(d.uid, d.id, '') AS uid,
       coalesce(d.record_name, d.name, '') AS name,
       coalesce(d.record_name, d.name, '') AS record_name,
       coalesce(d.normalized_record_name, '') AS normalized_record_name,
       coalesce(d.record_type, '') AS record_type,
       coalesce(d.provider, '') AS provider,
       coalesce(d.hosted_zone_id, '') AS hosted_zone_id,
       coalesce(d.hosted_zone_name, '') AS hosted_zone_name,
       coalesce(d.owning_repo_id, '') AS owning_repo_id
ORDER BY id, record_type, hosted_zone_id
LIMIT $limit
`

const (
	// DNSRouteToEdgeType matches the canonical #12224 DNSRecord -> CloudResource routing edge.
	DNSRouteToEdgeType = "ROUTES_TO"
	// DNSInZoneEdgeType matches the canonical #12224 DNSRecord -> CloudResource zone edge.
	DNSInZoneEdgeType = "IN_ZONE"
	dnsEdgePattern    = DNSRouteToEdgeType + "|" + DNSInZoneEdgeType
)

// ResolveDNSMetadataAndTargetsCypher fetches exact DNSRecord metadata plus linked
// CloudResource targets reachable via ROUTES_TO or IN_ZONE.
const ResolveDNSMetadataAndTargetsCypher = `
MATCH (d:DNSRecord {id: $dns_id})
OPTIONAL MATCH (d)-[rel:` + dnsEdgePattern + `]->(c:CloudResource)
RETURN coalesce(d.uid, d.id, '') AS uid,
       coalesce(d.id, d.uid, '') AS id,
       coalesce(d.record_name, d.name, '') AS record_name,
       coalesce(d.normalized_record_name, '') AS normalized_record_name,
       coalesce(d.record_type, '') AS record_type,
       coalesce(d.provider, '') AS provider,
       coalesce(d.account_id, '') AS account_id,
       coalesce(d.region, '') AS region,
       coalesce(d.hosted_zone_id, '') AS hosted_zone_id,
       coalesce(d.hosted_zone_name, '') AS hosted_zone_name,
       d.targets AS targets,
       coalesce(d.alias_target_dns_name, '') AS alias_target_dns_name,
       coalesce(d.alias_target_hosted_zone_id, '') AS alias_target_hosted_zone_id,
       coalesce(d.target_cloud_resource_uid, '') AS target_cloud_resource_uid,
       coalesce(d.zone_cloud_resource_uid, '') AS zone_cloud_resource_uid,
       d.is_fingerprinted AS is_fingerprinted,
       coalesce(d.owning_repo_id, '') AS owning_repo_id,
       type(rel) AS edge_type,
       coalesce(c.uid, c.id, '') AS cloud_uid,
       coalesce(c.id, c.uid, '') AS cloud_id,
       coalesce(c.name, '') AS cloud_name,
       coalesce(c.resource_type, c.data_type, c.kind, '') AS cloud_resource_type,
       coalesce(c.provider, c.source_system, '') AS cloud_provider,
       coalesce(c.account_id, '') AS cloud_account_id,
       coalesce(c.region, '') AS cloud_region,
       coalesce(c.arn, '') AS cloud_arn,
       coalesce(c.resource_id, '') AS cloud_resource_id,
       coalesce(c.owning_repo_id, '') AS cloud_owning_repo_id
ORDER BY edge_type, cloud_uid
LIMIT $limit
`

// DNSCandidate is one resolved :DNSRecord match prior to target expansion.
type DNSCandidate struct {
	ID                   string
	UID                  string
	Name                 string
	RecordName           string
	NormalizedRecordName string
	RecordType           string
	Provider             string
	HostedZoneID         string
	HostedZoneName       string
	OwningRepoID         string
}

// Map converts DNSCandidate into an API response map.
func (c DNSCandidate) Map() map[string]any {
	return querycontract.CompactStringMap(map[string]any{
		"id":                     c.ID,
		"uid":                    c.UID,
		"name":                   c.Name,
		"labels":                 []string{"DNSRecord"},
		"record_name":            c.RecordName,
		"normalized_record_name": c.NormalizedRecordName,
		"record_type":            c.RecordType,
		"resource_type":          c.RecordType,
		"provider":               c.Provider,
		"hosted_zone_id":         c.HostedZoneID,
		"hosted_zone_name":       c.HostedZoneName,
		"repo_id":                c.OwningRepoID,
	})
}

// NormalizeDNSName canonicalizes an FQDN for normalized_record_name index seeks.
func NormalizeDNSName(raw string) string {
	return strings.ToLower(strings.TrimSuffix(strings.TrimSpace(raw), "."))
}

// LookupDNSCandidates finds :DNSRecord candidates matching selector by id,
// normalized_record_name, or record_name.
func LookupDNSCandidates(
	ctx context.Context,
	graph querycontract.GraphQuery,
	selector string,
	limit int,
) ([]DNSCandidate, error) {
	if graph == nil {
		return nil, nil
	}
	trimmed := strings.TrimSpace(selector)
	if trimmed == "" {
		return nil, nil
	}
	if limit <= 0 || limit > deployment.ImpactAnchorCandidateLimit {
		limit = deployment.ImpactAnchorCandidateLimit
	}
	rows, err := graph.Run(ctx, LookupDNSCandidatesCypher, map[string]any{
		"selector":            trimmed,
		"normalized_selector": NormalizeDNSName(trimmed),
		"limit":               limit,
	})
	if err != nil {
		return nil, err
	}
	return decodeDNSCandidates(rows), nil
}

func decodeDNSCandidates(rows []map[string]any) []DNSCandidate {
	seen := make(map[string]struct{}, len(rows))
	out := make([]DNSCandidate, 0, len(rows))
	for _, row := range rows {
		id := querycontract.FirstNonEmptyString(querycontract.StringVal(row, "id"), querycontract.StringVal(row, "uid"))
		if id == "" {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		uid := querycontract.FirstNonEmptyString(querycontract.StringVal(row, "uid"), id)
		recName := querycontract.FirstNonEmptyString(querycontract.StringVal(row, "record_name"), querycontract.StringVal(row, "name"))
		out = append(out, DNSCandidate{
			ID:                   id,
			UID:                  uid,
			Name:                 querycontract.FirstNonEmptyString(recName, id),
			RecordName:           recName,
			NormalizedRecordName: querycontract.FirstNonEmptyString(querycontract.StringVal(row, "normalized_record_name"), NormalizeDNSName(recName)),
			RecordType:           querycontract.StringVal(row, "record_type"),
			Provider:             querycontract.StringVal(row, "provider"),
			HostedZoneID:         querycontract.StringVal(row, "hosted_zone_id"),
			HostedZoneName:       querycontract.StringVal(row, "hosted_zone_name"),
			OwningRepoID:         querycontract.StringVal(row, "owning_repo_id"),
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].ID != out[j].ID {
			return out[i].ID < out[j].ID
		}
		return out[i].HostedZoneID < out[j].HostedZoneID
	})
	return out
}

// ResolveTraceDNSStart resolves a trace_resource_to_code start token if it names
// a :DNSRecord. Returns (anchor, matchedUngranted, ambiguousCandidates, err).
func ResolveTraceDNSStart(
	ctx context.Context,
	graph querycontract.GraphQuery,
	checker ownership.Checker,
	access querycontract.RepositoryAccessFilter,
	start string,
) (*deployment.ResolvedImpactAnchor, bool, []DNSCandidate, error) {
	if access.Empty() {
		return nil, false, nil, nil
	}
	candidates, err := LookupDNSCandidates(ctx, graph, start, deployment.ImpactAnchorCandidateLimit)
	if err != nil {
		return nil, false, nil, err
	}
	if len(candidates) == 0 {
		return nil, false, nil, nil
	}

	granted, err := FilterDNSCandidatesForAccess(ctx, checker, access, candidates)
	if err != nil {
		return nil, false, nil, err
	}
	if len(granted) == 0 {
		return nil, true, nil, nil
	}
	if len(granted) > 1 {
		return nil, false, granted, nil
	}
	c := granted[0]
	return &deployment.ResolvedImpactAnchor{
		ID:     c.ID,
		UID:    c.UID,
		Name:   c.Name,
		Label:  "DNSRecord",
		Labels: []string{"DNSRecord"},
		RepoID: c.OwningRepoID,
	}, false, nil, nil
}

// FilterDNSCandidatesForAccess admits only DNSRecord candidates owned by access.
func FilterDNSCandidatesForAccess(
	ctx context.Context,
	checker ownership.Checker,
	access querycontract.RepositoryAccessFilter,
	candidates []DNSCandidate,
) ([]DNSCandidate, error) {
	if !access.Scoped() {
		return candidates, nil
	}
	if access.Empty() {
		return nil, nil
	}
	nodes := make([]ownership.Node, 0, len(candidates))
	for _, c := range candidates {
		nodes = append(nodes, ownership.Node{
			ID:     c.ID,
			UID:    c.UID,
			Name:   c.Name,
			RepoID: c.OwningRepoID,
			Labels: []string{"DNSRecord"},
		})
	}
	verdict, err := checker.Check(ctx, access, nodes)
	if err != nil {
		return nil, err
	}
	out := make([]DNSCandidate, 0, len(candidates))
	for i, c := range candidates {
		if c.OwningRepoID != "" {
			if access.AllowsRepositoryID(c.OwningRepoID) {
				out = append(out, c)
			}
			continue
		}
		if verdict.Admits(nodes[i]) {
			out = append(out, c)
		}
	}
	return out, nil
}

// ResolveDNSMetadataAndTargets resolves DNSRecord metadata and granted CloudResource
// targets via ROUTES_TO/IN_ZONE edges.
func ResolveDNSMetadataAndTargets(
	ctx context.Context,
	graph querycontract.GraphQuery,
	checker ownership.Checker,
	access querycontract.RepositoryAccessFilter,
	dnsID string,
	limit int,
) (metadata map[string]any, targets []map[string]any, targetCloudUIDs []string, truncated bool, err error) {
	if graph == nil || strings.TrimSpace(dnsID) == "" {
		return nil, nil, nil, false, nil
	}
	if limit <= 0 || limit > 200 {
		limit = 200
	}
	rows, err := graph.Run(ctx, ResolveDNSMetadataAndTargetsCypher, map[string]any{
		"dns_id": dnsID,
		"limit":  limit + 1,
	})
	if err != nil {
		return nil, nil, nil, false, err
	}
	if len(rows) == 0 {
		return nil, nil, nil, false, nil
	}
	truncated = len(rows) > limit

	first := rows[0]
	ownerRepo := querycontract.StringVal(first, "owning_repo_id")
	meta := querycontract.CompactStringMap(map[string]any{
		"uid":                         querycontract.StringVal(first, "uid"),
		"id":                          querycontract.StringVal(first, "id"),
		"record_name":                 querycontract.StringVal(first, "record_name"),
		"normalized_record_name":      querycontract.StringVal(first, "normalized_record_name"),
		"record_type":                 querycontract.StringVal(first, "record_type"),
		"provider":                    querycontract.StringVal(first, "provider"),
		"account_id":                  querycontract.StringVal(first, "account_id"),
		"region":                      querycontract.StringVal(first, "region"),
		"hosted_zone_id":              querycontract.StringVal(first, "hosted_zone_id"),
		"hosted_zone_name":            querycontract.StringVal(first, "hosted_zone_name"),
		"alias_target_dns_name":       querycontract.StringVal(first, "alias_target_dns_name"),
		"alias_target_hosted_zone_id": querycontract.StringVal(first, "alias_target_hosted_zone_id"),
		"target_cloud_resource_uid":   querycontract.StringVal(first, "target_cloud_resource_uid"),
		"zone_cloud_resource_uid":     querycontract.StringVal(first, "zone_cloud_resource_uid"),
	})
	if rawTargets := querycontract.StringSliceVal(first, "targets"); len(rawTargets) > 0 {
		meta["targets"] = rawTargets
	}
	if fp, ok := first["is_fingerprinted"].(bool); ok {
		meta["is_fingerprinted"] = fp
	}
	if ownerRepo != "" && (!access.Scoped() || access.AllowsRepositoryID(ownerRepo)) {
		meta["owning_repo_id"] = ownerRepo
	}

	rawCloudTargets := make([]map[string]any, 0, len(rows))
	var checkNodes []ownership.Node
	for _, row := range rows {
		cloudUID := querycontract.StringVal(row, "cloud_uid")
		if cloudUID == "" {
			continue
		}
		edgeType := querycontract.StringVal(row, "edge_type")
		cloudOwner := querycontract.StringVal(row, "cloud_owning_repo_id")
		target := querycontract.CompactStringMap(map[string]any{
			"uid":           cloudUID,
			"id":            querycontract.FirstNonEmptyString(querycontract.StringVal(row, "cloud_id"), cloudUID),
			"name":          querycontract.StringVal(row, "cloud_name"),
			"resource_type": querycontract.StringVal(row, "cloud_resource_type"),
			"provider":      querycontract.StringVal(row, "cloud_provider"),
			"account_id":    querycontract.StringVal(row, "cloud_account_id"),
			"region":        querycontract.StringVal(row, "cloud_region"),
			"environment":   querycontract.StringVal(row, "cloud_environment"),
			"arn":           querycontract.StringVal(row, "cloud_arn"),
			"resource_id":   querycontract.StringVal(row, "cloud_resource_id"),
			"edge_type":     edgeType,
		})
		if cloudOwner != "" && (!access.Scoped() || access.AllowsRepositoryID(cloudOwner)) {
			target["owning_repo_id"] = cloudOwner
		}
		target["_raw_owner"] = cloudOwner
		rawCloudTargets = append(rawCloudTargets, target)
		checkNodes = append(checkNodes, ownership.Node{
			ID:     cloudUID,
			UID:    cloudUID,
			RepoID: cloudOwner,
			Labels: []string{"CloudResource"},
		})
	}

	var verdict ownership.Verdict
	if access.Scoped() && len(checkNodes) > 0 {
		verdict, err = checker.Check(ctx, access, checkNodes)
		if err != nil {
			return nil, nil, nil, false, err
		}
		if verdict.Capped() {
			truncated = true
		}
	}

	seenTargetKey := make(map[string]struct{}, len(rawCloudTargets))
	seenUID := make(map[string]struct{}, len(rawCloudTargets))
	for i, target := range rawCloudTargets {
		cloudOwner := querycontract.StringVal(target, "_raw_owner")
		delete(target, "_raw_owner")
		if access.Scoped() {
			directAllowed := cloudOwner != "" && access.AllowsRepositoryID(cloudOwner)
			if !directAllowed && !verdict.Admits(checkNodes[i]) {
				continue
			}
		}
		uid := querycontract.StringVal(target, "uid")
		edgeType := querycontract.StringVal(target, "edge_type")
		key := edgeType + ":" + uid
		if _, dup := seenTargetKey[key]; !dup {
			seenTargetKey[key] = struct{}{}
			targets = append(targets, target)
		}
		if _, dup := seenUID[uid]; !dup {
			seenUID[uid] = struct{}{}
			targetCloudUIDs = append(targetCloudUIDs, uid)
		}
	}
	if len(targets) > limit {
		targets = targets[:limit]
		truncated = true
	}
	sort.Strings(targetCloudUIDs)
	if len(targetCloudUIDs) > limit {
		targetCloudUIDs = targetCloudUIDs[:limit]
		truncated = true
	}
	return meta, targets, targetCloudUIDs, truncated, nil
}
