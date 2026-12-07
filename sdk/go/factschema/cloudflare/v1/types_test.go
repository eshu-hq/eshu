// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package v1

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestCloudflareV1StructsJSONRoundTripAndNoSensitiveTags(t *testing.T) {
	t.Parallel()

	strPtr := func(s string) *string { return &s }
	boolPtr := func(b bool) *bool { return &b }
	i32Ptr := func(v int32) *int32 { return &v }
	i64Ptr := func(v int64) *int64 { return &v }

	cases := []struct {
		name string
		val  any
	}{
		{
			name: "Zone",
			val: Zone{
				AccountID: "acct-1", ZoneID: "zone-1", ZoneName: "example.com", Status: "active",
				TLSMode: strPtr("strict"), AlwaysUseHTTPS: boolPtr(true),
			},
		},
		{
			name: "DNSRecord",
			val: DNSRecord{
				AccountID: "acct-1", ZoneID: "zone-1", RecordID: "rec-1",
				RecordName: "app.example.com", NormalizedRecordName: "app.example.com",
				RecordType: "CNAME", Proxied: true, Target: strPtr("alb.example.amazonaws.com"),
				TTLSeconds: i64Ptr(300),
			},
		},
		{
			name: "WAFRuleset",
			val: WAFRuleset{
				AccountID: "acct-1", RulesetID: "rs-1", Name: "Managed WAF", Kind: "managed",
				Phase: "http_request_firewall_managed", ActionCounts: map[string]int32{"block": 2},
				RuleSummaries: []WAFRuleSummary{{RuleID: "r-1", Action: "block", Enabled: true}},
			},
		},
		{
			name: "EdgeRule",
			val: EdgeRule{
				AccountID: "acct-1", ZoneID: "zone-1", RuleID: "er-1", RuleFamily: "transform_rule",
				Enabled: true, ModifiedHeaderNames: []string{"X-Origin-Verify"}, Priority: i32Ptr(1),
			},
		},
		{
			name: "ZeroTrustTunnel",
			val: ZeroTrustTunnel{
				AccountID: "acct-1", TunnelID: "tun-1", Name: "prod-tunnel", Status: "healthy",
				ConnectionCount: i32Ptr(2), IngressHostnames: []string{"internal.example.com"},
			},
		},
		{
			name: "AccessApp",
			val: AccessApp{
				AccountID: "acct-1", AppID: "app-1", Name: "Admin Console", AppType: "self_hosted",
				Domain: strPtr("admin.example.com"), PolicyCount: i32Ptr(1),
			},
		},
		{
			name: "LogpushJob",
			val: LogpushJob{
				AccountID: "acct-1", JobID: "job-1", Dataset: "http_requests", Enabled: true,
				DestinationScheme: "s3", DestinationBucket: strPtr("cf-logs"),
			},
		},
		{
			name: "CollectionWarning",
			val: CollectionWarning{
				AccountID: "acct-1", WarningKind: "permission_denied", Outcome: "permission_hidden",
				HTTPStatus: i32Ptr(403), Retryable: boolPtr(false),
			},
		},
	}

	forbiddenTokens := []string{"secret", "token", "password", "credential", "api_key", "raw_expression", "log_body", "header_value"}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			raw, err := json.Marshal(tc.val)
			if err != nil {
				t.Fatalf("json.Marshal(%s) error = %v", tc.name, err)
			}
			ptr := reflect.New(reflect.TypeOf(tc.val))
			if err := json.Unmarshal(raw, ptr.Interface()); err != nil {
				t.Fatalf("json.Unmarshal(%s) error = %v", tc.name, err)
			}
			if !reflect.DeepEqual(ptr.Elem().Interface(), tc.val) {
				t.Fatalf("round-trip mismatch:\ngot:  %#v\nwant: %#v", ptr.Elem().Interface(), tc.val)
			}

			typ := reflect.TypeOf(tc.val)
			for i := 0; i < typ.NumField(); i++ {
				tag := strings.ToLower(typ.Field(i).Tag.Get("json"))
				for _, bad := range forbiddenTokens {
					if strings.Contains(tag, bad) {
						t.Fatalf("struct %s field %s has forbidden json tag token %q (%q)", tc.name, typ.Field(i).Name, bad, tag)
					}
				}
			}
		})
	}
}
