// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import "testing"

// TestMetricsTimeSeriesSourceFromEnvIgnoresVulnerabilityFixtures pins issue
// #9323's first criterion: the B-7 fixture list carries
// vulnerability-intelligence instances alongside the Prometheus source, and
// the metrics wiring must keep resolving the Prometheus instance.
func TestMetricsTimeSeriesSourceFromEnvIgnoresVulnerabilityFixtures(t *testing.T) {
	t.Parallel()
	env := map[string]string{
		"ESHU_COLLECTOR_INSTANCES_JSON": `[{
		  "instance_id": "golden-prometheus-range",
		  "collector_kind": "prometheus_mimir",
		  "mode": "continuous",
		  "enabled": true,
		  "bootstrap": false,
		  "claims_enabled": false,
		  "display_name": "Golden Prometheus range source",
		  "configuration": {"targets": [
		    {"provider": "prometheus", "base_url": "http://127.0.0.1:19090", "tenant_id": "golden-corpus", "enabled": true}
		  ]}
		}, {
		  "instance_id": "collector-vulnintel-nvd-known",
		  "collector_kind": "vulnerability_intelligence",
		  "mode": "continuous",
		  "enabled": true,
		  "bootstrap": false,
		  "claims_enabled": false,
		  "display_name": "Golden NVD known-CVE fixture",
		  "configuration": {"targets": [
		    {"scope_id": "vulnerability_intelligence:supply-chain-demo:nvd-known",
		     "source": "nvd", "cve_ids": ["CVE-2026-19227"],
		     "feed_url": "https://nvd.supply-chain-demo.test/rest/json/cves/2.0"}
		  ]}
		}]`,
		"ESHU_PROMETHEUS_MIMIR_COLLECTOR_INSTANCE_ID": "golden-prometheus-range",
	}
	source, err := metricsTimeSeriesSourceFromEnv(func(k string) string { return env[k] }, nil)
	if err != nil {
		t.Fatalf("metricsTimeSeriesSourceFromEnv() error = %v", err)
	}
	if source == nil {
		t.Fatal("metricsTimeSeriesSourceFromEnv() = nil, want the Prometheus source")
	}
}

// TestMetricsTimeSeriesSourceFromEnvAbsentWithoutPrometheus documents that a
// vulnerability-only instance list is not an error: the metrics source is
// simply unconfigured.
func TestMetricsTimeSeriesSourceFromEnvAbsentWithoutPrometheus(t *testing.T) {
	t.Parallel()
	env := map[string]string{
		"ESHU_COLLECTOR_INSTANCES_JSON": `[{
		  "instance_id": "collector-vulnintel-nvd-known",
		  "collector_kind": "vulnerability_intelligence",
		  "mode": "continuous",
		  "enabled": true,
		  "bootstrap": false,
		  "claims_enabled": false,
		  "display_name": "Golden NVD known-CVE fixture",
		  "configuration": {"targets": []}
		}]`,
	}
	source, err := metricsTimeSeriesSourceFromEnv(func(k string) string { return env[k] }, nil)
	if err != nil {
		t.Fatalf("metricsTimeSeriesSourceFromEnv() error = %v, want nil", err)
	}
	if source != nil {
		t.Fatalf("metricsTimeSeriesSourceFromEnv() = %#v, want nil without a Prometheus instance", source)
	}
}
