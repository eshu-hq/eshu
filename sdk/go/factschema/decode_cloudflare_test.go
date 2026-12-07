// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package factschema

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	cloudflarev1 "github.com/eshu-hq/eshu/sdk/go/factschema/cloudflare/v1"
)

func cloudflareInt32Ptr(v int32) *int32 { return &v }
func cloudflareInt64Ptr(v int64) *int64 { return &v }

func cloudflareEnvelope(kind, schemaVersion string, payload map[string]any) Envelope {
	return Envelope{
		FactKind:      kind,
		SchemaVersion: schemaVersion,
		Payload:       payload,
	}
}

func jsonRoundTripPayload(t *testing.T, payload map[string]any) map[string]any {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("json.Marshal(payload) error = %v", err)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("json.Unmarshal(payload) error = %v", err)
	}
	return out
}

func assertCloudflareRoundTrip[T any](
	t *testing.T,
	kind string,
	want T,
	encode func(T) (map[string]any, error),
	decode func(Envelope) (T, error),
) {
	t.Helper()

	payload, err := encode(want)
	if err != nil {
		t.Fatalf("encode %s error = %v, want nil", kind, err)
	}

	gotDirect, err := decode(cloudflareEnvelope(kind, "1.0.0", payload))
	if err != nil {
		t.Fatalf("decode direct %s error = %v, want nil", kind, err)
	}
	if !reflect.DeepEqual(gotDirect, want) {
		t.Fatalf("direct round trip %s mismatch:\ngot:  %+v\nwant: %+v", kind, gotDirect, want)
	}

	wire := jsonRoundTripPayload(t, payload)
	gotWire, err := decode(cloudflareEnvelope(kind, "1.0.0", wire))
	if err != nil {
		t.Fatalf("decode wire %s error = %v, want nil", kind, err)
	}
	if !reflect.DeepEqual(gotWire, want) {
		t.Fatalf("wire round trip %s mismatch:\ngot:  %+v\nwant: %+v", kind, gotWire, want)
	}
}

