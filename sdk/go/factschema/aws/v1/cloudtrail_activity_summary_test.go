// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package v1

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"
)

var forbiddenCloudTrailFieldNames = []string{
	"request_parameters",
	"requestParameters",
	"response_elements",
	"responseElements",
	"additional_event_data",
	"additionalEventData",
	"error_message",
	"errorMessage",
	"cloud_trail_event",
	"cloudTrailEvent",
}

var forbiddenCloudTrailSensitiveSubstrings = []string{
	"secret",
	"token",
	"password",
	"credential",
	"api_key",
	"api-key",
	"apikey",
	"authorization",
	"private_key",
}

func TestCloudTrailActivitySummaryJSONRoundTrip(t *testing.T) {
	t.Parallel()

	strPtr := func(s string) *string { return &s }
	boolPtr := func(b bool) *bool { return &b }

	want := CloudTrailActivitySummary{
		AccountID:              "123456789012",
		Region:                 "us-east-1",
		AnchorFindingUID:       "arn:aws:guardduty:us-east-1:123456789012:detector/det-1/finding/finding-001",
		AnchorFindingUpdatedAt: "2026-12-15T12:00:00Z",
		AnchorKind:             CloudTrailAnchorKindAccessKeyID,
		AnchorValue:            "ASIAEXAMPLEKEYID1234",
		WindowStart:            "2026-12-15T10:30:00Z",
		WindowEnd:              "2026-12-15T12:30:00Z",
		Events: []CloudTrailActivityEvent{
			{
				EventID:          "11111111-2222-3333-4444-555555555555",
				EventTime:        "2026-12-15T11:15:00Z",
				EventSource:      "s3.amazonaws.com",
				EventName:        "GetObject",
				AWSRegion:        "us-east-1",
				SourceIPAddress:  strPtr("198.51.100.42"),
				UserAgent:        strPtr("aws-cli/2.15.0"),
				ErrorCode:        strPtr("AccessDenied"),
				ReadOnly:         boolPtr(true),
				UserIdentityType: strPtr("AssumedRole"),
				UserIdentityARN:  strPtr("arn:aws:sts::123456789012:assumed-role/example-role/alice@example.com"),
				PrincipalID:      strPtr("AROAEXAMPLEPRINCIPAL:alice@example.com"),
				AccessKeyID:      strPtr("ASIAEXAMPLEKEYID1234"),
				ResourceARNs:     []string{"arn:aws:s3:::example-bucket"},
			},
		},
		Truncated:           false,
		CollectorInstanceID: strPtr("aws-cloud-prod-1"),
		SourceService:       strPtr("guardduty"),
	}

	raw, err := json.Marshal(want)
	if err != nil {
		t.Fatalf("json.Marshal() error = %v", err)
	}
	var got CloudTrailActivitySummary
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("json.Unmarshal() error = %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("round-trip mismatch:\ngot:  %#v\nwant: %#v", got, want)
	}
}

