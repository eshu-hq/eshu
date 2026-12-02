// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package githublogin

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/testutil/logging"
)

// failingStateStore fails CreateState with a sentinel that must never be
// logged verbatim (it stands in for secret-bearing store errors).
type failingStateStore struct{ err error }

// CreateState always returns the configured error.
func (s failingStateStore) CreateState(_ context.Context, _ StateRecord) error { return s.err }

// ConsumeState is unused on the start path.
func (s failingStateStore) ConsumeState(_ context.Context, _ string, _ time.Time) (StateRecord, bool, error) {
	return StateRecord{}, false, s.err
}

// failingDBProviderResolver fails DB provider resolution.
type failingDBProviderResolver struct{ err error }

// ResolveProvider always returns the configured error.
func (r failingDBProviderResolver) ResolveProvider(_ context.Context, _, _, _ string) (ProviderConfig, bool, error) {
	return ProviderConfig{}, false, r.err
}

// captureSlogDefault captures the slog default logger's output for the
// test duration via the sanctioned testutil/logging helper (raw global
// sink swaps in tests are banned by TestNoRawGlobalLogSinkSwapsInTests).
// Callers must not run in parallel.
func captureSlogDefault(t *testing.T) *logging.Buffer {
	t.Helper()
	return logging.CaptureSlogDefault(t, func(w io.Writer) slog.Handler {
		return slog.NewTextHandler(w, nil)
	})
}

// TestStartGitHubLoginPersistStateFailureLogsBranch proves the persist-state
// failure keeps a redacted branch signal in logs while the caller still sees
// only ErrGitHubLoginUnavailable and no secret material is logged.
func TestStartGitHubLoginPersistStateFailureLogsBranch(t *testing.T) {
	buf := captureSlogDefault(t)
	secretSentinel := "SECRET-SENTINEL-DO-NOT-LOG"
	store := failingStateStore{err: errors.New(secretSentinel)}
	service := NewService(Config{
		DefaultProviderID: "github-dev",
		Providers:         []ProviderConfig{testProvider()},
	}, store, StaticGrantResolver{}, fakeConnectorFactory(Identity{}),
		WithSecretGenerator(sequenceSecrets("state-secret")))

	_, err := service.StartGitHubLogin(context.Background(), StartRequest{
		ProviderConfigID: "github-dev", TenantID: "tenant_a", WorkspaceID: "workspace_a",
	})
	if !errors.Is(err, ErrGitHubLoginUnavailable) {
		t.Fatalf("StartGitHubLogin() error = %v, want ErrGitHubLoginUnavailable", err)
	}
	if strings.Contains(err.Error(), secretSentinel) {
		t.Fatalf("returned error leaked store detail: %v", err)
	}
	logged := buf.String()
	if !strings.Contains(logged, "branch=persist_state") {
		t.Fatalf("log = %q, want branch=persist_state", logged)
	}
	if strings.Contains(logged, secretSentinel) {
		t.Fatalf("log leaked store detail: %q", logged)
	}
}

// TestStartGitHubLoginResolveDBProviderFailureLogsBranch proves the
// resolve-db-provider failure keeps a redacted branch signal.
func TestStartGitHubLoginResolveDBProviderFailureLogsBranch(t *testing.T) {
	buf := captureSlogDefault(t)
	secretSentinel := "SECRET-SENTINEL-DO-NOT-LOG"
	service := NewService(Config{}, &fakeStateStore{}, StaticGrantResolver{}, fakeConnectorFactory(Identity{}),
		WithDBProviderResolver(failingDBProviderResolver{err: errors.New(secretSentinel)}),
		WithSecretGenerator(sequenceSecrets("state-secret")))

	_, err := service.StartGitHubLogin(context.Background(), StartRequest{
		ProviderConfigID: "db-github", TenantID: "tenant_a", WorkspaceID: "workspace_a",
	})
	if !errors.Is(err, ErrGitHubLoginUnavailable) {
		t.Fatalf("StartGitHubLogin() error = %v, want ErrGitHubLoginUnavailable", err)
	}
	logged := buf.String()
	if !strings.Contains(logged, "branch=resolve_db_provider") {
		t.Fatalf("log = %q, want branch=resolve_db_provider", logged)
	}
	if strings.Contains(logged, secretSentinel) || strings.Contains(err.Error(), secretSentinel) {
		t.Fatalf("leaked resolver detail: log=%q err=%v", logged, err)
	}
}

// TestStartGitHubLoginConnectProviderFailureLogsBranch proves the
// connect-provider failure keeps a redacted branch signal.
func TestStartGitHubLoginConnectProviderFailureLogsBranch(t *testing.T) {
	buf := captureSlogDefault(t)
	secretSentinel := "SECRET-SENTINEL-DO-NOT-LOG"
	factory := func(context.Context, ProviderConfig) (Connector, error) {
		return nil, errors.New(secretSentinel)
	}
	service := NewService(Config{
		DefaultProviderID: "github-dev",
		Providers:         []ProviderConfig{testProvider()},
	}, &fakeStateStore{}, StaticGrantResolver{}, factory,
		WithSecretGenerator(sequenceSecrets("state-secret")))

	_, err := service.StartGitHubLogin(context.Background(), StartRequest{
		ProviderConfigID: "github-dev", TenantID: "tenant_a", WorkspaceID: "workspace_a",
	})
	if !errors.Is(err, ErrGitHubLoginUnavailable) {
		t.Fatalf("StartGitHubLogin() error = %v, want ErrGitHubLoginUnavailable", err)
	}
	logged := buf.String()
	if !strings.Contains(logged, "branch=connect_provider") {
		t.Fatalf("log = %q, want branch=connect_provider", logged)
	}
	if strings.Contains(logged, secretSentinel) || strings.Contains(err.Error(), secretSentinel) {
		t.Fatalf("leaked connector detail: log=%q err=%v", logged, err)
	}
}
