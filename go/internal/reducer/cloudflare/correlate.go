// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudflare

import (
	"fmt"
	"net/netip"
	"strings"

	awsv1 "github.com/eshu-hq/eshu-sdk/factschema/aws/v1"
	gcpv1 "github.com/eshu-hq/eshu-sdk/factschema/gcp/v1"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
	"github.com/eshu-hq/eshu/go/internal/reducer/schemadecode"
	pgcloudflare "github.com/eshu-hq/eshu/go/internal/storage/postgres/cloudflare"
	payloadstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/payload"
)

const (
	// ReasonNoMatchingOrigin indicates a proxied Cloudflare target matched zero active origins.
	ReasonNoMatchingOrigin = "no_matching_origin"
	// ReasonAmbiguousOriginMatch indicates a proxied Cloudflare target matched >1 distinct origins.
	ReasonAmbiguousOriginMatch = "ambiguous_origin_match"
	// ReasonTargetRedacted indicates a proxied Cloudflare DNS target was redacted upstream.
	ReasonTargetRedacted = "target_redacted"

	dualstackPrefix = "dualstack."

	resolutionModeHostnameExact = "hostname_exact"
	resolutionModeIPUnique      = "ip_unique"
)

type originCandidate struct {
	UID              string
	Provider         string
	AccountID        string
	Region           string
	ResourceType     string
	ARN              string
	ResourceID       string
	SecurityGroupIDs []string
}

type sgIngressRule struct {
	GroupID     string
	SourceKind  string
	SourceValue string
	IsInternet  *bool
}

type albAction struct {
	Type string
}

type albCondition struct {
	Field            string
	HTTPHeaderName   string
	HTTPHeaderValues []string
	HostHeaderValues []string
}

type albListener struct {
	ARN            string
	Port           int
	DefaultActions []albAction
}

type albRule struct {
	ListenerARN string
	Priority    string
	IsDefault   bool
	Actions     []albAction
	Conditions  []albCondition
}

type originIndex struct {
	byHostname                map[string]map[string]originCandidate
	byIP                      map[string]map[string]originCandidate
	sgIngressByID             map[string][]sgIngressRule
	listenersByALB            map[string][]albListener
	rulesByListener           map[string][]albRule
	candidatesTruncated       bool
	securityEvidenceTruncated bool
	truncated                 bool
}

type originMatchResult struct {
	Matched          bool
	Candidate        originCandidate
	ResolutionMode   string
	UnresolvedReason string
}

func normalizeHostname(raw string) string {
	trimmed := strings.ToLower(strings.TrimSpace(raw))
	return strings.TrimSuffix(trimmed, ".")
}

func buildOriginIndex(factsList pgcloudflare.OriginCandidateFacts) (*originIndex, error) {
	idx := &originIndex{
		byHostname:      make(map[string]map[string]originCandidate),
		byIP:            make(map[string]map[string]originCandidate),
		sgIngressByID:   make(map[string][]sgIngressRule),
		listenersByALB:  make(map[string][]albListener),
		rulesByListener: make(map[string][]albRule),
	}
	for item := range factsList.All() {
		if item.Payload == "" {
			continue
		}
		payload, err := payloadstore.UnmarshalFactPayload([]byte(item.Payload))
		if err != nil {
			return nil, fmt.Errorf("unmarshal origin candidate fact %s (%s): %w", item.FactID, item.FactKind, err)
		}
		env := facts.Envelope{
			ScopeID:       item.ScopeID,
			GenerationID:  item.GenerationID,
			FactKind:      item.FactKind,
			SchemaVersion: defaultSchemaVersionForCandidate(item.FactKind),
			ObservedAt:    item.ObservedAt,
			Payload:       payload,
		}
		switch item.FactKind {
		case cloud.AWSResourceFactKind:
			res, err := schemadecode.DecodeAWSResource(env)
			if err != nil {
				continue
			}
			idx.addAWSResource(awsOriginResourceInput{
				AccountID:          res.AccountID,
				Region:             res.Region,
				ResourceType:       res.ResourceType,
				ResourceID:         res.ResourceID,
				ARN:                payloadcore.DerefString(res.ARN),
				Attributes:         res.Attributes,
				CorrelationAnchors: res.CorrelationAnchors,
			})
		case cloud.AWSSecurityGroupRuleFactKind:
			rule, err := schemadecode.DecodeAWSSecurityGroupRule(env)
			if err != nil {
				continue
			}
			idx.addAWSSecurityGroupRule(rule)
		case cloud.GCPCloudResourceFactKind:
			res, err := schemadecode.DecodeGCPCloudResource(env)
			if err != nil {
				continue
			}
			idx.addGCPResource(res)
		}
	}
	return idx, nil
}