func TestDecodeCloudflare_AllKindsRoundTrip(t *testing.T) {
	t.Parallel()

	t.Run(FactKindCloudflareZone, func(t *testing.T) {
		t.Parallel()
		want := cloudflarev1.Zone{
			AccountID:           "acct-1001",
			ZoneID:              "zone-2001",
			ZoneName:            "example.com",
			Status:              "active",
			AccountName:         stringPtr("Acme Edge"),
			Paused:              boolPtr(false),
			Type:                stringPtr("full"),
			PlanName:            stringPtr("Enterprise"),
			DevelopmentMode:     boolPtr(false),
			NameServers:         []string{"ada.ns.cloudflare.com", "bob.ns.cloudflare.com"},
			OriginalNameServers: []string{"ns1.legacy.example.net"},
			TLSMode:             stringPtr("strict"),
			MinTLSVersion:       stringPtr("1.2"),
			AlwaysUseHTTPS:      boolPtr(true),
			CorrelationAnchors:  []string{"dns:example.com"},
		}
		assertCloudflareRoundTrip(t, FactKindCloudflareZone, want, EncodeCloudflareZone, DecodeCloudflareZone)
	})

	t.Run(FactKindCloudflareDNSRecord, func(t *testing.T) {
		t.Parallel()
		want := cloudflarev1.DNSRecord{
			AccountID:            "acct-1001",
			ZoneID:               "zone-2001",
			RecordID:             "rec-3001",
			RecordName:           "API.example.com.",
			NormalizedRecordName: "api.example.com",
			RecordType:           "CNAME",
			Proxied:              true,
			ZoneName:             stringPtr("example.com"),
			Proxiable:            boolPtr(true),
			Target:               stringPtr("api-origin.example.net"),
			NormalizedTarget:     stringPtr("api-origin.example.net"),
			TargetFingerprint:    stringPtr("sha256:0123456789abcdef"),
			TargetRedacted:       boolPtr(false),
			TTLSeconds:           cloudflareInt64Ptr(300),
			Priority:             cloudflareInt32Ptr(10),
			Comment:              stringPtr("public api ingress"),
			Tags:                 []string{"env:prod", "team:edge"},
			CorrelationAnchors:   []string{"hostname:api.example.com"},
		}
		assertCloudflareRoundTrip(t, FactKindCloudflareDNSRecord, want, EncodeCloudflareDNSRecord, DecodeCloudflareDNSRecord)
	})

	t.Run(FactKindCloudflareWAFRuleset, func(t *testing.T) {
		t.Parallel()
		want := cloudflarev1.WAFRuleset{
			AccountID:          "acct-1001",
			RulesetID:          "rs-4001",
			Name:               "zone-custom-waf",
			Kind:               "zone",
			Phase:              "http_request_firewall_custom",
			ZoneID:             stringPtr("zone-2001"),
			ZoneName:           stringPtr("example.com"),
			Version:            stringPtr("7"),
			Enabled:            boolPtr(true),
			RuleCount:          cloudflareInt32Ptr(2),
			EnabledRuleCount:   cloudflareInt32Ptr(1),
			ActionCounts:       map[string]int32{"block": 1, "log": 1},
			ManagedRulesetRefs: []string{"managed-owasp-core"},
			RuleSummaries: []cloudflarev1.WAFRuleSummary{
				{
					RuleID:                "rule-4001-a",
					Action:                "block",
					Enabled:               true,
					Ref:                   stringPtr("block-admin-probe"),
					Category:              stringPtr("custom"),
					Description:           stringPtr("Block non-corporate admin path probes"),
					ExpressionFingerprint: stringPtr("sha256:aaaa1111bbbb2222"),
				},
				{
					RuleID:  "rule-4001-b",
					Action:  "log",
					Enabled: false,
				},
			},
			CorrelationAnchors: []string{"zone:zone-2001"},
		}
		assertCloudflareRoundTrip(t, FactKindCloudflareWAFRuleset, want, EncodeCloudflareWAFRuleset, DecodeCloudflareWAFRuleset)
	})

	t.Run(FactKindCloudflareEdgeRule, func(t *testing.T) {
		t.Parallel()
		want := cloudflarev1.EdgeRule{
			AccountID:             "acct-1001",
			ZoneID:                "zone-2001",
			RuleID:                "edge-5001",
			RuleFamily:            "origin_rule",
			Enabled:               true,
			ZoneName:              stringPtr("example.com"),
			RulesetID:             stringPtr("rs-origin-1"),
			Phase:                 stringPtr("http_request_origin"),
			Description:           stringPtr("Route API to internal origin port"),
			Action:                stringPtr("route"),
			Priority:              cloudflareInt32Ptr(1),
			TargetHostnames:       []string{"api.example.com"},
			OriginHostOverride:    stringPtr("origin-api.internal.example.net"),
			OriginPortOverride:    cloudflareInt32Ptr(8443),
			ModifiedHeaderNames:   []string{"X-Edge-Region", "X-Forwarded-Proto"},
			ExpressionFingerprint: stringPtr("sha256:cccc3333dddd4444"),
			CorrelationAnchors:    []string{"hostname:api.example.com"},
		}
		assertCloudflareRoundTrip(t, FactKindCloudflareEdgeRule, want, EncodeCloudflareEdgeRule, DecodeCloudflareEdgeRule)
	})

	t.Run(FactKindCloudflareZeroTrustTunnel, func(t *testing.T) {
		t.Parallel()
		want := cloudflarev1.ZeroTrustTunnel{
			AccountID:          "acct-1001",
			TunnelID:           "tun-6001",
			Name:               "prod-edge-tunnel",
			Status:             "healthy",
			TunnelType:         stringPtr("cfd_tunnel"),
			RemoteConfig:       boolPtr(true),
			ConnectionCount:    cloudflareInt32Ptr(4),
			IngressHostnames:   []string{"admin.example.com", "metrics.example.com"},
			OriginServices:     []string{"http://admin.internal:8080", "http://metrics.internal:9090"},
			ConnectorVersions:  []string{"2026.2.0"},
			CreatedAt:          stringPtr("2026-01-15T12:00:00Z"),
			CorrelationAnchors: []string{"hostname:admin.example.com"},
		}
		assertCloudflareRoundTrip(t, FactKindCloudflareZeroTrustTunnel, want, EncodeCloudflareZeroTrustTunnel, DecodeCloudflareZeroTrustTunnel)
	})

	t.Run(FactKindCloudflareAccessApp, func(t *testing.T) {
		t.Parallel()
		want := cloudflarev1.AccessApp{
			AccountID:              "acct-1001",
			AppID:                  "app-7001",
			Name:                   "Admin Portal",
			AppType:                "self_hosted",
			Domain:                 stringPtr("admin.example.com"),
			SelfHostedDomains:      []string{"admin.example.com", "admin-eu.example.com"},
			SessionDuration:        stringPtr("12h"),
			AllowedIDPCount:        cloudflareInt32Ptr(2),
			PolicyCount:            cloudflareInt32Ptr(3),
			ServiceAuthEnabled:     boolPtr(true),
			AutoRedirectToIdentity: boolPtr(false),
			CorrelationAnchors:     []string{"hostname:admin.example.com"},
		}
		assertCloudflareRoundTrip(t, FactKindCloudflareAccessApp, want, EncodeCloudflareAccessApp, DecodeCloudflareAccessApp)
	})

	t.Run(FactKindCloudflareLogpushJob, func(t *testing.T) {
		t.Parallel()
		want := cloudflarev1.LogpushJob{
			AccountID:              "acct-1001",
			JobID:                  "8001",
			Dataset:                "http_requests",
			Enabled:                true,
			DestinationScheme:      "s3",
			ZoneID:                 stringPtr("zone-2001"),
			ZoneName:               stringPtr("example.com"),
			Name:                   stringPtr("prod-http-s3"),
			DestinationHost:        stringPtr("s3.us-east-1.amazonaws.com"),
			DestinationBucket:      stringPtr("acme-edge-logs-prod"),
			DestinationPathPrefix:  stringPtr("cloudflare/http_requests"),
			DestinationFingerprint: stringPtr("sha256:eeee5555ffff6666"),
			Frequency:              stringPtr("high"),
			Kind:                   stringPtr("edge"),
			LastCompleteAt:         stringPtr("2026-03-01T10:00:00Z"),
			LastErrorAt:            stringPtr("2026-02-20T04:15:00Z"),
			CorrelationAnchors:     []string{"s3:acme-edge-logs-prod"},
		}
		assertCloudflareRoundTrip(t, FactKindCloudflareLogpushJob, want, EncodeCloudflareLogpushJob, DecodeCloudflareLogpushJob)
	})

	t.Run(FactKindCloudflareCollectionWarning, func(t *testing.T) {
		t.Parallel()
		want := cloudflarev1.CollectionWarning{
			AccountID:   "acct-1001",
			WarningKind: "permission_denied",
			Outcome:     "skipped",
			ZoneID:      stringPtr("zone-2001"),
			Endpoint:    stringPtr("/zones/zone-2001/logpush/jobs"),
			HTTPStatus:  cloudflareInt32Ptr(403),
			Reason:      stringPtr("missing Logs Read scope"),
			Retryable:   boolPtr(false),
			HiddenCount: cloudflareInt64Ptr(0),
		}
		assertCloudflareRoundTrip(t, FactKindCloudflareCollectionWarning, want, EncodeCloudflareCollectionWarning, DecodeCloudflareCollectionWarning)
	})
}

