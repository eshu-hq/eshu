// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package finding

import "strings"

// WarningCoversSlice reports whether a warning for service, as returned by
// WarningCoverageService, is coverage on an AWS scope with the given service
// slice. An unsliced scope (slice "") takes every service. A sliced scope takes
// only its own: its pass retracts the slice's service whenever it runs, so a
// warning for another service must neither count nor schedule it.
func WarningCoversSlice(service, slice string) bool {
	if slice == "" {
		return true
	}
	own, ok := WarningCoverageService(slice)
	return ok && own == service
}

// WarningCoverageService maps an aws_warning service_kind to the finding source
// service it is retraction coverage for: guardduty, securityhub, or inspector2
// (the legacy "inspector" token counts as inspector2). Any other service kind
// covers nothing. The projector's materialization trigger and the finding
// reducer share this set and WarningCoversSlice, so a warning that schedules a
// pass is a warning the pass counts.
func WarningCoverageService(serviceKind string) (string, bool) {
	switch service := strings.ToLower(strings.TrimSpace(serviceKind)); service {
	case "guardduty", "securityhub", "inspector2":
		return service, true
	case "inspector":
		return "inspector2", true
	default:
		return "", false
	}
}
