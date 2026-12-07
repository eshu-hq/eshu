// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package v1

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

var forbiddenSensitiveJSONTokens = []string{
	"secret",
	"token",
	"password",
	"credential",
	"api_key",
	"raw_expression",
	"log_body",
	"header_value",
}

func TestCloudflareV1StructsJSONRoundTripAndNoSensitiveTags(t *testing.T) {
	t.Parallel()

	strPtr := func(s string) *string { return &s }
	boolPtr := func(b bool) *bool { return &b }
	i32Ptr := func(v int32) *int32 { return &v }
	i64Ptr := func(v int64) *int64 { return &v }

	cases := []struct {
		name              string
		val               any
		wantVisitedNested []reflect.Type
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
			wantVisitedNested: []reflect.Type{reflect.TypeOf(WAFRuleSummary{})},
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

	for _, tc := range cases {
		tc := tc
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

			visited := map[reflect.Type]bool{}
			violations := findSensitiveJSONTags(reflect.TypeOf(tc.val), tc.name, forbiddenSensitiveJSONTokens, visited)
			if len(violations) > 0 {
				t.Fatalf("forbidden json tags found:\n%s", strings.Join(violations, "\n"))
			}
			if !visited[reflect.TypeOf(tc.val)] {
				t.Fatalf("root struct %s was not visited", tc.name)
			}
			for _, nested := range tc.wantVisitedNested {
				if !visited[nested] {
					t.Fatalf("nested struct %s was not visited while walking %s", nested.Name(), tc.name)
				}
			}
		})
	}
}

// TestFindSensitiveJSONTagsRecursiveSensitivity proves the recursive walker
// descends through slices, pointers, arrays, and maps (including cyclic
// references) and catches forbidden tags on nested structs rather than
// skipping them silently.
func TestFindSensitiveJSONTagsRecursiveSensitivity(t *testing.T) {
	t.Parallel()

	type badLeaf struct {
		RawExpr string `json:"raw_expression"`
	}
	type badMapVal struct {
		APIKey string `json:"api_key"`
	}
	type container struct {
		SlicePtrs []*badLeaf           `json:"items"`
		Arr       [1]*badLeaf          `json:"arr"`
		ByName    map[string]badMapVal `json:"by_name"`
		Self      *container           `json:"self,omitempty"`
	}

	visited := map[reflect.Type]bool{}
	violations := findSensitiveJSONTags(reflect.TypeOf(container{}), "container", forbiddenSensitiveJSONTokens, visited)
	if !visited[reflect.TypeOf(badLeaf{})] {
		t.Fatal("expected recursive walker to visit badLeaf through slice/pointer")
	}
	if !visited[reflect.TypeOf(badMapVal{})] {
		t.Fatal("expected recursive walker to visit badMapVal through map value")
	}
	if len(violations) != 2 {
		t.Fatalf("got %d violations (%v), want 2 (badLeaf.RawExpr and badMapVal.APIKey)", len(violations), violations)
	}
}

func findSensitiveJSONTags(typ reflect.Type, path string, forbidden []string, visited map[reflect.Type]bool) []string {
	for typ.Kind() == reflect.Pointer || typ.Kind() == reflect.Slice || typ.Kind() == reflect.Array {
		typ = typ.Elem()
	}
	if typ.Kind() == reflect.Map {
		var out []string
		out = append(out, findSensitiveJSONTags(typ.Key(), path+".<key>", forbidden, visited)...)
		out = append(out, findSensitiveJSONTags(typ.Elem(), path+".<val>", forbidden, visited)...)
		return out
	}
	if typ.Kind() != reflect.Struct {
		return nil
	}
	if visited[typ] {
		return nil
	}
	visited[typ] = true

	var violations []string
	for i := 0; i < typ.NumField(); i++ {
		field := typ.Field(i)
		fieldPath := path + "." + field.Name
		tag := strings.ToLower(field.Tag.Get("json"))
		for _, bad := range forbidden {
			if strings.Contains(tag, bad) {
				violations = append(violations, fmt.Sprintf("struct field %s has forbidden json tag token %q (%q)", fieldPath, bad, tag))
			}
		}
		violations = append(violations, findSensitiveJSONTags(field.Type, fieldPath, forbidden, visited)...)
	}
	return violations
}
