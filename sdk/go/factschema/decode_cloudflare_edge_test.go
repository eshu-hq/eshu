// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package factschema

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	cloudflarev1 "github.com/eshu-hq/eshu/sdk/go/factschema/cloudflare/v1"
)

func baseWAFRulesetPayload() map[string]any {
	return map[string]any{
		"account_id": "acct-1001",
		"ruleset_id": "rs-4001",
		"name":       "zone-custom-waf",
		"kind":       "zone",
		"phase":      "http_request_firewall_custom",
	}
}

func assertDecodeInputInvalid(t *testing.T, err error, wantField, context string) {
	t.Helper()
	if err == nil {
		t.Fatalf("%s: error = nil, want classified *DecodeError", context)
	}
	var decodeErr *DecodeError
	if !errors.As(err, &decodeErr) {
		t.Fatalf("%s: error = %T (%v), want *DecodeError", context, err, err)
	}
	if decodeErr.Classification != ClassificationInputInvalid {
		t.Fatalf("%s: Classification = %q, want %q", context, decodeErr.Classification, ClassificationInputInvalid)
	}
	if wantField != "" && decodeErr.Field != wantField {
		t.Fatalf("%s: DecodeError.Field = %q, want %q", context, decodeErr.Field, wantField)
	}
}

// TestDecodeCloudflareWAFRuleset_ActionCountsCoercion pins direct map[string]int32
// coercion in decode_map.go: null values fail closed, integral json.Number forms
// decode cleanly, invalid/overflowing/oversized values fail closed with bounded
// errors, already-typed maps are cloned without aliasing, and empty maps stay
// non-nil empty maps.
func TestDecodeCloudflareWAFRuleset_ActionCountsCoercion(t *testing.T) {
	t.Parallel()

	t.Run("null value returns classified DecodeError instead of zero", func(t *testing.T) {
		t.Parallel()
		payload := baseWAFRulesetPayload()
		payload["action_counts"] = map[string]any{"block": nil}

		_, err := DecodeCloudflareWAFRuleset(cloudflareEnvelope(FactKindCloudflareWAFRuleset, "1.0.0", payload))
		assertDecodeInputInvalid(t, err, "", "action_counts null value")
	})

	t.Run("integral json.Number forms decode cleanly", func(t *testing.T) {
		t.Parallel()
		payload := baseWAFRulesetPayload()
		payload["action_counts"] = map[string]any{
			"block": json.Number("1e1"),
			"log":   json.Number("1.0"),
		}

		got, err := DecodeCloudflareWAFRuleset(cloudflareEnvelope(FactKindCloudflareWAFRuleset, "1.0.0", payload))
		if err != nil {
			t.Fatalf("DecodeCloudflareWAFRuleset() error = %v, want nil", err)
		}
		want := map[string]int32{"block": 10, "log": 1}
		if !reflect.DeepEqual(got.ActionCounts, want) {
			t.Fatalf("ActionCounts = %v, want %v", got.ActionCounts, want)
		}
	})

	t.Run("fractional overflow and invalid string return classified DecodeError", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name  string
			value any
		}{
			{name: "fractional json.Number", value: map[string]any{"block": json.Number("1.5")}},
			{name: "overflow json.Number", value: map[string]any{"block": json.Number("99999999999")}},
			{name: "invalid string value", value: map[string]any{"block": "ten"}},
			{name: "non-map action_counts", value: "not-a-map"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				payload := baseWAFRulesetPayload()
				payload["action_counts"] = tc.value

				_, err := DecodeCloudflareWAFRuleset(cloudflareEnvelope(FactKindCloudflareWAFRuleset, "1.0.0", payload))
				assertDecodeInputInvalid(t, err, "", tc.name)
			})
		}
	})

	t.Run("oversized json.Number returns bounded classified DecodeError", func(t *testing.T) {
		t.Parallel()
		payload := baseWAFRulesetPayload()
		payload["action_counts"] = map[string]any{
			"block": json.Number(strings.Repeat("9", 10000)),
		}

		_, err := DecodeCloudflareWAFRuleset(cloudflareEnvelope(FactKindCloudflareWAFRuleset, "1.0.0", payload))
		assertDecodeInputInvalid(t, err, "", "oversized json.Number")
		if len(err.Error()) > 512 {
			t.Fatalf("error length = %d, want <= 512", len(err.Error()))
		}
	})

	t.Run("already-typed map[string]int32 is cloned without aliasing", func(t *testing.T) {
		t.Parallel()
		original := map[string]int32{"block": 3}
		payload := baseWAFRulesetPayload()
		payload["action_counts"] = original

		got, err := DecodeCloudflareWAFRuleset(cloudflareEnvelope(FactKindCloudflareWAFRuleset, "1.0.0", payload))
		if err != nil {
			t.Fatalf("DecodeCloudflareWAFRuleset() error = %v, want nil", err)
		}
		if !reflect.DeepEqual(got.ActionCounts, map[string]int32{"block": 3}) {
			t.Fatalf("ActionCounts = %v, want map[block:3]", got.ActionCounts)
		}

		original["block"] = 99
		original["added"] = 7
		if got.ActionCounts["block"] != 3 {
			t.Fatalf("mutating input map mutated decoded ActionCounts: %v", got.ActionCounts)
		}
		if _, leaked := got.ActionCounts["added"]; leaked {
			t.Fatalf("adding key to input map leaked into decoded ActionCounts: %v", got.ActionCounts)
		}

		got.ActionCounts["decoded_only"] = 42
		if _, leaked := original["decoded_only"]; leaked {
			t.Fatalf("mutating decoded ActionCounts leaked back into input map: %v", original)
		}
	})

	t.Run("empty map decodes cleanly to non-nil empty map", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name  string
			value any
		}{
			{name: "empty map[string]any", value: map[string]any{}},
			{name: "empty map[string]int32", value: map[string]int32{}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				payload := baseWAFRulesetPayload()
				payload["action_counts"] = tc.value

				got, err := DecodeCloudflareWAFRuleset(cloudflareEnvelope(FactKindCloudflareWAFRuleset, "1.0.0", payload))
				if err != nil {
					t.Fatalf("DecodeCloudflareWAFRuleset() error = %v, want nil", err)
				}
				if got.ActionCounts == nil || len(got.ActionCounts) != 0 {
					t.Fatalf("ActionCounts = %#v, want non-nil empty map[string]int32", got.ActionCounts)
				}
			})
		}
	})
}

