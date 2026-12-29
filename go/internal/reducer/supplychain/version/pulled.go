// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package version

import (
	"strings"
)

// ClassifyAdvisorySource maps the source-fact payload's collector source name
// and the advisory identifier prefix to a logical advisory source name. OSV
// transports advisories from many upstream feeds (GHSA, PYSEC, MAL, RUSTSEC,
// GO, etc.), so the prefix decides which logical source we attribute to.
func ClassifyAdvisorySource(payloadSource string, advisoryID string) string {
	source := strings.ToLower(strings.TrimSpace(payloadSource))
	id := strings.ToUpper(strings.TrimSpace(advisoryID))
	switch source {
	case "osv":
		switch {
		case strings.HasPrefix(id, "GHSA-"):
			return "ghsa"
		case strings.HasPrefix(id, "PYSEC-"):
			return "pysec"
		case strings.HasPrefix(id, "GO-"):
			return "osv-go"
		case strings.HasPrefix(id, "RUSTSEC-"):
			return "rustsec"
		case strings.HasPrefix(id, "MAL-"):
			return "osv-malicious"
		default:
			return "osv"
		}
	case "":
		// Default to nvd for the legacy test envelopes that did not stamp a
		// source field. The reducer must still classify them rather than
		// emitting an empty provenance row.
		return "nvd"
	default:
		return source
	}
}
