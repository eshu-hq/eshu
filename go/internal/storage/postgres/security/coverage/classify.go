// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coverage

import (
	"strings"

	awsv1 "github.com/eshu-hq/eshu-sdk/factschema/aws/v1"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	secfinding "github.com/eshu-hq/eshu/go/internal/security/finding"
)

// GapKind classifies a security findings collection coverage gap.
type GapKind string

const (
	// GapNone indicates the warning does not represent a security findings gap.
	GapNone GapKind = ""
	// GapUnread indicates the source service was not read in the active generation.
	GapUnread GapKind = "unread"
	// GapCapped indicates the source service was truncated at a configured cap.
	GapCapped GapKind = "capped"
	// GapNotSubscribed indicates the source service is not subscribed in the scope.
	GapNotSubscribed GapKind = "not_subscribed"
)

// MatrixWarningClass classifies an aws_warning for the per-account, per-region
// AWS scan coverage matrix.
type MatrixWarningClass string

const (
	// MatrixWarningNone indicates the warning does not signal a coverage gap.
	MatrixWarningNone MatrixWarningClass = ""
	// MatrixWarningNotSubscribed indicates the service is not subscribed/enabled.
	MatrixWarningNotSubscribed MatrixWarningClass = "not_subscribed"
	// MatrixWarningFailed indicates a hard service loader failure.
	MatrixWarningFailed MatrixWarningClass = "failed"
	// MatrixWarningUnread indicates the service was skipped, permission-denied,
	// or cut off by claim budget before reading findings.
	MatrixWarningUnread MatrixWarningClass = "unread"
	// MatrixWarningCapped indicates collection hit a configured finding or page cap.
	MatrixWarningCapped MatrixWarningClass = "capped"
)

// CanonicalFindingService normalizes an AWS service token to a canonical
// CloudSecurityFinding source service (guardduty, securityhub, inspector2).
// Trusted Advisor and non-finding services return ("", false).
func CanonicalFindingService(serviceKind string) (string, bool) {
	service, ok := secfinding.WarningCoverageService(serviceKind)
	if !ok || service == "trustedadvisor" {
		return "", false
	}
	return service, true
}

// CanonicalMatrixService normalizes an AWS service token to a canonical
// coverage-matrix source service (guardduty, securityhub, inspector2, config).
// Legacy "inspector" maps to "inspector2". Other services return ("", false).
func CanonicalMatrixService(serviceKind string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(serviceKind)) {
	case "guardduty":
		return "guardduty", true
	case "securityhub":
		return "securityhub", true
	case "inspector2", "inspector":
		return "inspector2", true
	case "config":
		return "config", true
	default:
		return "", false
	}
}

// ClassifyWarningGap classifies an aws_warning fact for a canonical finding
// service into GapNotSubscribed, GapCapped, GapUnread, or GapNone.
func ClassifyWarningGap(service, warningKind, effect, errorCode, operation, stream string) GapKind {
	canonicalService, ok := CanonicalFindingService(service)
	if !ok {
		return GapNone
	}
	eff := strings.ToLower(strings.TrimSpace(effect))
	wk := strings.ToLower(strings.TrimSpace(warningKind))
	ec := strings.ToLower(strings.TrimSpace(errorCode))
	op := strings.TrimSpace(operation)
	st := strings.TrimSpace(stream)

	// Inspector2 posture-truncated applies to compute vulnerability posture,
	// never CloudSecurityFinding reads (#12540).
	if canonicalService == "inspector2" && eff == cloud.AWSWarningEffectPostureTruncated {
		return GapNone
	}

	// 1. Not subscribed (takes precedence over generic service_skipped).
	if isNotSubscribedEffect(eff) {
		return GapNotSubscribed
	}

	// 2. Cut at a configured finding or finding-pagination cap.
	if eff == "findings-cap-truncated" || strings.HasSuffix(eff, "-findings-cap-truncated") {
		return GapCapped
	}
	if isPaginationCapEffect(eff) && isFindingPaginationOp(op) {
		// Inspector2 posture reads (inspector2FoldFindings) also paginate
		// ListFindings without attributes.stream="emission"; only emission
		// pagination caps truncate CloudSecurityFinding reads.
		if canonicalService != "inspector2" || strings.EqualFold(st, "emission") {
			return GapCapped
		}
		return GapNone
	}

	// 3. Unread / claim budget exhausted / finding read unavailable.
	if eff == "loader-failed" ||
		(ec == "claimbudgetexhausted" && (eff == "" || strings.EqualFold(op, "load"))) ||
		strings.HasSuffix(eff, "-findings-unavailable") ||
		strings.HasSuffix(eff, "-account-status-unavailable") ||
		(wk == awsv1.WarningKindServiceSkipped && isUnreadServiceSkippedEffect(eff)) ||
		(wk == awsv1.WarningKindLoaderFailed && eff == "") {
		return GapUnread
	}

	return GapNone
}