// TestDecodeCloudflare_OptionalNilVsZeroDistinct proves optional pointer fields
// keep nil distinct from explicit zero values (false, 0, "") across round trips.
func TestDecodeCloudflare_OptionalNilVsZeroDistinct(t *testing.T) {
	t.Parallel()

	absent := cloudflarev1.CollectionWarning{
		AccountID:   "acct-1001",
		WarningKind: "truncated",
		Outcome:     "partial",
	}
	absentPayload, err := EncodeCloudflareCollectionWarning(absent)
	if err != nil {
		t.Fatalf("EncodeCloudflareCollectionWarning(absent) error = %v", err)
	}
	for _, key := range []string{"zone_id", "endpoint", "http_status", "reason", "retryable", "hidden_count"} {
		if _, present := absentPayload[key]; present {
			t.Fatalf("absent optional key %q present in encoded payload", key)
		}
	}
	decodedAbsent, err := DecodeCloudflareCollectionWarning(cloudflareEnvelope(FactKindCloudflareCollectionWarning, "1.0.0", absentPayload))
	if err != nil {
		t.Fatalf("DecodeCloudflareCollectionWarning(absent) error = %v", err)
	}
	if decodedAbsent.Retryable != nil || decodedAbsent.HiddenCount != nil || decodedAbsent.HTTPStatus != nil || decodedAbsent.Reason != nil {
		t.Fatalf("absent optionals decoded non-nil: %+v", decodedAbsent)
	}

	explicitZero := cloudflarev1.CollectionWarning{
		AccountID:   "acct-1001",
		WarningKind: "truncated",
		Outcome:     "partial",
		HTTPStatus:  cloudflareInt32Ptr(0),
		Reason:      stringPtr(""),
		Retryable:   boolPtr(false),
		HiddenCount: cloudflareInt64Ptr(0),
	}
	assertCloudflareRoundTrip(t, FactKindCloudflareCollectionWarning, explicitZero, EncodeCloudflareCollectionWarning, DecodeCloudflareCollectionWarning)
}

