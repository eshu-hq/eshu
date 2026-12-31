// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package graph

import (
	"context"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/liveness"
)

// TestHandlesRouteEndpointPresenceGateEnabledDefaultsOn verifies the
// handles_route endpoint-presence gate (#2809) is wired by default — so
// Function-[:HANDLES_ROUTE]->Endpoint edges are gated on their target endpoint
// committing in every reducer deployment, not only when secrets-IAM graph
// projection is enabled — and that it can be explicitly disabled.
func TestHandlesRouteEndpointPresenceGateEnabledDefaultsOn(t *testing.T) {
	cases := []struct {
		name string
		env  map[string]string
		want bool
	}{
		{name: "unset defaults on", env: map[string]string{}, want: true},
		{name: "explicit true", env: map[string]string{handlesRouteEndpointPresenceGateEnabledEnv: "true"}, want: true},
		{name: "explicit false disables", env: map[string]string{handlesRouteEndpointPresenceGateEnabledEnv: "false"}, want: false},
		{name: "explicit 0 disables", env: map[string]string{handlesRouteEndpointPresenceGateEnabledEnv: "0"}, want: false},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			getenv := func(k string) string { return tc.env[k] }
			if got := handlesRouteEndpointPresenceGateEnabled(getenv); got != tc.want {
				t.Fatalf("handlesRouteEndpointPresenceGateEnabled() = %v, want %v", got, tc.want)
			}
		})
	}
}

// TestEndpointPresenceWiringNilWhenDisabled confirms a disabled gate yields the
// nil writer/lookup pair that keeps every materializer and gate byte-identical.
func TestEndpointPresenceWiringNilWhenDisabled(t *testing.T) {
	writer, lookup := endpointPresenceWiring(false, nil)
	if writer != nil || lookup != nil {
		t.Fatalf("endpointPresenceWiring(false) = (%v, %v), want (nil, nil)", writer, lookup)
	}
}

// TestEndpointPresenceWiringUsesLivenessStore confirms an enabled gate wires
// the leaf liveness endpoint-presence store as both writer and lookup.
func TestEndpointPresenceWiringUsesLivenessStore(t *testing.T) {
	t.Parallel()

	writer, lookup := endpointPresenceWiring(true, &fake.ExecQueryer{})
	if _, ok := writer.(*liveness.GraphEndpointPresenceStore); !ok {
		t.Fatalf("endpointPresenceWiring(true) writer type = %T, want *liveness.GraphEndpointPresenceStore", writer)
	}
	if _, ok := lookup.(*liveness.GraphEndpointPresenceStore); !ok {
		t.Fatalf("endpointPresenceWiring(true) lookup type = %T, want *liveness.GraphEndpointPresenceStore", lookup)
	}
}

// TestNewEndpointPresenceWiringsGatesIndependently proves the two presence
// concerns never couple (#2809 review): the secrets/IAM uid pair (#1380) is
// driven solely by the secrets/IAM enable flag, and the handles_route
// (repo_id, path) pair solely by its own kill switch. Each combination must
// leave the other pair untouched.
func TestNewEndpointPresenceWiringsGatesIndependently(t *testing.T) {
	cases := []struct {
		name              string
		secretsIAMEnabled bool
		handlesRouteEnv   map[string]string
		wantSecretsIAM    bool
		wantHandlesRoute  bool
	}{
		{
			name:              "default: secrets/IAM off, handles_route on",
			secretsIAMEnabled: false,
			handlesRouteEnv:   map[string]string{},
			wantSecretsIAM:    false,
			wantHandlesRoute:  true,
		},
		{
			name:              "secrets/IAM on does not depend on handles_route",
			secretsIAMEnabled: true,
			handlesRouteEnv:   map[string]string{handlesRouteEndpointPresenceGateEnabledEnv: "false"},
			wantSecretsIAM:    true,
			wantHandlesRoute:  false,
		},
		{
			name:              "handles_route kill switch leaves secrets/IAM off",
			secretsIAMEnabled: false,
			handlesRouteEnv:   map[string]string{handlesRouteEndpointPresenceGateEnabledEnv: "false"},
			wantSecretsIAM:    false,
			wantHandlesRoute:  false,
		},
		{
			name:              "both enabled",
			secretsIAMEnabled: true,
			handlesRouteEnv:   map[string]string{},
			wantSecretsIAM:    true,
			wantHandlesRoute:  true,
		},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			getenv := func(k string) string { return tc.handlesRouteEnv[k] }
			wirings := NewEndpointPresenceWirings(getenv, tc.secretsIAMEnabled, nil)

			gotSecretsIAM := wirings.SecretsIAMWriter != nil && wirings.SecretsIAMLookup != nil
			if gotSecretsIAM != tc.wantSecretsIAM {
				t.Fatalf("secrets/IAM pair wired = %v, want %v", gotSecretsIAM, tc.wantSecretsIAM)
			}
			gotHandlesRoute := wirings.HandlesRouteWriter != nil && wirings.HandlesRouteLookup != nil
			if gotHandlesRoute != tc.wantHandlesRoute {
				t.Fatalf("handles_route pair wired = %v, want %v", gotHandlesRoute, tc.wantHandlesRoute)
			}
		})
	}
}

// TestSeedProjectedSourceLedgersReturnsValueFlowStore verifies startup ledger
// seeding uses code/valueflow's backfill state and projected-source stores.
func TestSeedProjectedSourceLedgersReturnsValueFlowStore(t *testing.T) {
	t.Parallel()

	database := &fake.ExecQueryer{
		Routes: []fake.Route{
			func(_ string, _ []any) (*fake.Rows, bool) {
				return &fake.Rows{Data: [][]any{{true}}}, true
			},
		},
	}
	store, err := SeedProjectedSourceLedgers(t.Context(), database, stubCypherReader{})
	if err != nil {
		t.Fatalf("SeedProjectedSourceLedgers() error = %v, want nil", err)
	}
	if err := store.PruneForScopes(context.Background(), "reducer/example-source", []string{"scope-1"}); err != nil {
		t.Fatalf("store.PruneForScopes() error = %v, want nil", err)
	}
	if len(database.Queries) == 0 {
		t.Fatal("SeedProjectedSourceLedgers() issued no backfill state checks, want at least one")
	}
}
