// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package finding

import "strings"

var knownFindingSourceServices = []string{
	"config",
	"guardduty",
	"health",
	"inspector",
	"inspector2",
	"securityhub",
}

// KnownFindingSourceServices returns a copy of the closed, sorted set of AWS
// cloud security finding source feeds retracted when GraphWriter operates
// without a read probe so a vanished feed still retracts stale nodes on
// zero-finding generations. It includes the legacy inspector token, which
// older nodes carry (#12543).
func KnownFindingSourceServices() []string {
	return append([]string(nil), knownFindingSourceServices...)
}

// DedicatedServiceSlice returns the canonical service that the slice of a
// 4-part AWS scope ID (aws:<account>:<region>:<slice>) is dedicated to, or ""
// when it is dedicated to none. The in-core freshness planner names a slice
// after one scanner, but a component-extension activation takes any operator
// label, so a slice such as core is a shard that collects several services and
// reads like an unsliced scope. A shard named after a dedicated service that
// also collects others still reads as that one service: nothing in the scope ID
// or the facts says otherwise, so the coordinator refuses such an AWS
// activation at startup (eshu-hq/eshu#12543).
func DedicatedServiceSlice(slice string) string {
	switch name := strings.ToLower(strings.TrimSpace(slice)); name {
	case "guardduty", "securityhub", "config", "health":
		return name
	case "inspector2", "inspector":
		return "inspector2"
	case "trustedadvisor", "trusted_advisor":
		return "trustedadvisor"
	case "organizations", "org":
		return "organizations"
	default:
		return ""
	}
}

// WarningCoversSlice reports whether a warning for service, as returned by
// WarningCoverageService, is coverage on an AWS scope with the given service
// slice. An unsliced scope, or one whose slice DedicatedServiceSlice does not
// recognize, takes every service. A dedicated slice takes only its own: a
// finding-service slice's pass retracts that service whenever it runs, so a
// warning for another service must neither count nor schedule it.
func WarningCoversSlice(service, slice string) bool {
	dedicated := DedicatedServiceSlice(slice)
	return dedicated == "" || dedicated == service
}

// WarningAccountMatches reports whether a warning's account_id belongs to the
// scope's account. An empty scopeAccount (a non-AWS or unparsed scope) skips
// the check. A warning for another account is never coverage, the same way the
// finding reducer quarantines a finding whose account_id differs from its
// scope's.
func WarningAccountMatches(warningAccount, scopeAccount string) bool {
	return scopeAccount == "" || strings.TrimSpace(warningAccount) == scopeAccount
}

// IsTransientTrustedAdvisorErrorClass reports whether a decoded
// trustedadvisor aws_warning error_class is transient: throttled or
// network_timeout, the awscarry transientErrorClasses. The class alone
// decides, whatever the warning_kind, effect, or provider error_code (a
// ClaimBudgetExhausted or DeadlineExceeded warning is network_timeout).
// A transient Trusted Advisor warning is not retraction coverage: on
// non-sole-loader claims (multi-region or without attributes.claim_regions),
// no carried TA rows protect the prior checks (awscarry ruling K2), so
// counting it would retract them on a failure the next pass may clear.
// Single-region sole-loader claims (#12482) carry prior TA facts under the
// carry age bound so TA facts themselves cover TA while carried; the
// exclusion remains in place for non-sole-loader claims (which still do not
// carry TA) until multi-region overlapping emitters have per-loader
// completion evidence. Every other decoded class covers: access_denied,
// permission_denied, not_found, loader_error, and a missing class. The
// projector's materialization trigger and the finding reducer share this
// predicate, so a warning that schedules a pass is a warning the pass counts.
func IsTransientTrustedAdvisorErrorClass(errorClass string) bool {
	switch strings.ToLower(strings.TrimSpace(errorClass)) {
	case "throttled", "network_timeout":
		return true
	default:
		return false
	}
}

// WarningCoverageService maps an aws_warning service_kind to the service it
// is retraction coverage for in the finding materialization pass: guardduty,
// securityhub, or inspector2 as a finding source service (the legacy
// "inspector" token counts as inspector2), or trustedadvisor for Trusted
// Advisor checks ("trusted_advisor" counts as trustedadvisor). A
// trustedadvisor warning covers Trusted Advisor checks only; it is not
// finding evidence, and a transient one (IsTransientTrustedAdvisorErrorClass)
// covers nothing. Any other service kind covers nothing. The projector's
// materialization trigger and the finding reducer share this set,
// WarningCoversSlice, and WarningAccountMatches, so a warning that schedules
// a pass is a warning the pass counts.
func WarningCoverageService(serviceKind string) (string, bool) {
	switch service := strings.ToLower(strings.TrimSpace(serviceKind)); service {
	case "guardduty", "securityhub", "inspector2", "trustedadvisor":
		return service, true
	case "inspector":
		return "inspector2", true
	case "trusted_advisor":
		return "trustedadvisor", true
	default:
		return "", false
	}
}

// FindingAttemptCoverageService maps an aws_service_attempt service_kind to
// the canonical finding service it covers in the finding materialization pass:
// guardduty, securityhub, or inspector2 (the legacy "inspector" token counts
// as inspector2). Non-finding services (such as ec2, s3, or trustedadvisor)
// return ("", false). The projector's materialization trigger and the finding
// reducer share this set, WarningCoversSlice, and WarningAccountMatches.
func FindingAttemptCoverageService(serviceKind string) (string, bool) {
	switch service := strings.ToLower(strings.TrimSpace(serviceKind)); service {
	case "guardduty", "securityhub", "inspector2":
		return service, true
	case "inspector":
		return "inspector2", true
	default:
		return "", false
	}
}
