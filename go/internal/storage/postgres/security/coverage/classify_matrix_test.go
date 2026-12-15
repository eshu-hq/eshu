// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coverage

import "testing"

func TestCanonicalMatrixService(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		raw  string
		want string
		ok   bool
	}{
		{"guardduty", "guardduty", true},
		{" GuardDuty ", "guardduty", true},
		{"securityhub", "securityhub", true},
		{"SecurityHub", "securityhub", true},
		{"inspector2", "inspector2", true},
		{"inspector", "inspector2", true},
		{"config", "config", true},
		{" CONFIG ", "config", true},
		{"trustedadvisor", "", false},
		{"ec2", "", false},
		{"", "", false},
	} {
		got, ok := CanonicalMatrixService(tc.raw)
		if got != tc.want || ok != tc.ok {
			t.Fatalf("CanonicalMatrixService(%q) = (%q, %v), want (%q, %v)", tc.raw, got, ok, tc.want, tc.ok)
		}
	}
}

func TestClassifyMatrixWarningGapBranches(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name        string
		service     string
		warningKind string
		effect      string
		errorCode   string
		operation   string
		stream      string
		want        MatrixWarningClass
	}{
		// Unknown / non-matrix service.
		{"non_matrix_service_ignored", "trustedadvisor", "loader_failed", "loader-failed", "", "", "", MatrixWarningNone},

		// Inspector2 posture-truncated guard vs non-inspector2 fallthrough.
		{"inspector2_posture_truncated_ignored", "inspector2", "loader_failed", "posture-truncated", "", "ListFindings", "", MatrixWarningNone},
		{"inspector2_posture_truncated_suppresses_claim_budget_load", "inspector2", "loader_failed", "posture-truncated", "ClaimBudgetExhausted", "Load", "", MatrixWarningNone},
		{"non_inspector2_posture_truncated_claim_budget_load_is_unread", "guardduty", "loader_failed", "posture-truncated", "ClaimBudgetExhausted", "Load", "", MatrixWarningUnread},
		{"inspector2_non_posture_loader_failed_is_failed", "inspector2", "loader_failed", "loader-failed", "", "Load", "", MatrixWarningFailed},

		// Not subscribed precedence.
		{"not_subscribed_exact", "securityhub", "service_skipped", "not-subscribed", "", "", "", MatrixWarningNotSubscribed},
		{"not_subscribed_prefixed", "config", "service_skipped", "config-not-subscribed", "", "", "", MatrixWarningNotSubscribed},

		// Cap effects (isMatrixCapEffect).
		{"exact_findings_cap_truncated_is_capped", "securityhub", "loader_failed", "findings-cap-truncated", "", "GetFindings", "", MatrixWarningCapped},
		{"prefixed_findings_cap_truncated_is_capped", "guardduty", "loader_failed", "guardduty-findings-cap-truncated", "", "ListFindings", "", MatrixWarningCapped},
		{"config_generic_cap_truncated_is_capped", "config", "loader_failed", "config-cap-truncated", "", "DescribeConfigRules", "", MatrixWarningCapped},
		{"non_config_generic_cap_truncated_ignored", "guardduty", "loader_failed", "guardduty-cap-truncated", "", "GetDetector", "", MatrixWarningNone},
		{"config_non_cap_effect_ignored", "config", "loader_failed", "config-optional-metadata-skipped", "", "DescribeConfigRules", "", MatrixWarningNone},

		// Pagination cap effects & operations (isMatrixPaginationOp).
		{"finding_pagination_cap_securityhub_getfindings", "securityhub", "loader_failed", "pagination-cap-truncated", "", "GetFindings", "", MatrixWarningCapped},
		{"finding_pagination_token_cycle_guardduty_listdetectors", "guardduty", "loader_failed", "pagination-token-cycle", "", "ListDetectors", "", MatrixWarningCapped},
		{"inspector2_emission_pagination_cap_is_capped", "inspector2", "loader_failed", "pagination-cap-truncated", "", "ListFindings", "emission", MatrixWarningCapped},
		{"inspector2_non_emission_pagination_cap_ignored", "inspector2", "loader_failed", "pagination-cap-truncated", "", "ListFindings", "posture", MatrixWarningNone},
		{"non_config_service_with_config_pagination_op_ignored", "securityhub", "loader_failed", "pagination-cap-truncated", "", "DescribeConfigRules", "", MatrixWarningNone},
		{"non_config_service_with_unknown_pagination_op_ignored", "securityhub", "loader_failed", "pagination-cap-truncated", "", "GetEnabledStandards", "", MatrixWarningNone},
		{"config_pagination_cap_describe_config_rules", "config", "loader_failed", "pagination-cap-truncated", "", "DescribeConfigRules", "", MatrixWarningCapped},
		{"config_pagination_cap_describe_compliance_by_config_rule", "config", "loader_failed", "pagination-cap-truncated", "", "DescribeComplianceByConfigRule", "", MatrixWarningCapped},
		{"config_pagination_cap_get_compliance_details_by_config_rule", "config", "loader_failed", "pagination-cap-truncated", "", "GetComplianceDetailsByConfigRule", "", MatrixWarningCapped},
		{"config_pagination_cap_list_discovered_resources", "config", "loader_failed", "pagination-cap-truncated", "", "ListDiscoveredResources", "", MatrixWarningCapped},
		{"config_pagination_token_cycle_describe_config_rules", "config", "loader_failed", "pagination-token-cycle", "", "DescribeConfigRules", "", MatrixWarningCapped},
		{"config_pagination_cap_unknown_op_ignored", "config", "loader_failed", "pagination-cap-truncated", "", "DescribeConfigurationRecorders", "", MatrixWarningNone},
		{"config_pagination_token_cycle_unknown_op_ignored", "config", "loader_failed", "pagination-token-cycle", "", "DescribeConfigurationRecorders", "", MatrixWarningNone},
		{"non_pagination_effect_with_finding_op_ignored", "guardduty", "permission_denied", "guardduty-detector-details-unavailable", "", "ListFindings", "", MatrixWarningNone},

		// Unread: claim budget exhausted.
		{"claim_budget_exhausted_empty_effect_non_load_op_is_unread", "guardduty", "", "", "ClaimBudgetExhausted", "ListFindings", "", MatrixWarningUnread},
		{"claim_budget_exhausted_non_empty_effect_load_op_is_unread", "securityhub", "", "claim-timeout", "ClaimBudgetExhausted", "Load", "", MatrixWarningUnread},
		{"claim_budget_exhausted_non_empty_effect_non_load_op_ignored", "securityhub", "permission_denied", "securityhub-standards-unavailable", "ClaimBudgetExhausted", "GetEnabledStandards", "", MatrixWarningNone},
		{"non_budget_error_empty_effect_load_op_ignored", "guardduty", "permission_denied", "", "AccessDeniedException", "Load", "", MatrixWarningNone},

		// Unread: findings/account-status unavailable and service_skipped.
		{"findings_unavailable_is_unread", "guardduty", "permission_denied", "guardduty-findings-unavailable", "AccessDeniedException", "ListFindings", "", MatrixWarningUnread},
		{"account_status_unavailable_is_unread", "inspector2", "permission_denied", "inspector2-account-status-unavailable", "AccessDeniedException", "BatchGetAccountStatus", "", MatrixWarningUnread},
		{"service_skipped_empty_effect_is_unread", "guardduty", "service_skipped", "", "", "", "", MatrixWarningUnread},
		{"service_skipped_service_skipped_effect_is_unread", "securityhub", "service_skipped", "service-skipped", "", "", "", MatrixWarningUnread},
		{"service_skipped_unavailable_effect_is_unread", "guardduty", "service_skipped", "guardduty-service-unavailable", "", "", "", MatrixWarningUnread},
		{"service_skipped_benign_effect_ignored", "securityhub", "service_skipped", "securityhub-optional-standards-skipped", "", "GetEnabledStandards", "", MatrixWarningNone},

		// Unread: Config permission_denied.
		{"config_permission_denied_empty_effect_is_unread", "config", "permission_denied", "", "AccessDeniedException", "DescribeConfigRules", "", MatrixWarningUnread},
		{"config_permission_denied_unavailable_effect_is_unread", "config", "permission_denied", "config-rules-unavailable", "AccessDeniedException", "DescribeConfigRules", "", MatrixWarningUnread},
		{"config_permission_denied_other_effect_ignored", "config", "permission_denied", "config-optional-metadata-other", "AccessDeniedException", "DescribeConfigRules", "", MatrixWarningNone},
		{"config_non_permission_denied_unavailable_effect_ignored", "config", "throttled", "config-rules-unavailable", "ThrottlingException", "DescribeConfigRules", "", MatrixWarningNone},
		{"non_config_permission_denied_generic_unavailable_ignored", "guardduty", "permission_denied", "guardduty-detector-details-unavailable", "AccessDeniedException", "GetDetector", "", MatrixWarningNone},

		// Failed: split loader-failed checks.
		{"loader_failed_effect_without_warning_kind_is_failed", "guardduty", "", "loader-failed", "InternalFailure", "ListFindings", "", MatrixWarningFailed},
		{"loader_failed_warning_kind_empty_effect_is_failed", "guardduty", "loader_failed", "", "InternalFailure", "ListFindings", "", MatrixWarningFailed},
		{"loader_failed_warning_kind_other_effect_ignored", "guardduty", "loader_failed", "something-else", "InternalFailure", "ListFindings", "", MatrixWarningNone},
		{"non_loader_failed_warning_kind_empty_effect_ignored", "guardduty", "permission_denied", "", "AccessDeniedException", "GetDetector", "", MatrixWarningNone},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := ClassifyMatrixWarningGap(tc.service, tc.warningKind, tc.effect, tc.errorCode, tc.operation, tc.stream)
			if got != tc.want {
				t.Fatalf("ClassifyMatrixWarningGap() = %q, want %q", got, tc.want)
			}
		})
	}
}
