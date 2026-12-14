// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package inventory

import (
	"context"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	factsidentity "github.com/eshu-hq/eshu/go/internal/facts/identity"
)

// TestProjectSkipsTheWriteWhenTheGenerationHasNoVaultRows proves a
// secrets_iam_trust_chain generation that carries no Vault rows (an AWS,
// Kubernetes, or GCP scope, or a Vault scope whose only evidence is a
// coverage warning or a quarantined fact) never reaches the writer, so it
// opens no Postgres transaction and takes no advisory lock. Quarantined facts
// are still counted.
func TestProjectSkipsTheWriteWhenTheGenerationHasNoVaultRows(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		envelopes   []facts.Envelope
		quarantined int
	}{
		"no facts": {},
		"other scope only": {envelopes: []facts.Envelope{
			func() facts.Envelope {
				e := env(factsidentity.VaultAuthRoleFactKind, "g2", 3, map[string]any{"role_join_key": "role-1", "role_name": "app"})
				e.ScopeID = "vault:other"
				return e
			}(),
		}},
		"coverage warning only": {envelopes: []facts.Envelope{
			env(factsidentity.SecretsIAMCoverageWarningFactKind, "g2", 3, map[string]any{
				"provider": "vault", "warning_kind": "permission_denied", "source_state": "partial", "resource_scope": "sys/mounts",
			}),
		}},
		"quarantined fact only": {
			envelopes:   []facts.Envelope{env(factsidentity.VaultAuthRoleFactKind, "g2", 3, map[string]any{"role_name": "app"})},
			quarantined: 1,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			writer := &recordingWriter{}
			got, err := NewProjector(stubLoader{envelopes: tc.envelopes}, writer, nil).ProjectVaultInventory(context.Background(), "vault:a", "g2")
			if err != nil {
				t.Fatalf("ProjectVaultInventory: %v", err)
			}
			if len(writer.writes) != 0 {
				t.Fatalf("writer called %d times with %+v, want no write for a generation with no Vault rows", len(writer.writes), writer.writes)
			}
			if len(got) != tc.quarantined {
				t.Fatalf("quarantined = %d, want %d", len(got), tc.quarantined)
			}
		})
	}
}
