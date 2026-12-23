// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package dns

import (
	"net/netip"
	"net/url"
	"strings"

	awsv1 "github.com/eshu-hq/eshu-sdk/factschema/aws/v1"
	azurev1 "github.com/eshu-hq/eshu-sdk/factschema/azure/v1"
	gcpv1 "github.com/eshu-hq/eshu-sdk/factschema/gcp/v1"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
	"github.com/eshu-hq/eshu/go/internal/reducer/schemadecode"
	clouddns "github.com/eshu-hq/eshu/go/internal/storage/postgres/cloud/dns"
	payloadstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/payload"
)

const (
	providerAWS        = "aws"
	providerGCP        = "gcp"
	providerAzure      = "azure"
	providerCloudflare = "cloudflare"

	awsResourceRoute53HostedZone    = "aws_route53_hosted_zone"
	awsResourceELBv2LoadBalancer    = "aws_elbv2_load_balancer"
	awsResourceELBLoadBalancer      = "aws_elb_load_balancer"
	awsResourceCloudFrontDist       = "aws_cloudfront_distribution"
	awsResourceAPIGatewayDomainName = "aws_apigateway_domain_name"
	awsResourceAPIGatewayRESTAPI    = "aws_apigateway_rest_api"
	awsResourceAPIGatewayStage      = "aws_apigateway_stage"
	awsResourceAPIGatewayV2API      = "aws_apigatewayv2_api"
	awsResourceS3Bucket             = "aws_s3_bucket"
	gcpDNSAssetPrefix               = "dns.googleapis.com/"
	gcpDNSManagedZoneKind           = "ManagedZone"
	azureResourceDNSZone            = "microsoft.network/dnszones"
	azureResourcePrivateDNSZone     = "microsoft.network/privatednszones"
)

type resourceJoinIndex struct {
	awsZones            map[string]map[string]struct{}
	awsZoneNames        map[string]string
	awsTargets          map[string]map[string]struct{}
	awsS3Buckets        map[string]map[string]struct{}
	awsRepoByUID        map[string]string
	gcpZones            map[string]map[string]struct{}
	gcpZoneNames        map[string]string
	gcpZoneProjectKeys  map[string]map[string]struct{}
	gcpProjectAliases   map[string]map[string]struct{}
	gcpTargets          map[string]map[string]struct{}
	gcpBuckets          map[string]map[string]struct{}
	azureZones          map[string]map[string]struct{}
	azureZoneNames      map[string]string
	cloudflareZones     map[string]map[string]struct{}
	cloudflareZoneNames map[string]string
}

func newResourceJoinIndex() *resourceJoinIndex {
	return &resourceJoinIndex{
		awsZones:            make(map[string]map[string]struct{}),
		awsZoneNames:        make(map[string]string),
		awsTargets:          make(map[string]map[string]struct{}),
		awsS3Buckets:        make(map[string]map[string]struct{}),
		awsRepoByUID:        make(map[string]string),
		gcpZones:            make(map[string]map[string]struct{}),
		gcpZoneNames:        make(map[string]string),
		gcpZoneProjectKeys:  make(map[string]map[string]struct{}),
		gcpProjectAliases:   make(map[string]map[string]struct{}),
		gcpTargets:          make(map[string]map[string]struct{}),
		gcpBuckets:          make(map[string]map[string]struct{}),
		azureZones:          make(map[string]map[string]struct{}),
		azureZoneNames:      make(map[string]string),
		cloudflareZones:     make(map[string]map[string]struct{}),
		cloudflareZoneNames: make(map[string]string),
	}
}

func (idx *resourceJoinIndex) indexEnvelope(env facts.Envelope) {
	switch env.FactKind {
	case cloud.AWSResourceFactKind:
		resource, err := schemadecode.DecodeAWSResource(env)
		if err != nil {
			return
		}
		idx.indexAWSResource(resource)
	case cloud.GCPCloudResourceFactKind:
		resource, err := schemadecode.DecodeGCPCloudResource(env)
		if err != nil {
			return
		}
		idx.indexGCPResource(resource)
	case cloud.AzureCloudResourceFactKind:
		resource, err := schemadecode.DecodeAzureCloudResource(env)
		if err != nil {
			return
		}
		idx.indexAzureResource(resource)
	case cloud.CloudflareZoneFactKind:
		zone, err := schemadecode.DecodeCloudflareZone(env)
		if err != nil {
			return
		}
		idx.indexCloudflareZone(zone)
	}
}

