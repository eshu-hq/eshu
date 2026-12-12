// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package finding

import "testing"

func TestWarningCoverageService(t *testing.T) {
	t.Parallel()

	tests := []struct {
		kind   string
		want   string
		wantOK bool
	}{
		{kind: "guardduty", want: "guardduty", wantOK: true},
		{kind: "securityhub", want: "securityhub", wantOK: true},
		{kind: "inspector2", want: "inspector2", wantOK: true},
		{kind: "inspector", want: "inspector2", wantOK: true},
		{kind: " Inspector ", want: "inspector2", wantOK: true},
		{kind: "GuardDuty", want: "guardduty", wantOK: true},
		{kind: "trustedadvisor", want: "trustedadvisor", wantOK: true},
		{kind: "trusted_advisor", want: "trustedadvisor", wantOK: true},
		{kind: " TrustedAdvisor ", want: "trustedadvisor", wantOK: true},
		{kind: "s3", wantOK: false},
		{kind: "", wantOK: false},
	}
	for _, tt := range tests {
		got, ok := WarningCoverageService(tt.kind)
		if got != tt.want || ok != tt.wantOK {
			t.Errorf("WarningCoverageService(%q) = %q, %v; want %q, %v", tt.kind, got, ok, tt.want, tt.wantOK)
		}
	}
}

func TestIsTransientTrustedAdvisorErrorClass(t *testing.T) {
	t.Parallel()

	tests := []struct {
		class string
		want  bool
	}{
		{class: "throttled", want: true},
		{class: "network_timeout", want: true},
		{class: " Throttled ", want: true},
		{class: "access_denied", want: false},
		{class: "permission_denied", want: false},
		{class: "not_found", want: false},
		{class: "loader_error", want: false},
		{class: "", want: false},
	}
	for _, tt := range tests {
		if got := IsTransientTrustedAdvisorErrorClass(tt.class); got != tt.want {
			t.Errorf("IsTransientTrustedAdvisorErrorClass(%q) = %v, want %v", tt.class, got, tt.want)
		}
	}
}

func TestWarningAccountMatches(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name           string
		warningAccount string
		scopeAccount   string
		want           bool
	}{
		{name: "same account", warningAccount: "123456789012", scopeAccount: "123456789012", want: true},
		{name: "padded warning account", warningAccount: " 123456789012\n", scopeAccount: "123456789012", want: true},
		{name: "other account", warningAccount: "210987654321", scopeAccount: "123456789012", want: false},
		{name: "missing warning account", warningAccount: "", scopeAccount: "123456789012", want: false},
		{name: "unparsed scope skips the check", warningAccount: "210987654321", scopeAccount: "", want: true},
		{name: "unparsed scope and no warning account", warningAccount: "", scopeAccount: "", want: true},
	}
	for _, tt := range tests {
		if got := WarningAccountMatches(tt.warningAccount, tt.scopeAccount); got != tt.want {
			t.Errorf("%s: WarningAccountMatches(%q, %q) = %v, want %v", tt.name, tt.warningAccount, tt.scopeAccount, got, tt.want)
		}
	}
}

func TestDedicatedServiceSlice(t *testing.T) {
	t.Parallel()

	tests := []struct {
		slice string
		want  string
	}{
		{slice: "guardduty", want: "guardduty"},
		{slice: "securityhub", want: "securityhub"},
		{slice: "inspector2", want: "inspector2"},
		{slice: "inspector", want: "inspector2"},
		{slice: "config", want: "config"},
		{slice: "health", want: "health"},
		{slice: "trustedadvisor", want: "trustedadvisor"},
		{slice: "trusted_advisor", want: "trustedadvisor"},
		{slice: "organizations", want: "organizations"},
		{slice: "org", want: "organizations"},
		{slice: " GuardDuty ", want: "guardduty"},
		// Multi-service shard labels, scanners with no service-specific rules,
		// and an unsliced scope are all dedicated to nothing.
		{slice: "core", want: ""},
		{slice: "ecr", want: ""},
		{slice: "ssm", want: ""},
		{slice: "s3", want: ""},
		{slice: "", want: ""},
	}
	for _, tt := range tests {
		if got := DedicatedServiceSlice(tt.slice); got != tt.want {
			t.Errorf("DedicatedServiceSlice(%q) = %q, want %q", tt.slice, got, tt.want)
		}
	}
}

func TestWarningCoversSlice(t *testing.T) {
	t.Parallel()

	tests := []struct {
		service string
		slice   string
		want    bool
	}{
		{service: "guardduty", slice: "", want: true},
		{service: "securityhub", slice: "", want: true},
		{service: "guardduty", slice: "guardduty", want: true},
		{service: "inspector2", slice: "inspector", want: true},
		{service: "securityhub", slice: "guardduty", want: false},
		// A slice that names no dedicated service is a multi-service shard and
		// takes every finding service, like an unsliced scope.
		{service: "guardduty", slice: "s3", want: true},
		{service: "inspector2", slice: "core", want: true},
		{service: "securityhub", slice: "core", want: true},
		{service: "guardduty", slice: "ecr", want: true},
		// A dedicated slice takes only its own service, whether or not that
		// service has finding coverage.
		{service: "guardduty", slice: "inspector", want: false},
		{service: "guardduty", slice: "config", want: false},
		{service: "guardduty", slice: "trustedadvisor", want: false},
		{service: "guardduty", slice: "organizations", want: false},
		// Trusted Advisor coverage follows the same slice rule.
		{service: "trustedadvisor", slice: "", want: true},
		{service: "trustedadvisor", slice: "trustedadvisor", want: true},
		{service: "trustedadvisor", slice: "trusted_advisor", want: true},
		{service: "trustedadvisor", slice: "core", want: true},
		{service: "trustedadvisor", slice: "guardduty", want: false},
	}
	for _, tt := range tests {
		if got := WarningCoversSlice(tt.service, tt.slice); got != tt.want {
			t.Errorf("WarningCoversSlice(%q, %q) = %v, want %v", tt.service, tt.slice, got, tt.want)
		}
	}
}

func TestFindingAttemptCoverageService(t *testing.T) {
	t.Parallel()

	tests := []struct {
		kind   string
		want   string
		wantOK bool
	}{
		{kind: "guardduty", want: "guardduty", wantOK: true},
		{kind: "securityhub", want: "securityhub", wantOK: true},
		{kind: "inspector2", want: "inspector2", wantOK: true},
		{kind: "inspector", want: "inspector2", wantOK: true},
		{kind: " GuardDuty ", want: "guardduty", wantOK: true},
		{kind: " Inspector ", want: "inspector2", wantOK: true},
		{kind: "trustedadvisor", wantOK: false},
		{kind: "trusted_advisor", wantOK: false},
		{kind: "ec2", wantOK: false},
		{kind: "s3", wantOK: false},
		{kind: "", wantOK: false},
	}
	for _, tt := range tests {
		got, ok := FindingAttemptCoverageService(tt.kind)
		if got != tt.want || ok != tt.wantOK {
			t.Errorf("FindingAttemptCoverageService(%q) = %q, %v; want %q, %v", tt.kind, got, ok, tt.want, tt.wantOK)
		}
	}
}
