// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package secretsiam

import (
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	factsidentity "github.com/eshu-hq/eshu/go/internal/facts/identity"
)

// TestSecretsIAMTrustChainBuildFactKindsMatchBuildSwitch probes
// buildSecretsIAMIndex with one envelope per secrets/IAM kind and fails
// when the switch consumes a kind SecretsIAMTrustChainBuildFactKinds does
// not list, or lists a kind the switch ignores (#12614). The probe payload
// carries only the raw-lane join fields, so every typed-lane kind fails
// decode as input_invalid and lands in the quarantined slice, every
// raw-lane kind indexes under its join field, and the coverage kind is
// appended: consumption is observable for all three lanes. Without this,
// a new switch case would silently stop loading cross-scope facts of its
// kind, because the expansion loader derives its kind list from the
// exported function.
func TestSecretsIAMTrustChainBuildFactKindsMatchBuildSwitch(t *testing.T) {
	t.Parallel()

	probePayload := map[string]any{
		"role_arn":                                  "arn:aws:iam::123456789012:role/probe",
		"principal_fingerprint":                     "sha256:probe",
		"target_service_account_email_digest":       "sha256:probe",
		"gcp_service_account_email_digest":          "sha256:probe",
		"target_principal_fingerprint":              "sha256:probe",
		"service_account_join_key":                  "sha256:probe",
		"policy_join_key":                           "sha256:probe",
		"kv_path_fingerprint":                       "sha256:probe",
		"web_identity_subject_fingerprint":          "sha256:probe",
		"gcp_workload_identity_subject_fingerprint": "sha256:probe",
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

func secretsIAMIndexEntryCount(index secretsIAMIndex) int {
	total := len(index.vaultAuthRoles) + len(index.coverage)
	for _, entries := range []int{
		len(index.serviceAccounts), len(index.workloads), len(index.irsa),
		len(index.vaultRoles), len(index.iamPrincipals), len(index.iamTrusts),
		len(index.vaultPolicies), len(index.vaultKV), len(index.gcpPrincipals),
		len(index.gcpTrusts), len(index.gcpK8sBindings), len(index.gcpPermissions),
	} {
		total += entries
	}
	return total
}
