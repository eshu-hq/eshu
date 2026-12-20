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

// ClassifyCIDR classifies a CIDR prefix into an exposure class suitable for
// query-surface display without leaking private addressing. Unparseable input
// yields CIDRClassUnknown.
func ClassifyCIDR(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return CIDRClassUnknown
	}
	prefix, err := netip.ParsePrefix(raw)
	if err != nil {
		addr, addrErr := netip.ParseAddr(raw)
		if addrErr != nil {
			return CIDRClassUnknown
		}
		prefix = netip.PrefixFrom(addr, addr.BitLen())
	}
	if prefix.Bits() == 0 {
		return CIDRClassPublicAny
	}
	addr := prefix.Masked().Addr()
	if addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() {
		return CIDRClassLinkLocal
	}
	// netip.IsPrivate excludes CGNAT shared space; the contract treats it as private.
	if addr.IsPrivate() || netip.MustParsePrefix("100.64.0.0/10").Contains(addr) {
		return CIDRClassRFC1918
	}
	if addr.IsGlobalUnicast() {
		return CIDRClassPublicSpecific
	}
	return CIDRClassPrivateOther
}

// RedactCIDR returns the raw CIDR only when it is publicly routable
// (public_any or public_specific). Private, link-local, other, and unknown
// CIDRs yield an empty string so private addressing never leaks.
func RedactCIDR(raw string) string {
	switch ClassifyCIDR(raw) {
	case CIDRClassPublicAny, CIDRClassPublicSpecific:
		return strings.TrimSpace(raw)
	default:
		return ""
	}
}

// IsPublicCIDR reports whether raw is public_any or public_specific.
func IsPublicCIDR(raw string) bool {
	c := ClassifyCIDR(raw)
	return c == CIDRClassPublicAny || c == CIDRClassPublicSpecific
}
