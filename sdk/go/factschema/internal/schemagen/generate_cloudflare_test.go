// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package schemagen

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestCloudflareSchemaGeneratorsProduceValidOpenSchemas(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		wantID   string
		generate func() ([]byte, error)
	}{
		{"cloudflare_zone", CloudflareZoneSchemaID, CloudflareZoneSchema},
		{"cloudflare_dns_record", CloudflareDNSRecordSchemaID, CloudflareDNSRecordSchema},
		{"cloudflare_waf_ruleset", CloudflareWAFRulesetSchemaID, CloudflareWAFRulesetSchema},
		{"cloudflare_edge_rule", CloudflareEdgeRuleSchemaID, CloudflareEdgeRuleSchema},
		{"cloudflare_zero_trust_tunnel", CloudflareZeroTrustTunnelSchemaID, CloudflareZeroTrustTunnelSchema},
		{"cloudflare_access_app", CloudflareAccessAppSchemaID, CloudflareAccessAppSchema},
		{"cloudflare_logpush_job", CloudflareLogpushJobSchemaID, CloudflareLogpushJobSchema},
		{"cloudflare_collection_warning", CloudflareCollectionWarningSchemaID, CloudflareCollectionWarningSchema},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			data, err := tc.generate()
			if err != nil {
				t.Fatalf("%s schema generate error = %v", tc.name, err)
			}
			var doc map[string]any
			if err := json.Unmarshal(data, &doc); err != nil {
				t.Fatalf("%s invalid JSON: %v", tc.name, err)
			}
			if gotID, _ := doc["$id"].(string); gotID != tc.wantID {
				t.Fatalf("$id = %q, want %q", gotID, tc.wantID)
			}
			if addProps, ok := doc["additionalProperties"].(bool); !ok || !addProps {
				t.Fatalf("additionalProperties = %v, want true", doc["additionalProperties"])
			}
			if !strings.Contains(string(data), `"account_id"`) {
				t.Fatalf("%s schema missing account_id property", tc.name)
			}
		})
	}
}
