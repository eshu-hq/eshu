// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package querycontract

import (
	"net/netip"
	"strings"
)

// CIDR exposure classes returned by ClassifyCIDR.
const (
	CIDRClassPublicAny      = "public_any"
	CIDRClassPublicSpecific = "public_specific"
	CIDRClassRFC1918        = "rfc1918"
	CIDRClassLinkLocal      = "link_local"
	CIDRClassPrivateOther   = "private_other"
	CIDRClassUnknown        = "unknown"
)

var privatePrefixes = []netip.Prefix{
	netip.MustParsePrefix("10.0.0.0/8"),
	netip.MustParsePrefix("172.16.0.0/12"),
	netip.MustParsePrefix("192.168.0.0/16"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("fc00::/7"),
}

var linkLocalPrefixes = []netip.Prefix{
	netip.MustParsePrefix("169.254.0.0/16"),
	netip.MustParsePrefix("fe80::/10"),
	netip.MustParsePrefix("ff02::/16"),
}

var otherNonPublicPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("127.0.0.0/8"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("224.0.0.0/4"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("::/128"),
	netip.MustParsePrefix("::1/128"),
	netip.MustParsePrefix("::ffff:0:0/96"),
	netip.MustParsePrefix("100::/64"),
	netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("ff00::/8"),
}

func parseCIDRPrefix(raw string) (netip.Prefix, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return netip.Prefix{}, false
	}
	prefix, err := netip.ParsePrefix(raw)
	if err != nil {
		addr, addrErr := netip.ParseAddr(raw)
		if addrErr != nil {
			return netip.Prefix{}, false
		}
		if addr.Zone() != "" {
			return netip.Prefix{}, false
		}
		prefix = netip.PrefixFrom(addr, addr.BitLen())
	}
	if prefix.Addr().Zone() != "" {
		return netip.Prefix{}, false
	}
	prefix = prefix.Masked()
	if prefix.Addr().Is4In6() && prefix.Bits() >= 96 {
		prefix = netip.PrefixFrom(prefix.Addr().Unmap(), prefix.Bits()-96).Masked()
	}
	return prefix, true
}

func prefixContainedIn(prefix netip.Prefix, table []netip.Prefix) bool {
	for _, p := range table {
		if p.Contains(prefix.Addr()) && p.Bits() <= prefix.Bits() {
			return true
		}
	}
	return false
}

func prefixOverlapsAny(prefix netip.Prefix) bool {
	for _, table := range [][]netip.Prefix{privatePrefixes, linkLocalPrefixes, otherNonPublicPrefixes} {
		for _, p := range table {
			if prefix.Overlaps(p) {
				return true
			}
		}
	}
	return false
}

func analyzeCIDR(raw string) (class string, redacted string, isPublic bool) {
	prefix, ok := parseCIDRPrefix(raw)
	if !ok {
		return CIDRClassUnknown, "", false
	}
	if prefix.Bits() == 0 {
		return CIDRClassPublicAny, prefix.Masked().String(), true
	}
	if prefixContainedIn(prefix, linkLocalPrefixes) {
		return CIDRClassLinkLocal, "", false
	}
	if prefixContainedIn(prefix, privatePrefixes) {
		return CIDRClassRFC1918, "", false
	}
	if prefixContainedIn(prefix, otherNonPublicPrefixes) {
		return CIDRClassPrivateOther, "", false
	}
	if prefixOverlapsAny(prefix) {
		return CIDRClassPublicSpecific, "", true
	}
	return CIDRClassPublicSpecific, prefix.Masked().String(), true
}

// ClassifyCIDR classifies a CIDR prefix into an exposure class suitable for
// query-surface display without leaking private addressing. Unparseable input
// and zoned addresses yield CIDRClassUnknown.
func ClassifyCIDR(raw string) string {
	class, _, _ := analyzeCIDR(raw)
	return class
}

// RedactCIDR returns the masked CIDR only when it is purely publicly routable.
// Private, link-local, other, unknown, and public supernets overlapping
// non-public space yield an empty string so private addressing never leaks.
func RedactCIDR(raw string) string {
	_, redacted, _ := analyzeCIDR(raw)
	return redacted
}

// IsPublicCIDR reports whether raw is public_any or public_specific.
func IsPublicCIDR(raw string) bool {
	_, _, isPublic := analyzeCIDR(raw)
	return isPublic
}
