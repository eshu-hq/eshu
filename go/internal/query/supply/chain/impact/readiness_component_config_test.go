// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

import (
	"strings"
	"testing"
)

// TestReadinessVulnerabilityInstanceConfigUnwrapsV1ComponentConfig pins the
// #13144 SQL contract on both ListReadinessQuery and listCurrentReadinessQuery:
//   - eshu.component.instance.v1 vulnerability_intelligence instances unwrap
//     component_config at every target/derivation/rolling-window config read;
//   - invalid_vulnerability_source_targets fails closed when a v1 instance has
//     a present, non-null, non-object component_config;
//   - no bare instance.configuration-> or JSONB_PATH_EXISTS(instance.configuration
//     reads remain in the configured/derived target CTEs;
//   - collector_kind = 'vulnerability_intelligence' is the canonical
//     discriminant (no component_id literal is pinned in SQL).
func TestReadinessVulnerabilityInstanceConfigUnwrapsV1ComponentConfig(t *testing.T) {
	t.Parallel()

	invalid, configured := readinessTargetsSections(t)
	derivedStart := strings.Index(ListReadinessQuery, "derived_vulnerability_source_config AS (")
	derivedEnd := strings.Index(ListReadinessQuery, "derived_request_keys AS (")
	if derivedStart < 0 || derivedEnd <= derivedStart {
		t.Fatalf("derived_vulnerability_source_config CTE bounds not found (%d, %d)", derivedStart, derivedEnd)
	}
	derived := ListReadinessQuery[derivedStart:derivedEnd]

	sections := map[string]string{
		"invalid_vulnerability_source_targets":    invalid,
		"configured_vulnerability_source_targets": configured,
		"derived_vulnerability_source_config":     derived,
	}

	for name, sqlText := range sections {
		if !strings.Contains(sqlText, "'eshu.component.instance.v1'") {
			t.Errorf("%s does not unwrap schema_version 'eshu.component.instance.v1'", name)
		}
		if !strings.Contains(sqlText, "instance.configuration->'component_config'") {
			t.Errorf("%s does not read instance.configuration->'component_config'", name)
		}
		if strings.Contains(sqlText, "component_id") {
			t.Errorf("%s must not pin component_id; collector_kind is the canonical discriminant", name)
		}
		for _, forbidden := range []string{
			"instance.configuration->'targets'",
			"instance.configuration->'derive_nvd_rolling_windows'",
			"instance.configuration->'derive_from_owned_packages'",
			"instance.configuration->'derive_from_installed_evidence'",
			"JSONB_PATH_EXISTS(instance.configuration,",
		} {
			if strings.Contains(sqlText, forbidden) {
				t.Errorf("%s still reads bare %s instead of the v1 unwrapped config expression", name, forbidden)
			}
		}
	}

	// Verify invalid_vulnerability_source_targets checks both the v1
	// component_config envelope guard and runs both JSONB_PATH_EXISTS checks on
	// the unwrapped expression.
	if !strings.Contains(invalid, "COALESCE(JSONB_TYPEOF(instance.configuration->'component_config'), 'null') NOT IN ('object', 'null')") {
		t.Errorf("invalid_vulnerability_source_targets missing non-object component_config fail-closed guard")
	}
	if got := strings.Count(invalid, "JSONB_PATH_EXISTS("); got != 2 {
		t.Errorf("invalid_vulnerability_source_targets JSONB_PATH_EXISTS count = %d, want 2", got)
	}

	// Verify listCurrentReadinessQuery carries the same unwrapped target CTEs.
	for _, needle := range []string{
		"'eshu.component.instance.v1'",
		"COALESCE(JSONB_TYPEOF(instance.configuration->'component_config'), 'null') NOT IN ('object', 'null')",
	} {
		if !strings.Contains(listCurrentReadinessQuery, needle) {
			t.Errorf("listCurrentReadinessQuery missing %q", needle)
		}
	}
}