func defaultSchemaVersionForCandidate(factKind string) string {
	if factKind == cloud.GCPCloudResourceFactKind {
		return cloud.GCPCloudResourceSchemaVersion
	}
	return "1.0.0"
}

type awsOriginResourceInput struct {
	AccountID          string
	Region             string
	ResourceType       string
	ResourceID         string
	ARN                string
	Attributes         map[string]any
	CorrelationAnchors []string
}

func (idx *originIndex) addAWSResource(res awsOriginResourceInput) {
	resourceID := strings.TrimSpace(res.ResourceID)
	arn := strings.TrimSpace(res.ARN)
	if resourceID == "" {
		resourceID = arn
	}
	if res.ResourceType == "" || resourceID == "" || strings.TrimSpace(res.AccountID) == "" {
		return
	}
	attrs := payloadcore.PayloadMap(res.Attributes, "attributes")
	if len(attrs) == 0 {
		attrs = res.Attributes
	}
	uid := payloadcore.CloudResourceUID(res.AccountID, res.Region, res.ResourceType, resourceID)

	switch res.ResourceType {
	case "aws_elbv2_load_balancer", "aws_elb_load_balancer":
		sgs := append(
			payloadcore.SemanticPayloadStringSlice(attrs, "security_groups"),
			payloadcore.SemanticPayloadStringSlice(attrs, "security_group_ids")...,
		)
		cand := originCandidate{
			UID:              uid,
			Provider:         "aws",
			AccountID:        strings.TrimSpace(res.AccountID),
			Region:           strings.TrimSpace(res.Region),
			ResourceType:     res.ResourceType,
			ARN:              payloadcore.FirstNonBlank(arn, resourceID),
			ResourceID:       resourceID,
			SecurityGroupIDs: payloadcore.UniqueSortedStrings(sgs),
		}
		if dnsName := normalizeHostname(payloadcore.SemanticPayloadString(attrs, "dns_name")); dnsName != "" {
			idx.indexAWSELBHostname(dnsName, cand)
		}
		for _, ip := range extractExplicitIPs(attrs, res.CorrelationAnchors) {
			idx.addIPCandidate(ip, cand)
		}

	case "aws_cloudfront_distribution":
		cand := originCandidate{
			UID:          uid,
			Provider:     "aws",
			AccountID:    strings.TrimSpace(res.AccountID),
			Region:       strings.TrimSpace(res.Region),
			ResourceType: res.ResourceType,
			ARN:          payloadcore.FirstNonBlank(arn, resourceID),
			ResourceID:   resourceID,
		}
		if domainName := normalizeHostname(payloadcore.SemanticPayloadString(attrs, "domain_name")); domainName != "" {
			idx.addHostCandidate(domainName, cand)
		}
		for _, alias := range payloadcore.SemanticPayloadStringSlice(attrs, "aliases") {
			if norm := normalizeHostname(alias); norm != "" {
				idx.addHostCandidate(norm, cand)
			}
		}

	case "aws_elbv2_listener":
		lbARN := strings.TrimSpace(payloadcore.SemanticPayloadString(attrs, "load_balancer_arn"))
		listenerARN := payloadcore.FirstNonBlank(arn, resourceID)
		if lbARN == "" || listenerARN == "" {
			return
		}
		idx.listenersByALB[lbARN] = append(idx.listenersByALB[lbARN], albListener{
			ARN:            listenerARN,
			Port:           payloadcore.PayloadInt(attrs, "port"),
			DefaultActions: parseALBActions(attrs["default_actions"]),
		})

	case "aws_elbv2_rule":
		listenerARN := strings.TrimSpace(payloadcore.SemanticPayloadString(attrs, "listener_arn"))
		if listenerARN == "" {
			return
		}
		isDefault := payloadcore.PayloadBool(attrs, "is_default")
		idx.rulesByListener[listenerARN] = append(idx.rulesByListener[listenerARN], albRule{
			ListenerARN: listenerARN,
			Priority:    strings.TrimSpace(payloadcore.SemanticPayloadString(attrs, "priority")),
			IsDefault:   isDefault,
			Actions:     parseALBActions(attrs["actions"]),
			Conditions:  parseALBConditions(attrs["conditions"]),
		})

	case "aws_ec2_security_group_rule":
		groupID := strings.TrimSpace(payloadcore.SemanticPayloadString(attrs, "group_id"))
		if groupID == "" || payloadcore.PayloadBool(attrs, "is_egress") {
			return
		}
		idx.addEC2FallbackSGRule(groupID, attrs)
	}
}

