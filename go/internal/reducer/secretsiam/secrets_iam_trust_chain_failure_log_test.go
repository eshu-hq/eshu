// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package secretsiam

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/contract/clock"
	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
	"github.com/eshu-hq/eshu/go/internal/testutil/logging"
)

var (
	errFailureLogVaultInventory = errors.New("failure log vault inventory failed")
	errFailureLogFollowUp       = errors.New("failure log follow-up failed")
)

// clockAdvancingVaultProjector advances the handler clock by advance, then
// returns err, so the vault_inventory phase has a known duration.
type clockAdvancingVaultProjector struct {
	clock   *clock.Simulated
	advance time.Duration
	err     error
}

func (p clockAdvancingVaultProjector) ProjectVaultInventory(context.Context, string, string) ([]factdecode.QuarantinedFact, error) {
	p.clock.Advance(p.advance)
	return nil, p.err
}

type failingFollowUp struct{ err error }

func (f failingFollowUp) EnqueueGraphProjectionFollowUp(context.Context, string, string, string) error {
	return f.err
}

// TestSecretsIAMTrustChainHandlerFailureLogCarriesVaultInventoryDuration
// proves a failure in the vault_inventory phase, or in the follow_up phase
// after it, logs the measured vault_inventory_seconds, so an operator sees
// the Vault projection's share of the handler bound. It captures the slog
// default, so it must not run in parallel.
func TestSecretsIAMTrustChainHandlerFailureLogCarriesVaultInventoryDuration(t *testing.T) {
	cases := map[string]struct {
		vaultErr  error
		followErr error
		want      error
		phase     string
	}{
		"vault_inventory": {vaultErr: errFailureLogVaultInventory, want: errFailureLogVaultInventory, phase: "vault_inventory"},
		"follow_up":       {followErr: errFailureLogFollowUp, want: errFailureLogFollowUp, phase: "follow_up"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			buf := logging.CaptureSlogDefault(t, func(w io.Writer) slog.Handler {
				return slog.NewJSONHandler(w, &slog.HandlerOptions{Level: slog.LevelDebug})
			})
			simClock := clock.NewSimulated(time.Unix(1_700_000_000, 0).UTC())
			handler := vaultInventoryTestHandler(
				clockAdvancingVaultProjector{clock: simClock, advance: 7 * time.Second, err: tc.vaultErr},
				failingFollowUp{err: tc.followErr},
			)
			handler.Clock = simClock
			if _, err := handler.Handle(context.Background(), vaultInventoryIntent()); !errors.Is(err, tc.want) {
				t.Fatalf("Handle() error = %v, want wrapped %v", err, tc.want)
			}
			out := buf.String()
			for _, want := range []string{
				"secrets/IAM trust-chain failed",
				`"failed_phase":"` + tc.phase + `"`,
				`"vault_inventory_seconds":7`,
			} {
				if !strings.Contains(out, want) {
					t.Fatalf("failure log missing %q:\n%s", want, out)
				}
			}
		})
	}
}
