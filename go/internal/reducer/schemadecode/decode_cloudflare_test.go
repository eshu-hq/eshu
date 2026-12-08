// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package schemadecode

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
)

func TestDecodeCloudflareValidPayloadsAndRequiredFields(t *testing.T) {
	t.Parallel()

	t.Run("cloudflare_zone", func(t *testing.T) {
		t.Parallel()
		zone, err := DecodeCloudflareZone(facts.Envelope{
			FactKind:      cloud.CloudflareZoneFactKind,
			SchemaVersion: cloud.CloudflareZoneSchemaVersion,
			Payload: map[string]any{
				"account_id": "acct-cf-1",
				"zone_id":    "zone-1",
				"zone_name":  "example.com",
				"status":     "active",
			},
		})
		if err != nil {
			t.Fatalf("DecodeCloudflareZone() error = %v", err)
		}
		if zone.ZoneID != "zone-1" || zone.ZoneName != "example.com" {
			t.Fatalf("unexpected decoded zone: %+v", zone)
		}
		badEnv := facts.Envelope{FactKind: cloud.CloudflareZoneFactKind, SchemaVersion: "1.0.0", Payload: map[string]any{}}
		_, err = DecodeCloudflareZone(badEnv)
		_, ok, fatal := factdecode.PartitionDecodeFailures(badEnv, err)
		if fatal != nil || !ok {
			t.Fatalf("expected input_invalid quarantine for empty zone payload, got ok=%v fatal=%v err=%v", ok, fatal, err)
		}
	})

	t.Run("cloudflare_dns_record", func(t *testing.T) {
		t.Parallel()
		rec, err := DecodeCloudflareDNSRecord(facts.Envelope{
			FactKind:      cloud.CloudflareDNSRecordFactKind,
			SchemaVersion: cloud.CloudflareDNSRecordSchemaVersion,
			Payload: map[string]any{
				"account_id":             "acct-cf-1",
				"zone_id":                "zone-1",
				"record_id":              "rec-1",
				"record_name":            "api.example.com",
				"normalized_record_name": "api.example.com",
				"record_type":            "CNAME",
				"proxied":                true,
				"target":                 "alb-1.us-east-1.elb.amazonaws.com",
				"normalized_target":      "alb-1.us-east-1.elb.amazonaws.com",
			},
		})
		if err != nil {
			t.Fatalf("DecodeCloudflareDNSRecord() error = %v", err)
		}
		if rec.RecordID != "rec-1" || !rec.Proxied {
			t.Fatalf("unexpected decoded dns record: %+v", rec)
		}
	})

	t.Run("cloudflare_waf_ruleset", func(t *testing.T) {
		t.Parallel()
		waf, err := DecodeCloudflareWAFRuleset(facts.Envelope{
			FactKind:      cloud.CloudflareWAFRulesetFactKind,
			SchemaVersion: cloud.CloudflareWAFRulesetSchemaVersion,
			Payload: map[string]any{
				"account_id": "acct-cf-1",
				"ruleset_id": "waf-1",
				"name":       "Managed WAF",
				"kind":       "managed",
				"phase":      "http_request_firewall_managed",
			},
		})
		if err != nil {
			t.Fatalf("DecodeCloudflareWAFRuleset() error = %v", err)
		}
		if waf.RulesetID != "waf-1" {
			t.Fatalf("unexpected decoded waf ruleset: %+v", waf)
		}
	})

	t.Run("cloudflare_edge_rule", func(t *testing.T) {
		t.Parallel()
		rule, err := DecodeCloudflareEdgeRule(facts.Envelope{
			FactKind:      cloud.CloudflareEdgeRuleFactKind,
			SchemaVersion: cloud.CloudflareEdgeRuleSchemaVersion,
			Payload: map[string]any{
				"account_id":            "acct-cf-1",
				"zone_id":               "zone-1",
				"rule_id":               "er-1",
				"rule_family":           "transform",
				"enabled":               true,
				"phase":                 "http_request_late_transform",
				"modified_header_names": []any{"X-Edge-Secret"},
			},
		})
		if err != nil {
			t.Fatalf("DecodeCloudflareEdgeRule() error = %v", err)
		}
		if rule.RuleID != "er-1" || len(rule.ModifiedHeaderNames) != 1 {
			t.Fatalf("unexpected decoded edge rule: %+v", rule)
		}
	})

	t.Run("cloudflare_zero_trust_tunnel", func(t *testing.T) {
		t.Parallel()
		tun, err := DecodeCloudflareZeroTrustTunnel(facts.Envelope{
			FactKind:      cloud.CloudflareZeroTrustTunnelFactKind,
			SchemaVersion: cloud.CloudflareZeroTrustTunnelSchemaVersion,
			Payload: map[string]any{
				"account_id": "acct-cf-1",
				"tunnel_id":  "tun-1",
				"name":       "prod-tunnel",
				"status":     "healthy",
			},
		})
		if err != nil {
			t.Fatalf("DecodeCloudflareZeroTrustTunnel() error = %v", err)
		}
		if tun.TunnelID != "tun-1" {
			t.Fatalf("unexpected decoded tunnel: %+v", tun)
		}
	})

	t.Run("cloudflare_access_app", func(t *testing.T) {
		t.Parallel()
		app, err := DecodeCloudflareAccessApp(facts.Envelope{
			FactKind:      cloud.CloudflareAccessAppFactKind,
			SchemaVersion: cloud.CloudflareAccessAppSchemaVersion,
			Payload: map[string]any{
				"account_id": "acct-cf-1",
				"app_id":     "app-1",
				"name":       "Admin Portal",
				"app_type":   "self_hosted",
			},
		})
		if err != nil {
			t.Fatalf("DecodeCloudflareAccessApp() error = %v", err)
		}
		if app.AppID != "app-1" {
			t.Fatalf("unexpected decoded access app: %+v", app)
		}
	})

	t.Run("cloudflare_logpush_job", func(t *testing.T) {
		t.Parallel()
		job, err := DecodeCloudflareLogpushJob(facts.Envelope{
			FactKind:      cloud.CloudflareLogpushJobFactKind,
			SchemaVersion: cloud.CloudflareLogpushJobSchemaVersion,
			Payload: map[string]any{
				"account_id":         "acct-cf-1",
				"job_id":             "job-42",
				"dataset":            "http_requests",
				"enabled":            true,
				"destination_scheme": "s3",
			},
		})
		if err != nil {
			t.Fatalf("DecodeCloudflareLogpushJob() error = %v", err)
		}
		if job.JobID != "job-42" {
			t.Fatalf("unexpected decoded logpush job: %+v", job)
		}
	})

	t.Run("cloudflare_collection_warning", func(t *testing.T) {
		t.Parallel()
		warn, err := DecodeCloudflareCollectionWarning(facts.Envelope{
			FactKind:      cloud.CloudflareCollectionWarningFactKind,
			SchemaVersion: cloud.CloudflareCollectionWarningSchemaVersion,
			Payload: map[string]any{
				"account_id":   "acct-cf-1",
				"warning_kind": "permission_denied",
				"outcome":      "permission_hidden",
			},
		})
		if err != nil {
			t.Fatalf("DecodeCloudflareCollectionWarning() error = %v", err)
		}
		if warn.WarningKind != "permission_denied" {
			t.Fatalf("unexpected decoded collection warning: %+v", warn)
		}
	})
}
