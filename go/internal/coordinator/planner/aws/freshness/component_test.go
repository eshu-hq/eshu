// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package freshness

import (
	"encoding/json"
	"errors"
	"testing"

	awsfreshness "github.com/eshu-hq/eshu/go/internal/coordinator/aws/freshness"
)

func TestParseComponentTargetScopesAcceptsHostShape(t *testing.T) {
	t.Parallel()

	raw := json.RawMessage(`{
		"target_scopes": [{
			"account_id": "123456789012",
			"allowed_regions": [" US-East-1 ", "us-west-2"],
			"allowed_services": ["GuardDuty", "trustedadvisor", "securityhub"],
			"assume_role": {"mode": "central_assume_role", "role_arn": "arn:aws:iam::123456789012:role/x"}
		}],
		"guardduty": {"findings": {"enabled": true}}
	}`)
	scopes, err := ParseComponentTargetScopes(raw)
	if err != nil {
		t.Fatalf("ParseComponentTargetScopes() error = %v, want nil", err)
	}
	if len(scopes) != 1 {
		t.Fatalf("scopes = %#v, want one entry", scopes)
	}
	got := scopes[0]
	if got.AccountID != "123456789012" {
		t.Fatalf("AccountID = %q", got.AccountID)
	}
	if want := []string{"us-east-1", "us-west-2"}; !equalStrings(got.AllowedRegions, want) {
		t.Fatalf("AllowedRegions = %v, want %v (trimmed, lowercased)", got.AllowedRegions, want)
	}
	if want := []string{"guardduty", "trustedadvisor", "securityhub"}; !equalStrings(got.AllowedServices, want) {
		t.Fatalf("AllowedServices = %v, want %v (unknown names kept)", got.AllowedServices, want)
	}
}

func TestParseComponentTargetScopesRejectsMalformedShapes(t *testing.T) {
	t.Parallel()

	cases := map[string]string{
		"empty block":          ``,
		"null block":           `null`,
		"not an object":        `[1]`,
		"missing target_scope": `{"guardduty": {}}`,
		"target_scopes object": `{"target_scopes": {"account_id": "123456789012"}}`,
		"target_scopes string": `{"target_scopes": "123456789012"}`,
		"empty list":           `{"target_scopes": []}`,
		"entry not object":     `{"target_scopes": ["123456789012"]}`,
		"account number":       `{"target_scopes": [{"account_id": 123456789012, "allowed_regions": ["us-east-1"], "allowed_services": ["guardduty"]}]}`,
		"account short":        `{"target_scopes": [{"account_id": "12345", "allowed_regions": ["us-east-1"], "allowed_services": ["guardduty"]}]}`,
		"regions missing":      `{"target_scopes": [{"account_id": "123456789012", "allowed_services": ["guardduty"]}]}`,
		"regions string":       `{"target_scopes": [{"account_id": "123456789012", "allowed_regions": "us-east-1", "allowed_services": ["guardduty"]}]}`,
		"services empty":       `{"target_scopes": [{"account_id": "123456789012", "allowed_regions": ["us-east-1"], "allowed_services": []}]}`,
		"service blank":        `{"target_scopes": [{"account_id": "123456789012", "allowed_regions": ["us-east-1"], "allowed_services": [" "]}]}`,
		"service null":         `{"target_scopes": [{"account_id": "123456789012", "allowed_regions": ["us-east-1"], "allowed_services": [null]}]}`,
		"service number":       `{"target_scopes": [{"account_id": "123456789012", "allowed_regions": ["us-east-1"], "allowed_services": [7]}]}`,
		"region wildcard":      `{"target_scopes": [{"account_id": "123456789012", "allowed_regions": ["*"], "allowed_services": ["guardduty"]}]}`,
		"service wildcard":     `{"target_scopes": [{"account_id": "123456789012", "allowed_regions": ["us-east-1"], "allowed_services": ["*"]}]}`,
	}
	for name, raw := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, err := ParseComponentTargetScopes(json.RawMessage(raw))
			if !errors.Is(err, ErrInvalidComponentTargetScopes) {
				t.Fatalf("ParseComponentTargetScopes(%s) error = %v, want ErrInvalidComponentTargetScopes", raw, err)
			}
		})
	}
}

func TestMatchComponentTarget(t *testing.T) {
	t.Parallel()

	scopes := []ComponentTargetScope{
		{AccountID: "123456789012", AllowedRegions: []string{"us-east-1"}, AllowedServices: []string{"guardduty", "securityhub", "inspector2"}},
		{AccountID: "123456789012", AllowedRegions: []string{"us-east-1"}, AllowedServices: []string{"guardduty"}},
		{AccountID: "210987654321", AllowedRegions: []string{"us-west-2"}, AllowedServices: []string{"iam", "trustedadvisor"}},
	}
	cases := []struct {
		name      string
		target    awsfreshness.Target
		wantMatch bool
		wantWidth int
	}{
		{"narrowest entry wins", awsfreshness.Target{AccountID: "123456789012", Region: "us-east-1", ServiceKind: "guardduty"}, true, 1},
		{"only wide entry", awsfreshness.Target{AccountID: "123456789012", Region: "us-east-1", ServiceKind: "securityhub"}, true, 3},
		{"case-insensitive target", awsfreshness.Target{AccountID: "123456789012", Region: "US-EAST-1", ServiceKind: "SecurityHub"}, true, 3},
		{"region not allowed", awsfreshness.Target{AccountID: "123456789012", Region: "eu-west-1", ServiceKind: "guardduty"}, false, 0},
		{"service not allowed", awsfreshness.Target{AccountID: "123456789012", Region: "us-east-1", ServiceKind: "lambda"}, false, 0},
		{"account not allowed", awsfreshness.Target{AccountID: "999999999999", Region: "us-east-1", ServiceKind: "guardduty"}, false, 0},
		{"aws-global ignores region list", awsfreshness.Target{AccountID: "210987654321", Region: awsfreshness.GlobalRegion, ServiceKind: "iam"}, true, 2},
		{"aws-global still needs service", awsfreshness.Target{AccountID: "210987654321", Region: awsfreshness.GlobalRegion, ServiceKind: "route53"}, false, 0},
		{"aws-global still needs account", awsfreshness.Target{AccountID: "123456789012", Region: awsfreshness.GlobalRegion, ServiceKind: "iam"}, false, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			width, ok := MatchComponentTarget(tc.target, scopes)
			if ok != tc.wantMatch || width != tc.wantWidth {
				t.Fatalf("MatchComponentTarget(%+v) = %d, %v; want %d, %v", tc.target, width, ok, tc.wantWidth, tc.wantMatch)
			}
		})
	}
}

func equalStrings(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}