func (idx *originIndex) addEC2FallbackSGRule(groupID string, attrs map[string]any) {
	if cidr := strings.TrimSpace(payloadcore.SemanticPayloadString(attrs, "cidr_ipv4")); cidr != "" {
		isNet := cidr == "0.0.0.0/0"
		idx.sgIngressByID[groupID] = append(idx.sgIngressByID[groupID], sgIngressRule{
			GroupID:     groupID,
			SourceKind:  "cidr_ipv4",
			SourceValue: cidr,
			IsInternet:  &isNet,
		})
	}
	if cidr := strings.TrimSpace(payloadcore.SemanticPayloadString(attrs, "cidr_ipv6")); cidr != "" {
		isNet := cidr == "::/0"
		idx.sgIngressByID[groupID] = append(idx.sgIngressByID[groupID], sgIngressRule{
			GroupID:     groupID,
			SourceKind:  "cidr_ipv6",
			SourceValue: cidr,
			IsInternet:  &isNet,
		})
	}
	if pl := strings.TrimSpace(payloadcore.SemanticPayloadString(attrs, "prefix_list_id")); pl != "" {
		f := false
		idx.sgIngressByID[groupID] = append(idx.sgIngressByID[groupID], sgIngressRule{
			GroupID:     groupID,
			SourceKind:  "prefix_list",
			SourceValue: pl,
			IsInternet:  &f,
		})
	}
	ref := ""
	if refMap := payloadcore.PayloadMap(attrs, "referenced_group"); len(refMap) > 0 {
		ref = strings.TrimSpace(payloadcore.SemanticPayloadString(refMap, "group_id"))
	}
	if ref == "" {
		ref = strings.TrimSpace(payloadcore.SemanticPayloadString(attrs, "referenced_group_id"))
	}
	if ref != "" {
		f := false
		idx.sgIngressByID[groupID] = append(idx.sgIngressByID[groupID], sgIngressRule{
			GroupID:     groupID,
			SourceKind:  "referenced_security_group",
			SourceValue: ref,
			IsInternet:  &f,
		})
	}
}

func (idx *originIndex) addAWSSecurityGroupRule(rule awsv1.SecurityGroupRule) {
	if !strings.EqualFold(strings.TrimSpace(rule.Direction), "ingress") || strings.TrimSpace(rule.GroupID) == "" {
		return
	}
	gid := strings.TrimSpace(rule.GroupID)
	idx.sgIngressByID[gid] = append(idx.sgIngressByID[gid], sgIngressRule{
		GroupID:     gid,
		SourceKind:  strings.ToLower(strings.TrimSpace(rule.SourceKind)),
		SourceValue: strings.TrimSpace(rule.SourceValue),
		IsInternet:  payloadcore.CloneBoolPointer(rule.IsInternet),
	})
}

func (idx *originIndex) addGCPResource(res gcpv1.Resource) {
	fullName := strings.TrimSpace(res.FullResourceName)
	assetType := strings.TrimSpace(res.AssetType)
	projectID := strings.TrimSpace(payloadcore.DerefString(res.ProjectID))
	location := strings.TrimSpace(payloadcore.DerefString(res.Location))
	if fullName == "" || assetType == "" {
		return
	}
	attrs := payloadcore.PayloadMap(res.Attributes, "attributes")
	if len(attrs) == 0 {
		attrs = res.Attributes
	}
	cand := originCandidate{
		UID:          payloadcore.CloudResourceUID(projectID, location, assetType, fullName),
		Provider:     "gcp",
		AccountID:    projectID,
		Region:       location,
		ResourceType: assetType,
		ResourceID:   fullName,
	}
	for _, hostKey := range []string{"dns_name", "host"} {
		if h := normalizeHostname(payloadcore.SemanticPayloadString(attrs, hostKey)); h != "" && !strings.Contains(h, "/") {
			idx.addHostCandidate(h, cand)
		}
	}
	for _, sliceKey := range []string{"hosts", "aliases"} {
		for _, item := range payloadcore.SemanticPayloadStringSlice(attrs, sliceKey) {
			if h := normalizeHostname(item); h != "" && !strings.Contains(h, "/") {
				idx.addHostCandidate(h, cand)
			}
		}
	}
	for _, anchor := range res.CorrelationAnchors {
		trimmed := strings.TrimSpace(anchor)
		if trimmed == "" || strings.Contains(trimmed, "/") {
			continue
		}
		if ip, err := netip.ParseAddr(trimmed); err == nil {
			idx.addIPCandidate(ip.String(), cand)
			continue
		}
		if norm := normalizeHostname(trimmed); norm != "" && strings.Contains(norm, ".") {
			idx.addHostCandidate(norm, cand)
		}
	}
	for _, ip := range extractExplicitIPs(attrs, nil) {
		idx.addIPCandidate(ip, cand)
	}
}