func TestDecodeCloudflare_MissingAndNullRequiredFieldsReturnDecodeError(t *testing.T) {
	t.Parallel()

	payload := map[string]any{
		"account_id": "acct-1001",
		"zone_id":    "zone-2001",
		"status":     "active",
	}
	_, err := DecodeCloudflareZone(cloudflareEnvelope(FactKindCloudflareZone, "1.0.0", payload))
	var decodeErr *DecodeError
	if !errors.As(err, &decodeErr) {
		t.Fatalf("missing zone_name error = %v, want *DecodeError", err)
	}
	if decodeErr.Classification != ClassificationInputInvalid || decodeErr.Field != "zone_name" {
		t.Fatalf("DecodeError = {%q, %q}, want {%q, %q}", decodeErr.Classification, decodeErr.Field, ClassificationInputInvalid, "zone_name")
	}

	payload["zone_name"] = nil
	_, err = DecodeCloudflareZone(cloudflareEnvelope(FactKindCloudflareZone, "1.0.0", payload))
	decodeErr = nil
	if !errors.As(err, &decodeErr) {
		t.Fatalf("null zone_name error = %v, want *DecodeError", err)
	}
	if decodeErr.Classification != ClassificationInputInvalid || decodeErr.Field != "zone_name" {
		t.Fatalf("DecodeError on null = {%q, %q}, want {%q, %q}", decodeErr.Classification, decodeErr.Field, ClassificationInputInvalid, "zone_name")
	}
}

func TestDecodeCloudflare_UnsupportedMajorDeadLetters(t *testing.T) {
	t.Parallel()

	kinds := []string{
		FactKindCloudflareZone,
		FactKindCloudflareDNSRecord,
		FactKindCloudflareWAFRuleset,
		FactKindCloudflareEdgeRule,
		FactKindCloudflareZeroTrustTunnel,
		FactKindCloudflareAccessApp,
		FactKindCloudflareLogpushJob,
		FactKindCloudflareCollectionWarning,
	}
	for _, kind := range kinds {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			env := cloudflareEnvelope(kind, "2.0.0", fullPayloadForKind(t, kind))
			err := decodeEnvelopeByKind(t, env)
			if !errors.Is(err, ErrUnsupportedSchemaMajor) {
				t.Fatalf("decode %s major 2 error = %v, want ErrUnsupportedSchemaMajor", kind, err)
			}
			var decodeErr *DecodeError
			if !errors.As(err, &decodeErr) || decodeErr.Classification != ClassificationInputInvalid {
				t.Fatalf("decode %s major 2 error = %v, want classified *DecodeError", kind, err)
			}
		})
	}
}

// TestCloudflareSchemasHaveNoForbiddenSensitiveProperties is the schema-hygiene
// regression test locking the privacy boundary across every cloudflare_*.v1
// JSON Schema (top-level and nested objects): zero property names may expose
// secrets, tokens, credentials, raw WAF/edge expressions, raw header values, or
// raw Logpush log payloads.
func TestCloudflareSchemasHaveNoForbiddenSensitiveProperties(t *testing.T) {
	t.Parallel()

	forbiddenSubstrings := []string{
		"secret",
		"token",
		"password",
		"credential",
		"api_key",
		"private_key",
		"authorization",
		"cookie",
		"header_value",
		"raw_header",
		"log_body",
		"log_payload",
		"raw_log",
		"raw_payload",
		"destination_conf",
		"destination_url",
		"raw_expression",
		"filter_expression",
	}

	var checkObject func(t *testing.T, file, path string, node map[string]any)
	checkObject = func(t *testing.T, file, path string, node map[string]any) {
		t.Helper()
		if props, ok := node["properties"].(map[string]any); ok {
			for name, rawProp := range props {
				lower := strings.ToLower(name)
				for _, bad := range forbiddenSubstrings {
					if strings.Contains(lower, bad) {
						t.Errorf("schema/%s property %s%q matches forbidden sensitive pattern %q", file, path, name, bad)
					}
				}
				if strings.Contains(lower, "expression") && lower != "expression_fingerprint" {
					t.Errorf("schema/%s property %s%q exposes an expression field other than expression_fingerprint", file, path, name)
				}
				if propMap, ok := rawProp.(map[string]any); ok {
					checkObject(t, file, path+name+".", propMap)
				}
			}
		}
		if items, ok := node["items"].(map[string]any); ok {
			checkObject(t, file, path+"[].", items)
		}
	}

	for _, tc := range cloudflareSchemaCases {
		t.Run(tc.file, func(t *testing.T) {
			t.Parallel()
			raw, err := os.ReadFile(filepath.Join("schema", tc.file))
			if err != nil {
				t.Fatalf("read schema/%s: %v", tc.file, err)
			}
			var doc map[string]any
			if err := json.Unmarshal(raw, &doc); err != nil {
				t.Fatalf("unmarshal schema/%s: %v", tc.file, err)
			}
			checkObject(t, tc.file, "", doc)
		})
	}
}