func (idx *resourceJoinIndex) indexAccountResourceFacts(rows []clouddns.AccountResourceFact, currentScopeID string) {
	for _, row := range rows {
		if row.ScopeID == currentScopeID {
			continue
		}
		if len(row.Payload) == 0 {
			continue
		}
		payload, err := payloadstore.UnmarshalFactPayload(row.Payload)
		if err != nil {
			continue
		}
		idx.indexEnvelope(facts.Envelope{
			ScopeID:       row.ScopeID,
			GenerationID:  row.GenerationID,
			FactKind:      row.FactKind,
			SchemaVersion: "1.0.0",
			ObservedAt:    row.ObservedAt,
			Payload:       payload,
		})
	}
}

func (idx *resourceJoinIndex) indexAWSResource(resource awsv1.Resource) {
	resourceID := strings.TrimSpace(resource.ResourceID)
	if resourceID == "" {
		resourceID = strings.TrimSpace(payloadcore.DerefString(resource.ARN))
	}
	if resource.ResourceType == "" || resourceID == "" || strings.TrimSpace(resource.AccountID) == "" {
		return
	}
	accountID := strings.TrimSpace(resource.AccountID)
	uid := payloadcore.CloudResourceUID(accountID, resource.Region, resource.ResourceType, resourceID)
	attrs := payloadcore.PayloadMap(resource.Attributes, "attributes")

	if resource.Tags != nil {
		if repoID := strings.TrimSpace((*resource.Tags)["eshu:repo_id"]); repoID != "" {
			idx.awsRepoByUID[uid] = repoID
		}
	}

	switch resource.ResourceType {
	case awsResourceRoute53HostedZone:
		if zoneID := normalizeAWSZoneID(resourceID); zoneID != "" {
			addSetEntry(idx.awsZones, accountKey(accountID, zoneID), uid)
		}
		if attrZoneID := normalizeAWSZoneID(payloadcore.SemanticPayloadString(attrs, "route53_hosted_zone_id")); attrZoneID != "" {
			addSetEntry(idx.awsZones, accountKey(accountID, attrZoneID), uid)
		}
		zoneName := clouddns.NormalizeDNSName(payloadcore.FirstNonBlank(
			payloadcore.DerefString(resource.Name),
			payloadcore.SemanticPayloadString(attrs, "normalized_name"),
		))
		if zoneName != "" {
			idx.awsZoneNames[uid] = zoneName
		}

	case awsResourceELBv2LoadBalancer, awsResourceELBLoadBalancer:
		if dnsHost := normalizeHostOrEndpointHost(payloadcore.SemanticPayloadString(attrs, "dns_name")); dnsHost != "" {
			idx.addAWSHostVariant(accountID, dnsHost, uid, true)
		}

	case awsResourceCloudFrontDist:
		if domainName := normalizeHostOrEndpointHost(payloadcore.SemanticPayloadString(attrs, "domain_name")); domainName != "" {
			idx.addAWSHostVariant(accountID, domainName, uid, false)
		}
		for _, alias := range payloadcore.SemanticPayloadStringSlice(attrs, "aliases") {
			if host := normalizeHostOrEndpointHost(alias); host != "" {
				idx.addAWSHostVariant(accountID, host, uid, false)
			}
		}

	case awsResourceAPIGatewayDomainName, awsResourceAPIGatewayRESTAPI, awsResourceAPIGatewayStage, awsResourceAPIGatewayV2API:
		for _, key := range []string{"regional_domain_name", "distribution_domain_name", "endpoint"} {
			if host := normalizeHostOrEndpointHost(payloadcore.SemanticPayloadString(attrs, key)); host != "" {
				idx.addAWSHostVariant(accountID, host, uid, false)
			}
		}

	case awsResourceS3Bucket:
		if redirectHost := normalizeHostOrEndpointHost(payloadcore.SemanticPayloadString(attrs, "website_redirect_host_name")); redirectHost != "" {
			idx.addAWSHostVariant(accountID, redirectHost, uid, false)
		}
		bucketName := strings.ToLower(strings.TrimSpace(payloadcore.FirstNonBlank(
			payloadcore.DerefString(resource.Name),
			s3BucketNameFromARN(payloadcore.DerefString(resource.ARN)),
			resourceID,
		)))
		if bucketName != "" {
			addSetEntry(idx.awsS3Buckets, accountKey(accountID, bucketName), uid)
		}
	}
}

func (idx *resourceJoinIndex) addAWSHostVariant(accountID, host, uid string, includeDualstack bool) {
	addSetEntry(idx.awsTargets, accountKey(accountID, host), uid)
	if !includeDualstack {
		return
	}
	bare := strings.TrimPrefix(host, "dualstack.")
	addSetEntry(idx.awsTargets, accountKey(accountID, bare), uid)
	addSetEntry(idx.awsTargets, accountKey(accountID, "dualstack."+bare), uid)
}

