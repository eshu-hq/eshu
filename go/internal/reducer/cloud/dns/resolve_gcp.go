// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package dns

import (
	"encoding/json"
	"math"
	"strconv"
	"strings"

	gcpv1 "github.com/eshu-hq/eshu-sdk/factschema/gcp/v1"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
	clouddns "github.com/eshu-hq/eshu/go/internal/storage/postgres/cloud/dns"
)

// GCP ROUTES_TO targets (#12263). Only hostnames that name one resource
// exactly are indexed: an App Engine application's default_hostname, and a
// Cloud Storage bucket behind the c.storage.googleapis.com CNAME, where the
// record name is the bucket name. Shared Google front ends such as
// ghs.googlehosted.com name no single resource and are never indexed. The
// collector reads no IP address, so A and AAAA records stay unresolved.
const (
	gcpAssetAppEngineApplication = "appengine.googleapis.com/Application"
	gcpAssetStorageBucket        = "storage.googleapis.com/Bucket"
	gcpStorageCNAMEHost          = "c.storage.googleapis.com"
	gcpStorageBucketPrefix       = "//storage.googleapis.com/projects/_/buckets/"
)

// indexGCPTarget records a resource a plaintext GCP record can route to,
// keyed by the resource's derivable project scope keys (project_id,
// attributes.project_number, attributes.project_id, or CAI ancestors), so a
// record joins only resources of its zone's project. The target UID always
// uses the collector's raw resource.ProjectID (including "" for App Engine
// and "_" for GCS buckets) so it matches gcp_resource_materialization byte
// for byte.
func (idx *resourceJoinIndex) indexGCPTarget(resource gcpv1.Resource) {
	fullName := strings.TrimSpace(resource.FullResourceName)
	if fullName == "" {
		return
	}
	projectKeys := gcpResourceProjectKeys(resource)
	if len(projectKeys) == 0 {
		return
	}
	rawProject := strings.TrimSpace(payloadcore.DerefString(resource.ProjectID))
	uid := payloadcore.CloudResourceUID(rawProject, strings.TrimSpace(payloadcore.DerefString(resource.Location)), resource.AssetType, fullName)
	switch resource.AssetType {
	case gcpAssetAppEngineApplication:
		attrs := payloadcore.PayloadMap(resource.Attributes, "attributes")
		if host := normalizeHostOrEndpointHost(payloadcore.SemanticPayloadString(attrs, "default_hostname")); host != "" {
			for _, pk := range projectKeys {
				addSetEntry(idx.gcpTargets, accountKey(pk, host), uid)
			}
		}
	case gcpAssetStorageBucket:
		if bucket, ok := strings.CutPrefix(fullName, gcpStorageBucketPrefix); ok && bucket != "" && !strings.Contains(bucket, "/") {
			lowerBucket := strings.ToLower(bucket)
			for _, pk := range projectKeys {
				addSetEntry(idx.gcpBuckets, accountKey(pk, lowerBucket), uid)
			}
		}
	}
}

// recordGCPZoneProjectKeys stores all project identifiers observed on a
// ManagedZone resource (project ID and project number) and cross-links them so
// DNS records in that zone match sibling targets keyed by project number.
func (idx *resourceJoinIndex) recordGCPZoneProjectKeys(zoneUID string, keys []string) {
	for _, k := range keys {
		addSetEntry(idx.gcpZoneProjectKeys, zoneUID, k)
		for _, other := range keys {
			if other != k {
				addSetEntry(idx.gcpProjectAliases, k, other)
			}
		}
	}
}

// gcpLookupProjectKeys returns all project keys associated with a DNS record's
// zone (the record's projectID plus any project numbers/IDs observed on the
// zone or aliased to projectID).
func (idx *resourceJoinIndex) gcpLookupProjectKeys(projectID, zoneUID string) []string {
	var keys []string
	if pk := usableGCPProject(projectID); pk != "" {
		keys = append(keys, pk)
		for alias := range idx.gcpProjectAliases[pk] {
			keys = append(keys, alias)
		}
	}
	for zk := range idx.gcpZoneProjectKeys[zoneUID] {
		keys = append(keys, zk)
	}
	return payloadcore.UniqueSortedStrings(keys)
}

// resolveGCPTargetUID resolves a plaintext record's hosts to one resource of
// the record's project. Two or more distinct matches are ambiguous and
// resolve to none.
func (idx *resourceJoinIndex) resolveGCPTargetUID(projectKeys []string, recordName string, hosts []string) (string, bool) {
	if len(projectKeys) == 0 {
		return "", false
	}
	if len(hosts) == 0 {
		return "", false
	}
	matched := make(map[string]struct{})
	normRecord := clouddns.NormalizeDNSName(recordName)
	for _, raw := range hosts {
		host := normalizeHostOrEndpointHost(raw)
		if host == "" {
			continue
		}
		for _, projectKey := range projectKeys {
			for uid := range idx.gcpTargets[accountKey(projectKey, host)] {
				matched[uid] = struct{}{}
			}
			if host == gcpStorageCNAMEHost && normRecord != "" {
				for uid := range idx.gcpBuckets[accountKey(projectKey, normRecord)] {
					matched[uid] = struct{}{}
				}
			}
		}
	}
	if len(matched) > 1 {
		return "", true
	}
	return uniqueUID(matched), false
}

func usableGCPProject(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "_" {
		return ""
	}
	return trimmed
}

func gcpResourceProjectKeys(resource gcpv1.Resource) []string {
	var keys []string
	add := func(v string) {
		if pk := usableGCPProject(v); pk != "" {
			keys = append(keys, pk)
		}
	}
	add(payloadcore.DerefString(resource.ProjectID))
	add(gcpProjectIDFromFullName(resource.FullResourceName))

	attrs := payloadcore.PayloadMap(resource.Attributes, "attributes")
	for _, m := range []map[string]any{attrs, resource.Attributes} {
		if len(m) == 0 {
			continue
		}
		add(payloadcore.SemanticPayloadString(m, "project_id"))
		add(gcpScalarString(m["project_number"]))
		for _, field := range []string{"ancestors", "ancestry"} {
			for _, item := range payloadcore.SemanticPayloadStringSlice(m, field) {
				if proj, ok := strings.CutPrefix(strings.TrimSpace(item), "projects/"); ok && !strings.Contains(proj, "/") {
					add(proj)
				}
			}
		}
	}
	return payloadcore.UniqueSortedStrings(keys)
}

func gcpScalarString(raw any) string {
	switch v := raw.(type) {
	case string:
		return strings.TrimSpace(v)
	case json.Number:
		return strings.TrimSpace(v.String())
	case int:
		return strconv.Itoa(v)
	case int64:
		return strconv.FormatInt(v, 10)
	case uint64:
		return strconv.FormatUint(v, 10)
	case float64:
		if math.Trunc(v) == v && !math.IsInf(v, 0) && !math.IsNaN(v) {
			return strconv.FormatInt(int64(v), 10)
		}
	}
	return ""
}
