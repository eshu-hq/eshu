// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package dns

import (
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
// keyed by project, so a record joins only resources of its zone's project.
func (idx *resourceJoinIndex) indexGCPTarget(resource gcpv1.Resource) {
	fullName := strings.TrimSpace(resource.FullResourceName)
	project := strings.TrimSpace(payloadcore.DerefString(resource.ProjectID))
	if fullName == "" || project == "" {
		return
	}
	uid := payloadcore.CloudResourceUID(project, strings.TrimSpace(payloadcore.DerefString(resource.Location)), resource.AssetType, fullName)
	switch resource.AssetType {
	case gcpAssetAppEngineApplication:
		attrs := payloadcore.PayloadMap(resource.Attributes, "attributes")
		if host := normalizeHostOrEndpointHost(payloadcore.SemanticPayloadString(attrs, "default_hostname")); host != "" {
			addSetEntry(idx.gcpTargets, accountKey(project, host), uid)
		}
	case gcpAssetStorageBucket:
		if bucket, ok := strings.CutPrefix(fullName, gcpStorageBucketPrefix); ok && bucket != "" && !strings.Contains(bucket, "/") {
			addSetEntry(idx.gcpBuckets, accountKey(project, strings.ToLower(bucket)), uid)
		}
	}
}

// resolveGCPTargetUID resolves a plaintext record's hosts to one resource of
// the record's project. Two or more distinct matches are ambiguous and
// resolve to none.
func (idx *resourceJoinIndex) resolveGCPTargetUID(projectID, recordName string, hosts []string) (string, bool) {
	if projectID == "" || len(hosts) == 0 {
		return "", false
	}
	matched := make(map[string]struct{})
	for _, raw := range hosts {
		host := normalizeHostOrEndpointHost(raw)
		if host == "" {
			continue
		}
		for uid := range idx.gcpTargets[accountKey(projectID, host)] {
			matched[uid] = struct{}{}
		}
		if host == gcpStorageCNAMEHost && recordName != "" {
			for uid := range idx.gcpBuckets[accountKey(projectID, clouddns.NormalizeDNSName(recordName))] {
				matched[uid] = struct{}{}
			}
		}
	}
	if len(matched) > 1 {
		return "", true
	}
	return uniqueUID(matched), false
}
