// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package group

import (
	"net/netip"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

// Security-group rule source-kind discriminators the reducer keys on. They
// mirror the scanner envelope's normalized source kinds so the reducer does not
// re-derive which target family a rule names. Referenced-security-group and
// unknown endpoints are intentionally absent: a referenced group already has a
// CloudResource node and is not re-materialized here, and an unknown source
// materializes no endpoint node.
const (
	securityGroupRuleSourceCIDRIPv4   = "cidr_ipv4"
	securityGroupRuleSourceCIDRIPv6   = "cidr_ipv6"
	securityGroupRuleSourcePrefixList = "prefix_list"
)

// CidrBlock address-family property values, derived from the rule's source kind
// rather than re-parsed so the node's family always matches the rule's intent.
const (
	cidrBlockAddressFamilyIPv4 = "ipv4"
	cidrBlockAddressFamilyIPv6 = "ipv6"
)

// canonicalizeCIDR normalizes a CIDR string to its masked, lowercased network
// form (host bits zeroed, IPv6 zero-compressed) so two rules naming the same
// network with different host bits or casing converge on one endpoint node. It
// returns ok=false for an unparseable prefix so the caller materializes no node
// rather than fabricating a phantom endpoint.
func canonicalizeCIDR(value string) (string, bool) {
	prefix, err := netip.ParsePrefix(strings.TrimSpace(value))
	if err != nil {
		return "", false
	}
	return prefix.Masked().String(), true
}

// cidrBlockUID computes the stable CidrBlock node identity from the canonical
// CIDR and its address family.
func cidrBlockUID(canonicalCIDR, addressFamily string) string {
	return facts.StableID("CidrBlock", map[string]any{
		"address_family": addressFamily,
		"cidr":           canonicalCIDR,
	})
}

// prefixListUID computes the stable PrefixList node identity. Prefix-list ids are
// unique only within an account/region scope, so the identity folds both in.
func prefixListUID(accountID, region, prefixListID string) string {
	return facts.StableID("PrefixList", map[string]any{
		"account_id":     accountID,
		"prefix_list_id": prefixListID,
		"region":         region,
	})
}