// TestCloudTrailActivityTypesExcludeForbiddenRawPayloadFields enforces the
// type-level redaction contract by reflection: neither CloudTrailActivitySummary
// nor CloudTrailActivityEvent (nor any nested struct) may declare a field or
// JSON tag that can carry raw CloudTrailEvent payloads, request/response
// bodies, additionalEventData, errorMessage, or credential-shaped keys.
func TestCloudTrailActivityTypesExcludeForbiddenRawPayloadFields(t *testing.T) {
	t.Parallel()

	for _, typ := range []reflect.Type{
		reflect.TypeOf(CloudTrailActivitySummary{}),
		reflect.TypeOf(CloudTrailActivityEvent{}),
	} {
		if violations := findForbiddenCloudTrailFields(typ); len(violations) > 0 {
			t.Fatalf("%s exposes forbidden field(s): %v", typ.Name(), violations)
		}
	}

	// Seeded RED self-check proving the reflection guard catches every
	// forbidden field name and JSON tag shape.
	t.Run("seeded_red_catches_forbidden_names_and_tags", func(t *testing.T) {
		t.Parallel()

		type badSnakeTags struct {
			Req   string `json:"request_parameters"`
			Resp  string `json:"response_elements"`
			Extra string `json:"additional_event_data"`
			Err   string `json:"error_message"`
			Raw   string `json:"cloud_trail_event"`
		}
		type badCamelTags struct {
			Req   string `json:"requestParameters"`
			Resp  string `json:"responseElements"`
			Extra string `json:"additionalEventData"`
			Err   string `json:"errorMessage"`
			Raw   string `json:"cloudTrailEvent"`
		}
		type badFieldNames struct {
			RequestParameters   string `json:"a"`
			ResponseElements    string `json:"b"`
			AdditionalEventData string `json:"c"`
			ErrorMessage        string `json:"d"`
			CloudTrailEvent     string `json:"e"`
		}
		type badSensitiveTag struct {
			SecretAccessKey string `json:"secret_access_key"`
		}
		type badCatchAllTypes struct {
			Bag map[string]any  `json:"bag"`
			Any any             `json:"any_val"`
			Raw json.RawMessage `json:"raw_val"`
		}

		for _, tc := range []struct {
			name      string
			typ       reflect.Type
			wantCount int
		}{
			{"snake_tags", reflect.TypeOf(badSnakeTags{}), 5},
			{"camel_tags", reflect.TypeOf(badCamelTags{}), 5},
			{"go_field_names", reflect.TypeOf(badFieldNames{}), 5},
			{"sensitive_tag", reflect.TypeOf(badSensitiveTag{}), 1},
			{"catch_all_types", reflect.TypeOf(badCatchAllTypes{}), 3},
		} {
			got := findForbiddenCloudTrailFields(tc.typ)
			if len(got) != tc.wantCount {
				t.Fatalf("%s: violations = %v (len %d), want %d", tc.name, got, len(got), tc.wantCount)
			}
		}
	})
}

func findForbiddenCloudTrailFields(root reflect.Type) []string {
	forbiddenExact := make(map[string]struct{}, len(forbiddenCloudTrailFieldNames))
	for _, name := range forbiddenCloudTrailFieldNames {
		forbiddenExact[strings.ToLower(name)] = struct{}{}
	}

	visited := map[reflect.Type]bool{}
	var violations []string

	rawMsgType := reflect.TypeOf(json.RawMessage(nil))
	unwrapCatchAll := func(ft reflect.Type) string {
		for ft.Kind() == reflect.Pointer || ft.Kind() == reflect.Slice || ft.Kind() == reflect.Array {
			if ft == rawMsgType {
				return "json.RawMessage"
			}
			ft = ft.Elem()
		}
		if ft == rawMsgType {
			return "json.RawMessage"
		}
		if ft.Kind() == reflect.Map {
			return "map"
		}
		if ft.Kind() == reflect.Interface {
			return "interface"
		}
		return ""
	}

	var walk func(t reflect.Type)
	walk = func(t reflect.Type) {
		for t.Kind() == reflect.Pointer || t.Kind() == reflect.Slice || t.Kind() == reflect.Array {
			t = t.Elem()
		}
		if t.Kind() != reflect.Struct || visited[t] {
			return
		}
		visited[t] = true

		for i := 0; i < t.NumField(); i++ {
			field := t.Field(i)
			tagName := strings.Split(field.Tag.Get("json"), ",")[0]
			checkField := func(label, raw string) bool {
				lower := strings.ToLower(raw)
				if _, banned := forbiddenExact[lower]; banned {
					violations = append(violations, t.Name()+"."+field.Name+"("+label+"="+raw+")")
					return true
				}
				for _, bad := range forbiddenCloudTrailSensitiveSubstrings {
					if strings.Contains(lower, bad) {
						violations = append(violations, t.Name()+"."+field.Name+"("+label+"="+raw+")")
						return true
					}
				}
				return false
			}

			if !checkField("field", field.Name) && tagName != "" && tagName != "-" {
				checkField("json", tagName)
			}
			if kind := unwrapCatchAll(field.Type); kind != "" {
				violations = append(violations, t.Name()+"."+field.Name+"(type="+kind+")")
			}
			walk(field.Type)
		}
	}

	walk(root)
	slices.Sort(violations)
	return violations
}