func (idx *resourceJoinIndex) indexGCPResource(resource gcpv1.Resource) {
	if resource.AssetType != gcpDNSAssetPrefix+gcpDNSManagedZoneKind {
		idx.indexGCPTarget(resource)
		return
	}
	fullName := strings.TrimSpace(resource.FullResourceName)
	if fullName == "" {
		return
	}
	rawProjectID := strings.TrimSpace(payloadcore.DerefString(resource.ProjectID))
	location := strings.TrimSpace(payloadcore.DerefString(resource.Location))
	uid := payloadcore.CloudResourceUID(rawProjectID, location, resource.AssetType, fullName)

	projectKey := payloadcore.FirstNonBlank(usableGCPProject(rawProjectID), gcpProjectIDFromFullName(fullName))
	addSetEntry(idx.gcpZones, accountKey(projectKey, fullName), uid)
	addSetEntry(idx.gcpZones, accountKey("", fullName), uid)
	idx.recordGCPZoneProjectKeys(uid, gcpResourceProjectKeys(resource))

	zoneName := payloadcore.FirstNonBlank(
		strings.TrimSpace(payloadcore.DerefString(resource.DisplayName)),
		gcpManagedZoneNameFromFullName(fullName),
	)
	if zoneName != "" {
		idx.gcpZoneNames[uid] = zoneName
	}
}

func (idx *resourceJoinIndex) indexAzureResource(resource azurev1.CloudResource) {
	rt := strings.ToLower(strings.TrimSpace(resource.ResourceType))
	if rt != azureResourceDNSZone && rt != azureResourcePrivateDNSZone {
		return
	}
	normID := strings.TrimSpace(payloadcore.DerefString(resource.NormalizedResourceID))
	resourceID := normID
	if resourceID == "" {
		resourceID = strings.TrimSpace(resource.ARMResourceID)
	}
	if resourceID == "" || strings.TrimSpace(resource.SubscriptionID) == "" {
		return
	}
	subID := strings.ToLower(strings.TrimSpace(resource.SubscriptionID))
	uid := payloadcore.CloudResourceUID(resource.SubscriptionID, resource.Location, resource.ResourceType, resourceID)

	if armLower := strings.ToLower(strings.TrimSpace(resource.ARMResourceID)); armLower != "" {
		addSetEntry(idx.azureZones, accountKey(subID, armLower), uid)
	}
	if normID != "" {
		addSetEntry(idx.azureZones, accountKey(subID, strings.ToLower(normID)), uid)
	}
	zoneName := payloadcore.FirstNonBlank(
		strings.TrimSpace(payloadcore.DerefString(resource.ResourceName)),
		azureZoneNameFromARMID(resourceID),
	)
	if zoneName != "" {
		idx.azureZoneNames[uid] = clouddns.NormalizeDNSName(zoneName)
	}
}

func (idx *resourceJoinIndex) resolveAWSZoneUID(accountID, hostedZoneID string) string {
	norm := normalizeAWSZoneID(hostedZoneID)
	if accountID == "" || norm == "" {
		return ""
	}
	return uniqueUID(idx.awsZones[accountKey(accountID, norm)])
}

func (idx *resourceJoinIndex) resolveGCPZoneUID(projectID, fullResourceName string) string {
	fullName := strings.TrimSpace(fullResourceName)
	if fullName == "" {
		return ""
	}
	if projectID != "" {
		if uid := uniqueUID(idx.gcpZones[accountKey(projectID, fullName)]); uid != "" {
			return uid
		}
	}
	return uniqueUID(idx.gcpZones[accountKey("", fullName)])
}

func (idx *resourceJoinIndex) resolveAzureZoneUID(subscriptionID, armID, normalizedID string) string {
	sub := strings.ToLower(strings.TrimSpace(subscriptionID))
	if sub == "" {
		return ""
	}
	matches := make(map[string]struct{})
	for _, candidate := range []string{armID, normalizedID} {
		lower := strings.ToLower(strings.TrimSpace(candidate))
		if lower == "" {
			continue
		}
		for uid := range idx.azureZones[accountKey(sub, lower)] {
			matches[uid] = struct{}{}
		}
	}
	return uniqueUID(matches)
}

func (idx *resourceJoinIndex) resolveCloudflareZoneUID(accountID, zoneID string) string {
	acct := strings.TrimSpace(accountID)
	zid := strings.TrimSpace(zoneID)
	if acct == "" || zid == "" {
		return ""
	}
	return uniqueUID(idx.cloudflareZones[accountKey(acct, zid)])
}