func extractExplicitIPs(attrs map[string]any, anchors []string) []string {
	var candidates []string
	for _, key := range []string{"ip_address", "external_ip"} {
		if raw := strings.TrimSpace(payloadcore.SemanticPayloadString(attrs, key)); raw != "" {
			candidates = append(candidates, raw)
		}
	}
	candidates = append(candidates, payloadcore.SemanticPayloadStringSlice(attrs, "ip_addresses")...)
	candidates = append(candidates, anchors...)

	var out []string
	seen := make(map[string]struct{})
	for _, raw := range candidates {
		ip, err := netip.ParseAddr(strings.TrimSpace(raw))
		if err != nil {
			continue
		}
		norm := ip.String()
		if _, ok := seen[norm]; !ok {
			seen[norm] = struct{}{}
			out = append(out, norm)
		}
	}
	return out
}

func (idx *originIndex) indexAWSELBHostname(host string, cand originCandidate) {
	idx.addHostCandidate(host, cand)
	if strings.HasPrefix(host, dualstackPrefix) {
		idx.addHostCandidate(strings.TrimPrefix(host, dualstackPrefix), cand)
	} else {
		idx.addHostCandidate(dualstackPrefix+host, cand)
	}
}

func (idx *originIndex) addHostCandidate(host string, cand originCandidate) {
	if host == "" {
		return
	}
	if idx.byHostname[host] == nil {
		idx.byHostname[host] = make(map[string]originCandidate)
	}
	idx.byHostname[host][cand.UID] = cand
}

func (idx *originIndex) addIPCandidate(ip string, cand originCandidate) {
	if ip == "" {
		return
	}
	if idx.byIP[ip] == nil {
		idx.byIP[ip] = make(map[string]originCandidate)
	}
	idx.byIP[ip][cand.UID] = cand
}

func parseALBActions(raw any) []albAction {
	items := payloadcore.MapSlice(raw)
	if len(items) == 0 {
		return nil
	}
	out := make([]albAction, 0, len(items))
	for _, item := range items {
		t := strings.ToLower(strings.TrimSpace(payloadcore.SemanticPayloadString(item, "type")))
		if t != "" {
			out = append(out, albAction{Type: t})
		}
	}
	return out
}

func parseALBConditions(raw any) []albCondition {
	items := payloadcore.MapSlice(raw)
	if len(items) == 0 {
		return nil
	}
	out := make([]albCondition, 0, len(items))
	for _, item := range items {
		out = append(out, albCondition{
			Field:            strings.ToLower(strings.TrimSpace(payloadcore.SemanticPayloadString(item, "field"))),
			HTTPHeaderName:   strings.TrimSpace(payloadcore.SemanticPayloadString(item, "http_header_name")),
			HTTPHeaderValues: payloadcore.SemanticPayloadStringSlice(item, "http_header_values"),
			HostHeaderValues: payloadcore.SemanticPayloadStringSlice(item, "host_header_values"),
		})
	}
	return out
}

func resolveOrigin(rec dnsRecordInput, idx *originIndex) originMatchResult {
	if !rec.Proxied {
		return originMatchResult{}
	}
	if rec.TargetRedacted {
		return originMatchResult{UnresolvedReason: ReasonTargetRedacted}
	}
	if idx != nil && idx.candidatesTruncated {
		return originMatchResult{UnresolvedReason: OriginPostureReasonOriginEvidenceTruncated}
	}
	target := normalizeHostname(rec.NormalizedTarget)
	if target == "" {
		return originMatchResult{UnresolvedReason: ReasonNoMatchingOrigin}
	}
	if idx == nil {
		return originMatchResult{UnresolvedReason: ReasonNoMatchingOrigin}
	}
	if ip, err := netip.ParseAddr(target); err == nil {
		matches := idx.byIP[ip.String()]
		return pickSingleOrigin(matches, resolutionModeIPUnique)
	}
	return pickSingleOrigin(idx.byHostname[target], resolutionModeHostnameExact)
}

func pickSingleOrigin(matches map[string]originCandidate, mode string) originMatchResult {
	switch len(matches) {
	case 0:
		return originMatchResult{UnresolvedReason: ReasonNoMatchingOrigin}
	case 1:
		for _, cand := range matches {
			return originMatchResult{Matched: true, Candidate: cand, ResolutionMode: mode}
		}
	}
	return originMatchResult{UnresolvedReason: ReasonAmbiguousOriginMatch}
}
