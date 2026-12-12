// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coverage

import "testing"

func TestCanonicalFindingServiceAndClassifyWarningGap(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		raw  string
		want string
		ok   bool
	}{
		{"guardduty", "guardduty", true},
		{"SecurityHub", "securityhub", true},
		{"inspector2", "inspector2", true},
		{"inspector", "inspector2", true},
		{"trustedadvisor", "", false},
		{"trusted_advisor", "", false},
		{"ec2", "", false},
		{"gcp_scc", "", false},
	} {
		got, ok := CanonicalFindingService(tc.raw)
		if got != tc.want || ok != tc.ok {
			t.Fatalf("CanonicalFindingService(%q) = (%q, %v), want (%q, %v)", tc.raw, got, ok, tc.want, tc.ok)
		}
	}

	classifyCases := []struct {
		name        string
		service     string
		warningKind string
		effect      string
		errorCode   string
		operation   string
		stream      string
		want        GapKind
	}{
		{
			name:        "non_finding_service_ignored",
			service:     "ec2",
			warningKind: "loader_failed",
			effect:      "loader-failed",
			want:        GapNone,
		},
		{
			name:        "claim_budget_exhausted_loader_failed_is_unread",
			service:     "securityhub",
			warningKind: "loader_failed",
			effect:      "loader-failed",
			errorCode:   "ClaimBudgetExhausted",
			operation:   "Load",
			want:        GapUnread,
		},
		{
			name:        "claim_budget_exhausted_alone_empty_effect_is_unread",
			service:     "guardduty",
			warningKind: "",
			effect:      "",
			errorCode:   "ClaimBudgetExhausted",
			operation:   "",
			want:        GapUnread,
		},
		{
			name:        "claim_budget_exhausted_load_op_without_loader_failed_effect_is_unread",
			service:     "securityhub",
			warningKind: "loader_failed",
			effect:      "claim-timeout",
			errorCode:   "ClaimBudgetExhausted",
			operation:   "Load",
			want:        GapUnread,
		},
		{
			name:        "benign_standards_unavailable_with_claim_budget_exhausted_ignored",
			service:     "securityhub",
			warningKind: "permission_denied",
			effect:      "securityhub-standards-unavailable",
			errorCode:   "ClaimBudgetExhausted",
			operation:   "GetEnabledStandards",
			want:        GapNone,
		},
		{
			name:        "throttled_loader_failed_is_unread",
			service:     "inspector2",
			warningKind: "loader_failed",
			effect:      "loader-failed",
			errorCode:   "ThrottlingException",
			operation:   "Load",
			want:        GapUnread,
		},
		{
			name:        "loader_failed_empty_effect_is_unread",
			service:     "inspector2",
			warningKind: "loader_failed",
			effect:      "",
			errorCode:   "InternalError",
			operation:   "ListFindings",
			want:        GapUnread,
		},
		{
			name:        "findings_unavailable_permission_denied_is_unread",
			service:     "guardduty",
			warningKind: "permission_denied",
			effect:      "guardduty-findings-unavailable",
			errorCode:   "AccessDeniedException",
			operation:   "ListFindings",
			want:        GapUnread,
		},
		{
			name:        "account_status_unavailable_is_unread",
			service:     "inspector2",
			warningKind: "permission_denied",
			effect:      "inspector2-account-status-unavailable",
			errorCode:   "AccessDeniedException",
			operation:   "BatchGetAccountStatus",
			want:        GapUnread,
		},
		{
			name:        "service_skipped_empty_effect_is_unread",
			service:     "guardduty",
			warningKind: "service_skipped",
			effect:      "",
			want:        GapUnread,
		},
		{
			name:        "service_skipped_service_skipped_effect_is_unread",
			service:     "securityhub",
			warningKind: "service_skipped",
			effect:      "service-skipped",
			want:        GapUnread,
		},
		{
			name:        "service_skipped_unavailable_effect_is_unread",
			service:     "guardduty",
			warningKind: "service_skipped",
			effect:      "guardduty-service-unavailable",
			want:        GapUnread,
		},
		{
			name:        "benign_service_skipped_unknown_effect_ignored",
			service:     "securityhub",
			warningKind: "service_skipped",
			effect:      "securityhub-optional-standards-skipped",
			operation:   "GetEnabledStandards",
			want:        GapNone,
		},
		{
			name:        "generic_findings_cap_truncated_is_capped",
			service:     "securityhub",
			warningKind: "loader_failed",
			effect:      "findings-cap-truncated",
			operation:   "GetFindings",
			want:        GapCapped,
		},
		{
			name:        "inspector2_cap_truncated_is_capped",
			service:     "inspector2",
			warningKind: "loader_failed",
			effect:      "inspector2-findings-cap-truncated",
			operation:   "ListFindings",
			want:        GapCapped,
		},
		{
			name:        "securityhub_cap_truncated_is_capped",
			service:     "securityhub",
			warningKind: "loader_failed",
			effect:      "securityhub-findings-cap-truncated",
			operation:   "GetFindings",
			want:        GapCapped,
		},
		{
			name:        "guardduty_cap_truncated_is_capped",
			service:     "guardduty",
			warningKind: "loader_failed",
			effect:      "guardduty-findings-cap-truncated",
			operation:   "ListFindings",
			want:        GapCapped,
		},
		{
			name:        "findings_pagination_cap_is_capped",
			service:     "securityhub",
			warningKind: "loader_failed",
			effect:      "pagination-cap-truncated",
			operation:   "GetFindings",
			want:        GapCapped,
		},
		{
			name:        "findings_pagination_token_cycle_is_capped",
			service:     "securityhub",
			warningKind: "loader_failed",
			effect:      "pagination-token-cycle",
			operation:   "GetFindings",
			want:        GapCapped,
		},
		{
			name:        "guardduty_list_detectors_pagination_cap_is_capped",
			service:     "guardduty",
			warningKind: "loader_failed",
			effect:      "pagination-cap-truncated",
			operation:   "ListDetectors",
			want:        GapCapped,
		},
		{
			name:        "inspector2_posture_listfindings_pagination_cap_without_emission_stream_ignored",
			service:     "inspector2",
			warningKind: "loader_failed",
			effect:      "pagination-cap-truncated",
			operation:   "ListFindings",
			stream:      "",
			want:        GapNone,
		},
		{
			name:        "inspector2_posture_listfindings_pagination_token_cycle_without_emission_stream_ignored",
			service:     "inspector2",
			warningKind: "loader_failed",
			effect:      "pagination-token-cycle",
			operation:   "ListFindings",
			stream:      "posture",
			want:        GapNone,
		},
		{
			name:        "inspector2_emission_listfindings_pagination_cap_is_capped",
			service:     "inspector2",
			warningKind: "loader_failed",
			effect:      "pagination-cap-truncated",
			operation:   "ListFindings",
			stream:      "emission",
			want:        GapCapped,
		},
		{
			name:        "inspector2_emission_listfindings_pagination_token_cycle_is_capped",
			service:     "inspector2",
			warningKind: "loader_failed",
			effect:      "pagination-token-cycle",
			operation:   "ListFindings",
			stream:      "Emission",
			want:        GapCapped,
		},
		{
			name:        "non_findings_pagination_cap_ignored",
			service:     "securityhub",
			warningKind: "loader_failed",
			effect:      "pagination-cap-truncated",
			operation:   "GetEnabledStandards",
			want:        GapNone,
		},
		{
			name:        "inspector2_posture_truncated_ignored",
			service:     "inspector2",
			warningKind: "loader_failed",
			effect:      "posture-truncated",
			operation:   "ListFindings",
			want:        GapNone,
		},
		{
			name:        "inspector2_finding_aggregations_unavailable_ignored",
			service:     "inspector2",
			warningKind: "permission_denied",
			effect:      "inspector2-finding-aggregations-unavailable",
			operation:   "ListFindingAggregations",
			want:        GapNone,
		},
		{
			name:        "securityhub_not_subscribed_is_not_subscribed",
			service:     "securityhub",
			warningKind: "service_skipped",
			effect:      "securityhub-not-subscribed",
			errorCode:   "InvalidAccessException",
			operation:   "DescribeHub",
			want:        GapNotSubscribed,
		},
		{
			name:        "inspector2_not_subscribed_is_not_subscribed",
			service:     "inspector2",
			warningKind: "service_skipped",
			effect:      "inspector2-not-subscribed",
			operation:   "BatchGetAccountStatus",
			want:        GapNotSubscribed,
		},
		{
			name:        "not_subscribed_exact_hyphen_form",
			service:     "securityhub",
			warningKind: "service_skipped",
			effect:      "not-subscribed",
			want:        GapNotSubscribed,
		},
		{
			name:        "not_subscribed_exact_underscore_form",
			service:     "securityhub",
			warningKind: "service_skipped",
			effect:      "not_subscribed",
			want:        GapNotSubscribed,
		},
		{
			name:        "not_subscribed_prefixed_underscore_form",
			service:     "securityhub",
			warningKind: "service_skipped",
			effect:      "securityhub_not_subscribed",
			want:        GapNotSubscribed,
		},
		{
			name:        "benign_metadata_denial_ignored",
			service:     "guardduty",
			warningKind: "permission_denied",
			effect:      "guardduty-detector-details-unavailable",
			operation:   "GetDetector",
			want:        GapNone,
		},
		{
			name:        "mixed_case_whitespace_effect_not_subscribed",
			service:     "securityhub",
			warningKind: "service_skipped",
			effect:      " SECURITYHUB-NOT-SUBSCRIBED ",
			want:        GapNotSubscribed,
		},
		{
			name:        "mixed_case_whitespace_effect_loader_failed",
			service:     "securityhub",
			warningKind: "",
			effect:      " LOADER-FAILED ",
			want:        GapUnread,
		},
		{
			name:        "mixed_case_whitespace_warning_kind_service_skipped",
			service:     "guardduty",
			warningKind: " SERVICE_SKIPPED ",
			effect:      "",
			want:        GapUnread,
		},
		{
			name:        "mixed_case_whitespace_warning_kind_loader_failed",
			service:     "inspector2",
			warningKind: " LOADER_FAILED ",
			effect:      "",
			want:        GapUnread,
		},
		{
			name:        "whitespace_padded_emission_stream_and_uppercase_pagination_op",
			service:     "inspector2",
			warningKind: "loader_failed",
			effect:      "pagination-cap-truncated",
			operation:   " LISTFINDINGS ",
			stream:      " emission ",
			want:        GapCapped,
		},
		{
			name:        "whitespace_padded_uppercase_emission_stream_and_lowercase_op",
			service:     "inspector2",
			warningKind: "loader_failed",
			effect:      "pagination-token-cycle",
			operation:   " listfindings ",
			stream:      " EMISSION ",
			want:        GapCapped,
		},
		{
			name:        "claim_budget_exhausted_lowercase_trimmed_load_op",
			service:     "securityhub",
			warningKind: "",
			effect:      "claim-timeout",
			errorCode:   " ClaimBudgetExhausted ",
			operation:   " load ",
			want:        GapUnread,
		},
		{
			name:        "claim_budget_exhausted_uppercase_trimmed_load_op",
			service:     "securityhub",
			warningKind: "",
			effect:      "claim-timeout",
			errorCode:   " CLAIMBUDGETEXHAUSTED ",
			operation:   " LOAD ",
			want:        GapUnread,
		},
		{
			name:        "inspector2_posture_truncated_suppresses_claim_budget_load",
			service:     "inspector2",
			warningKind: "loader_failed",
			effect:      "posture-truncated",
			errorCode:   "ClaimBudgetExhausted",
			operation:   "Load",
			want:        GapNone,
		},
		{
			name:        "non_inspector2_posture_truncated_claim_budget_load_is_unread",
			service:     "guardduty",
			warningKind: "loader_failed",
			effect:      "posture-truncated",
			errorCode:   "ClaimBudgetExhausted",
			operation:   "Load",
			want:        GapUnread,
		},
	}

	for _, tc := range classifyCases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := ClassifyWarningGap(tc.service, tc.warningKind, tc.effect, tc.errorCode, tc.operation, tc.stream)
			if got != tc.want {
				t.Fatalf("ClassifyWarningGap() = %q, want %q", got, tc.want)
			}
		})
	}
}
