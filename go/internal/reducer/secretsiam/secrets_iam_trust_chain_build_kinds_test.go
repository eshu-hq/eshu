// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package secretsiam

import (
	"reflect"
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	factsidentity "github.com/eshu-hq/eshu/go/internal/facts/identity"
)

// TestSecretsIAMTrustChainBuildFactKindsMatchBuildSwitch probes
// buildSecretsIAMIndex with one envelope per secrets/IAM kind and fails
// when the switch consumes a kind SecretsIAMTrustChainBuildFactKinds does
// not list, or lists a kind the switch ignores (#12614). The probe payload
// carries only the three keys the raw-lane cases read (role_arn,
// principal_fingerprint, target_service_account_email_digest). Every
// secretsiam/v1 schema requires fields outside those three, so every
// typed-lane case fails decode and lands in the quarantined slice whether
// or not it would index anything; each raw-lane case indexes under its key,
// and the coverage case appends. A new raw-lane case that reads some other
// key would index nothing here, so it must add that key to the probe.
// Without this test a new switch case would silently stop loading
// cross-scope facts of its kind, because the expansion loader derives its
// kind list from the exported function.
func TestSecretsIAMTrustChainBuildFactKindsMatchBuildSwitch(t *testing.T) {
	t.Parallel()

	probePayload := map[string]any{
		"role_arn":                            "arn:aws:iam::123456789012:role/probe",
		"principal_fingerprint":               "sha256:probe",
		"target_service_account_email_digest": "sha256:probe",
	}
	var consumed []string
	for _, kind := range factsidentity.SecretsIAMFactKinds() {
		version, _ := factsidentity.SecretsIAMSchemaVersion(kind)
		envelope := facts.Envelope{
			FactID:        "probe-" + kind,
			ScopeID:       "probe-scope",
			GenerationID:  "probe-gen",
			FactKind:      kind,
			SchemaVersion: version,
			Payload:       probePayload,
		}
		index, quarantined, err := buildSecretsIAMIndex([]facts.Envelope{envelope})
		if err != nil {
			// A fatal decode error also proves the switch dispatched on
			// this kind; an ignored kind can never produce one.
			consumed = append(consumed, kind)
			continue
		}
		if len(quarantined) > 0 || secretsIAMIndexEntryCount(index) > 0 {
			consumed = append(consumed, kind)
		}
	}
	slices.Sort(consumed)
	want := SecretsIAMTrustChainBuildFactKinds()
	slices.Sort(want)
	if !slices.Equal(consumed, want) {
		t.Fatalf("build switch consumed kinds = %v, want SecretsIAMTrustChainBuildFactKinds %v", consumed, want)
	}
}

// secretsIAMIndexEntryCount counts entries across every map and slice field
// of the index by reflection, so a field a new switch case adds is counted
// without editing this helper.
func secretsIAMIndexEntryCount(index secretsIAMIndex) int {
	value := reflect.ValueOf(index)
	total := 0
	for i := range value.NumField() {
		switch field := value.Field(i); field.Kind() {
		case reflect.Map, reflect.Slice:
			total += field.Len()
		}
	}
	return total
}
