// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coordinator

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

// canonicalLoadEnv returns a coordinator environment with one enabled,
// claims-enabled instance of kind whose configuration is the given JSON text.
func canonicalLoadEnv(kind, configuration string) func(string) string {
	instances := fmt.Sprintf(`[{"instance_id":"canon-1","collector_kind":%q,`+
		`"mode":"scheduled","enabled":true,"claims_enabled":true,"configuration":%s}]`,
		kind, configuration)
	values := map[string]string{
		"ESHU_WORKFLOW_COORDINATOR_DEPLOYMENT_MODE": "active",
		"ESHU_WORKFLOW_COORDINATOR_CLAIMS_ENABLED":  "true",
		"ESHU_COLLECTOR_INSTANCES_JSON":             instances,
	}
	return func(key string) string { return values[key] }
}

// TestLoadConfigCanonicalDuplicateKeyMatchesDeduplicatedDocument pins #11722:
// startup claim validation must judge the same document the scheduler reads
// back from jsonb, where the last duplicate key wins. A gcp instance whose
// configuration repeats schema_version is therefore an activation document
// only if the deduplicated document is one, and startup must report the same
// error as the hand-deduplicated configuration.
func TestLoadConfigCanonicalDuplicateKeyMatchesDeduplicatedDocument(t *testing.T) {
	t.Parallel()

	_, dedupErr := LoadConfig(canonicalLoadEnv("gcp", `{"schema_version":"x"}`))
	if dedupErr == nil {
		t.Fatal("LoadConfig() with the deduplicated gcp configuration = nil, want a claim scheduler error")
	}
	_, dupErr := LoadConfig(canonicalLoadEnv("gcp", `{"schema_version":7,"schema_version":"x"}`))
	if dupErr == nil {
		t.Fatal("LoadConfig() with duplicate schema_version = nil, want the deduplicated document's error")
	}
	if got, want := dupErr.Error(), dedupErr.Error(); got != want {
		t.Fatalf("LoadConfig() duplicate error = %q, want %q", got, want)
	}
}

// TestLoadConfigCanonicalizesCollectorInstanceConfiguration pins that the
// loaded configuration is the jsonb-canonical document.
func TestLoadConfigCanonicalizesCollectorInstanceConfiguration(t *testing.T) {
	t.Parallel()

	cfg, err := LoadConfig(canonicalLoadEnv("scorecard", `{"b":1, "a":2,"a":3}`))
	if err != nil {
		t.Fatalf("LoadConfig() error = %v, want nil", err)
	}
	if got, want := cfg.CollectorInstances[0].Configuration, `{"a":3,"b":1}`; got != want {
		t.Fatalf("configuration = %s, want %s", got, want)
	}
	if !json.Valid([]byte(cfg.CollectorInstances[0].Configuration)) {
		t.Fatalf("configuration = %s, want valid JSON", cfg.CollectorInstances[0].Configuration)
	}
	if strings.Contains(cfg.CollectorInstances[0].Configuration, " ") {
		t.Fatalf("configuration = %s, want compact output", cfg.CollectorInstances[0].Configuration)
	}
}
