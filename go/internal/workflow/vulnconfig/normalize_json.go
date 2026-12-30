// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package vulnconfig

import "strings"

// NormalizeJSONDocument trims a raw collector configuration document,
// mapping blank input to the empty JSON object. Configuration validators
// across the collector-instance config family share this normalization so a
// missing document and an explicit "{}" validate identically. It lives in
// this package because the vulnerability-intelligence validators are its
// widest users; the remaining config validators in go/internal/workflow import
// this package and call it directly.
func NormalizeJSONDocument(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "{}"
	}
	return trimmed
}
