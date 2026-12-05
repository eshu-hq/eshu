// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"strings"
	"testing"
)

// TestNewCoreMetricsSourceDelegatesToMetricsEnv verifies core-api's metrics
// source wiring delegates cleanly to internal/query/metrics/env: unconfigured
// env fails closed with (nil, nil), valid config returns a source, and
// invalid env fails with an error.
func TestNewCoreMetricsSourceDelegatesToMetricsEnv(t *testing.T) {
	t.Parallel()
	t.Run("unconfigured returns nil source without error", func(t *testing.T) {
		t.Parallel()
		source, err := newCoreMetricsSource(func(string) string { return "" })
		if err != nil {
			t.Fatalf("newCoreMetricsSource() error = %v, want nil", err)
		}
		if source != nil {
			t.Fatalf("newCoreMetricsSource() = %#v, want nil", source)
		}
	})
	t.Run("single enabled mimir target returns configured source", func(t *testing.T) {
		t.Parallel()
		env := map[string]string{
			"ESHU_COLLECTOR_INSTANCES_JSON": `[{
				"instance_id": "mimir-1",
				"collector_kind": "prometheus_mimir",
				"mode": "continuous",
				"enabled": true,
				"configuration": {"targets": [{
					"provider": "mimir",
					"base_url": "http://127.0.0.1:8080/",
					"path_prefix": "api/v1",
					"token_env": "P_TOKEN",
					"enabled": true
				}]}
			}]`,
			"P_TOKEN": "secret",
		}
		source, err := newCoreMetricsSource(func(k string) string { return env[k] })
		if err != nil {
			t.Fatalf("newCoreMetricsSource() error = %v, want nil", err)
		}
		if source == nil {
			t.Fatal("newCoreMetricsSource() = nil, want configured source")
		}
	})
	t.Run("ambiguous instances fail closed", func(t *testing.T) {
		t.Parallel()
		env := map[string]string{
			"ESHU_COLLECTOR_INSTANCES_JSON": `[
				{"instance_id": "mimir-1", "collector_kind": "prometheus_mimir", "mode": "continuous", "enabled": true, "configuration": {"targets": []}},
				{"instance_id": "mimir-2", "collector_kind": "prometheus_mimir", "mode": "continuous", "enabled": true, "configuration": {"targets": []}}
			]`,
		}
		_, err := newCoreMetricsSource(func(k string) string { return env[k] })
		if err == nil || !strings.Contains(err.Error(), "multiple") {
			t.Fatalf("newCoreMetricsSource() error = %v, want ambiguity error", err)
		}
	})
}