func (idx *resourceJoinIndex) resolveAWSTargetUID(accountID string, hosts []string) (uid string, ambiguous bool) {
	if accountID == "" || len(hosts) == 0 {
		return "", false
	}
	matched := make(map[string]struct{})
	for _, rawHost := range hosts {
		host := normalizeHostOrEndpointHost(rawHost)
		if host == "" {
			continue
		}
		if _, err := netip.ParseAddr(host); err == nil {
			continue
		}
		for candidateUID := range idx.awsTargets[accountKey(accountID, host)] {
			matched[candidateUID] = struct{}{}
		}
		if bucket, ok := s3BucketNameFromEndpointHost(host); ok {
			for candidateUID := range idx.awsS3Buckets[accountKey(accountID, bucket)] {
				matched[candidateUID] = struct{}{}
			}
		}
	}
	if len(matched) > 1 {
		return "", true
	}
	return uniqueUID(matched), false
}

func addSetEntry(m map[string]map[string]struct{}, key, val string) {
	set := m[key]
	if set == nil {
		set = make(map[string]struct{}, 1)
		m[key] = set
	}
	set[val] = struct{}{}
}

func uniqueUID(set map[string]struct{}) string {
	if len(set) != 1 {
		return ""
	}
	for uid := range set {
		return uid
	}
	return ""
}

func accountKey(accountID, key string) string {
	return accountID + "|" + key
}

func normalizeAWSZoneID(zoneID string) string {
	trimmed := strings.TrimSpace(zoneID)
	trimmed = strings.TrimPrefix(trimmed, "/hostedzone/")
	return strings.TrimSpace(trimmed)
}

func normalizeHostOrEndpointHost(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if strings.Contains(trimmed, "://") {
		parsed, err := url.Parse(trimmed)
		if err == nil && parsed.Hostname() != "" {
			trimmed = parsed.Hostname()
		}
	} else if idx := strings.IndexByte(trimmed, '/'); idx >= 0 {
		trimmed = trimmed[:idx]
	}
	return clouddns.NormalizeDNSName(trimmed)
}

func s3BucketNameFromARN(arn string) string {
	if idx := strings.Index(arn, ":::"); idx >= 0 {
		return strings.TrimSpace(arn[idx+3:])
	}
	return ""
}

func s3BucketNameFromEndpointHost(host string) (string, bool) {
	var trimmedSuffix bool
	var base string
	switch {
	case strings.HasSuffix(host, ".amazonaws.com"):
		base = strings.TrimSuffix(host, ".amazonaws.com")
		trimmedSuffix = true
	case strings.HasSuffix(host, ".amazonaws.com.cn"):
		base = strings.TrimSuffix(host, ".amazonaws.com.cn")
		trimmedSuffix = true
	}
	if !trimmedSuffix || base == "" {
		return "", false
	}
	for _, marker := range []string{".s3-website-", ".s3-website.", ".s3.", ".s3-"} {
		if idx := strings.Index(base, marker); idx > 0 {
			return base[:idx], true
		}
	}
	if strings.HasSuffix(base, ".s3") {
		bucket := strings.TrimSuffix(base, ".s3")
		if bucket != "" {
			return bucket, true
		}
	}
	return "", false
}

func gcpProjectIDFromFullName(fullName string) string {
	parts := strings.Split(strings.TrimSpace(fullName), "/")
	for i := 0; i+1 < len(parts); i++ {
		if parts[i] == "projects" && strings.TrimSpace(parts[i+1]) != "" {
			return strings.TrimSpace(parts[i+1])
		}
	}
	return ""
}

func gcpManagedZoneNameFromFullName(fullName string) string {
	parts := strings.Split(strings.TrimSpace(fullName), "/")
	for i := 0; i+1 < len(parts); i++ {
		if parts[i] == "managedZones" && strings.TrimSpace(parts[i+1]) != "" {
			return strings.TrimSpace(parts[i+1])
		}
	}
	return ""
}

func azureSubscriptionIDFromARMID(armID string) string {
	parts := strings.Split(strings.TrimSpace(armID), "/")
	for i := 0; i+1 < len(parts); i++ {
		if strings.EqualFold(parts[i], "subscriptions") && strings.TrimSpace(parts[i+1]) != "" {
			return strings.TrimSpace(parts[i+1])
		}
	}
	return ""
}

func azureZoneNameFromARMID(armID string) string {
	parts := strings.Split(strings.TrimSuffix(strings.TrimSpace(armID), "/"), "/")
	if len(parts) == 0 {
		return ""
	}
	return strings.TrimSpace(parts[len(parts)-1])
}