// TestDecodeCloudflareWAFRuleset_NestedRuleSummaryContract pins the documented
// split between top-level DecodeCloudflareWAFRuleset required-field enforcement
// and JSON Schema / conformance enforcement of nested WAFRuleSummary required
// fields (rule_id, action, enabled), matching sibling families.
func TestDecodeCloudflareWAFRuleset_NestedRuleSummaryContract(t *testing.T) {
	t.Parallel()

	t.Run("valid WAFRuleSummary round-trips directly and over wire JSON", func(t *testing.T) {
		t.Parallel()
		want := cloudflarev1.WAFRuleset{
			AccountID: "acct-1001",
			RulesetID: "rs-4001",
			Name:      "zone-custom-waf",
			Kind:      "zone",
			Phase:     "http_request_firewall_custom",
			RuleSummaries: []cloudflarev1.WAFRuleSummary{
				{
					RuleID:                "rule-1",
					Action:                "block",
					Enabled:               true,
					Ref:                   stringPtr("ref-1"),
					Category:              stringPtr("custom"),
					Description:           stringPtr("block bad requests"),
					ExpressionFingerprint: stringPtr("sha256:1111222233334444"),
				},
				{
					RuleID:  "rule-2",
					Action:  "log",
					Enabled: false,
				},
			},
		}
		assertCloudflareRoundTrip(t, FactKindCloudflareWAFRuleset, want, EncodeCloudflareWAFRuleset, DecodeCloudflareWAFRuleset)
	})

	t.Run("checked-in schema requires rule_id action enabled on rule_summaries items", func(t *testing.T) {
		t.Parallel()
		raw, ok := SchemaBytes(FactKindCloudflareWAFRuleset)
		if !ok {
			t.Fatalf("SchemaBytes(%q) ok = false, want true", FactKindCloudflareWAFRuleset)
		}
		var doc map[string]any
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatalf("unmarshal schema: %v", err)
		}
		props, _ := doc["properties"].(map[string]any)
		ruleSummaries, _ := props["rule_summaries"].(map[string]any)
		items, _ := ruleSummaries["items"].(map[string]any)
		rawRequired, ok := items["required"].([]any)
		if !ok {
			t.Fatalf("properties.rule_summaries.items.required missing or non-array: %#v", items["required"])
		}
		got := make([]string, 0, len(rawRequired))
		for _, entry := range rawRequired {
			s, isStr := entry.(string)
			if !isStr {
				t.Fatalf("non-string required entry: %#v", entry)
			}
			got = append(got, s)
		}
		want := []string{"rule_id", "action", "enabled"}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("properties.rule_summaries.items.required = %v, want %v", got, want)
		}
	})

	t.Run("DecodeCloudflareWAFRuleset enforces top-level required keys while nested required keys belong to schema conformance", func(t *testing.T) {
		t.Parallel()

		// Missing top-level required field must fail closed with *DecodeError naming the field.
		missingTopLevel := baseWAFRulesetPayload()
		delete(missingTopLevel, "phase")
		_, err := DecodeCloudflareWAFRuleset(cloudflareEnvelope(FactKindCloudflareWAFRuleset, "1.0.0", missingTopLevel))
		assertDecodeInputInvalid(t, err, "phase", "missing top-level phase")

		// Nested WAFRuleSummary required fields are enforced by JSON Schema and
		// collector/conformance rather than decodeLatestMajor (matching sibling
		// families such as aws/v1.DNSAliasTarget and semantic/v1.CodeEntityRef).
		nestedMissing := baseWAFRulesetPayload()
		nestedMissing["rule_summaries"] = []any{
			map[string]any{"action": "block"},
		}
		got, err := DecodeCloudflareWAFRuleset(cloudflareEnvelope(FactKindCloudflareWAFRuleset, "1.0.0", nestedMissing))
		if err != nil {
			t.Fatalf("DecodeCloudflareWAFRuleset(nested missing fields) error = %v, want nil under top-level-only decode contract", err)
		}
		if len(got.RuleSummaries) != 1 || got.RuleSummaries[0].Action != "block" || got.RuleSummaries[0].RuleID != "" || got.RuleSummaries[0].Enabled {
			t.Fatalf("RuleSummaries = %+v, want [{RuleID:\"\" Action:\"block\" Enabled:false}]", got.RuleSummaries)
		}
	})
}