func isNotSubscribedEffect(eff string) bool {
	switch eff {
	case "not-subscribed", "not_subscribed":
		return true
	default:
		return strings.HasSuffix(eff, "-not-subscribed") || strings.HasSuffix(eff, "_not_subscribed")
	}
}

func isPaginationCapEffect(eff string) bool {
	switch eff {
	case "pagination-cap-truncated", "pagination-token-cycle":
		return true
	default:
		return false
	}
}

func isFindingPaginationOp(op string) bool {
	switch strings.ToLower(strings.TrimSpace(op)) {
	case "listfindings", "getfindings", "listdetectors":
		return true
	default:
		return false
	}
}

func isUnreadServiceSkippedEffect(eff string) bool {
	switch eff {
	case "", "service-skipped":
		return true
	default:
		return strings.HasSuffix(eff, "-unavailable")
	}
}

// ClassifyMatrixWarningGap classifies an aws_warning fact for a canonical
// coverage-matrix service (guardduty, securityhub, inspector2, config) into
// MatrixWarningNotSubscribed, MatrixWarningCapped, MatrixWarningUnread,
// MatrixWarningFailed, or MatrixWarningNone.
func ClassifyMatrixWarningGap(service, warningKind, effect, errorCode, operation, stream string) MatrixWarningClass {
	canonicalService, ok := CanonicalMatrixService(service)
	if !ok {
		return MatrixWarningNone
	}
	eff := strings.ToLower(strings.TrimSpace(effect))
	wk := strings.ToLower(strings.TrimSpace(warningKind))
	ec := strings.ToLower(strings.TrimSpace(errorCode))
	op := strings.TrimSpace(operation)
	st := strings.TrimSpace(stream)

	// Inspector2 posture-truncated applies to compute vulnerability posture,
	// never CloudSecurityFinding reads (#12540).
	if canonicalService == "inspector2" && eff == cloud.AWSWarningEffectPostureTruncated {
		return MatrixWarningNone
	}

	// 1. Not subscribed (takes precedence over generic service_skipped).
	if isNotSubscribedEffect(eff) {
		return MatrixWarningNotSubscribed
	}

	// 2. Cut at a configured finding/config cap or pagination cap.
	if isMatrixCapEffect(canonicalService, eff) {
		return MatrixWarningCapped
	}
	if isPaginationCapEffect(eff) && isMatrixPaginationOp(canonicalService, op) {
		if canonicalService != "inspector2" || strings.EqualFold(st, "emission") {
			return MatrixWarningCapped
		}
		return MatrixWarningNone
	}

	// 3. Unread (claim budget exhausted, finding/account-status unavailable,
	// service skipped, or Config permission denial).
	if (ec == "claimbudgetexhausted" && (eff == "" || strings.EqualFold(op, "load"))) ||
		strings.HasSuffix(eff, "-findings-unavailable") ||
		strings.HasSuffix(eff, "-account-status-unavailable") ||
		(wk == awsv1.WarningKindServiceSkipped && isUnreadServiceSkippedEffect(eff)) ||
		(canonicalService == "config" && wk == awsv1.WarningKindPermissionDenied && (eff == "" || strings.HasSuffix(eff, "-unavailable"))) {
		return MatrixWarningUnread
	}

	// 4. Hard loader failure not explained by not_subscribed, cap, or budget exhaustion.
	if eff == "loader-failed" {
		return MatrixWarningFailed
	}
	if wk == awsv1.WarningKindLoaderFailed && eff == "" {
		return MatrixWarningFailed
	}

	return MatrixWarningNone
}

func isMatrixCapEffect(canonicalService, eff string) bool {
	switch eff {
	case "findings-cap-truncated":
		return true
	case "pagination-cap-truncated":
		return false
	default:
		if strings.HasSuffix(eff, "-findings-cap-truncated") {
			return true
		}
		return canonicalService == "config" && strings.HasSuffix(eff, "-cap-truncated")
	}
}

func isMatrixPaginationOp(canonicalService, op string) bool {
	if isFindingPaginationOp(op) {
		return true
	}
	if canonicalService != "config" {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(op)) {
	case "describeconfigrules", "describecompliancebyconfigrule", "getcompliancedetailsbyconfigrule", "listdiscoveredresources":
		return true
	default:
		return false
	}
}
