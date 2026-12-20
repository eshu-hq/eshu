// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"strings"

	cloudcatalog "github.com/eshu-hq/eshu/go/internal/query/cloud/catalog"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

// cloudRelationshipVerbCatalog registers the 10 static cloud security, network,
// and IAM verbs surfaced in POST /api/v0/relationships/catalog and
// POST /api/v0/relationships/edges. Every verb stamps r.scope_id on its edges
// (edgeScopeAttributable: true) and targets an endpoint without a standalone
// repo_id (target-unattributable in querycontract). EXPOSED_VIA is intentionally
// excluded from v1 because it spans four source labels.
var cloudRelationshipVerbCatalog = []relationshipVerbEntry{
	{
		verb:                  "ALLOWS_INGRESS",
		layer:                 "security",
		sourceLabel:           "CloudResource",
		sourceProperty:        "uid",
		evidence:              "Security group",
		detail:                "Security group allows ingress traffic through a security group rule",
		edgeScopeAttributable: true,
	},
	{
		verb:                  "ALLOWS_EGRESS",
		layer:                 "security",
		sourceLabel:           "CloudResource",
		sourceProperty:        "uid",
		evidence:              "Security group",
		detail:                "Security group allows egress traffic through a security group rule",
		edgeScopeAttributable: true,
	},
	{
		verb:                  "TO",
		layer:                 "security",
		sourceLabel:           "SecurityGroupRule",
		sourceProperty:        "uid",
		evidence:              "Security group",
		detail:                "Security group rule targets a CIDR block, prefix list, or peer security group",
		edgeScopeAttributable: true,
	},
	{
		verb:                  "CAN_PERFORM",
		layer:                 "security",
		sourceLabel:           "CloudResource",
		sourceProperty:        "uid",
		evidence:              "IAM effective permissions",
		detail:                "IAM principal can perform a catalogued sensitive action on a cloud resource",
		edgeScopeAttributable: true,
	},
	{
		verb:                  "CAN_PERFORM_BROAD",
		layer:                 "security",
		sourceLabel:           "CloudResource",
		sourceProperty:        "uid",
		evidence:              "IAM broad grants",
		detail:                "IAM principal holds a wildcard or broad permission scope",
		edgeScopeAttributable: true,
	},
	{
		verb:                  "CAN_ASSUME",
		layer:                 "security",
		sourceLabel:           "CloudResource",
		sourceProperty:        "uid",
		evidence:              "IAM trust policy",
		detail:                "IAM principal can assume a target IAM role",
		edgeScopeAttributable: true,
	},
	{
		verb:                  "CAN_ESCALATE_TO",
		layer:                 "security",
		sourceLabel:           "CloudResource",
		sourceProperty:        "uid",
		evidence:              "IAM privilege escalation",
		detail:                "IAM principal can escalate privileges to a target IAM principal",
		edgeScopeAttributable: true,
	},
	{
		verb:                  "CAN_REACH_LATERALLY",
		layer:                 "security",
		sourceLabel:           "CloudResource",
		sourceProperty:        "uid",
		evidence:              "VPC lateral reachability",
		detail:                "Cloud resource can reach another cloud resource laterally across VPC topology",
		edgeScopeAttributable: true,
	},
	{
		verb:                  "USES_PROFILE",
		layer:                 "security",
		sourceLabel:           "CloudResource",
		sourceProperty:        "uid",
		evidence:              "EC2 instance profile",
		detail:                "EC2 instance attaches an IAM instance profile",
		edgeScopeAttributable: true,
	},
	{
		verb:                  "HAS_ROLE",
		layer:                 "security",
		sourceLabel:           "CloudResource",
		sourceProperty:        "uid",
		evidence:              "IAM instance profile",
		detail:                "IAM instance profile attaches an IAM role",
		edgeScopeAttributable: true,
	},
}

// resolveRelationshipVerbEntry resolves rawVerb against the static
// relationshipVerbCatalog first, then against the closed AWS_* cloud topology
// verb set in query/cloud/catalog for POST /api/v0/relationships/edges only
// (never adding 700+ dynamic count queries to POST /api/v0/relationships/catalog).
func resolveRelationshipVerbEntry(rawVerb string) (relationshipVerbEntry, bool) {
	verb := strings.ToUpper(strings.TrimSpace(rawVerb))
	if verb == "" {
		return relationshipVerbEntry{}, false
	}
	if entry, ok := relationshipVerbByName[verb]; ok {
		return entry, true
	}
	canonical, ok := cloudcatalog.LookupAWSRelationshipVerb(verb)
	if !ok {
		return relationshipVerbEntry{}, false
	}
	return relationshipVerbEntry{
		verb:                  canonical,
		layer:                 "infra",
		sourceLabel:           "CloudResource",
		sourceProperty:        "uid",
		evidence:              "AWS topology",
		detail:                "AWS cloud resource topology relationship",
		edgeScopeAttributable: true,
	}, true
}

func relationshipEdgeExtraReturnColumns(entry relationshipVerbEntry) []string {
	if entry.verb == "TO" {
		return []string{"t.cidr AS target_cidr"}
	}
	return nil
}

// redactRelationshipEdgeTarget redacts private CidrBlock targets so neither raw
// private CIDRs nor deterministic CidrBlock.uid hashes are emitted on
// POST /api/v0/relationships/edges.
func redactRelationshipEdgeTarget(edge *relationshipEdge, row map[string]any) {
	if edge.TargetLabel != "CidrBlock" {
		return
	}
	rawCIDR := StringVal(row, "target_cidr")
	if redacted := querycontract.RedactCIDR(rawCIDR); redacted != "" {
		edge.TargetName = redacted
		return
	}
	edge.TargetID = ""
	edge.TargetName = querycontract.ClassifyCIDR(rawCIDR)
}
