// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/eshu-hq/eshu/go/internal/buildinfo"
)

const (
	appName = "eshu-mock-saml-idp"

	envListenAddr = "MOCK_SAML_LISTEN_ADDR"
	envEntityID   = "MOCK_SAML_ENTITY_ID"
	envBaseURL    = "MOCK_SAML_BASE_URL"
	envSubject    = "MOCK_SAML_SUBJECT"
	envEmail      = "MOCK_SAML_EMAIL"
	envGroups     = "MOCK_SAML_GROUPS"

	defaultListenAddr = "0.0.0.0:8080"
	defaultSubject    = "member-user-1"
	defaultEmail      = "member.user@example.test"
	defaultGroups     = "member"

	shutdownTimeout = 5 * time.Second
)

func main() {
	if handled, err := buildinfo.PrintVersionFlag(os.Args[1:], os.Stdout, appName); handled {
		if err != nil {
			_, _ = fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}

	logger := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	if err := run(context.Background(), os.Getenv, logger); err != nil {
		logger.Error("mock-saml-idp failed", "error", err)
		os.Exit(1)
	}
}

// run builds the Server from environment configuration and serves it until
// the process receives SIGINT/SIGTERM, then shuts down gracefully. This
// binary intentionally omits the runtime package's OTEL/Postgres wiring: it
// is a synthetic test-only IdP with no database and no telemetry contract of
// its own, matching the "no OTEL registration" precedent set by the
// admin-status CLI (go/cmd/admin-status).
func run(parent context.Context, getenv func(string) string, logger *slog.Logger) error {
	cfg, err := configFromEnv(getenv)
	if err != nil {
		return err
	}
	server, err := NewServer(cfg.server)
	if err != nil {
		return err
	}

	httpServer := &http.Server{
		Addr:              cfg.listenAddr,
		Handler:           server.Mux(),
		ReadHeaderTimeout: 5 * time.Second,
	}

	ctx, stop := signal.NotifyContext(parent, os.Interrupt, syscall.SIGTERM)
	defer stop()

	errCh := make(chan error, 1)
	go func() {
		logger.Info("mock saml idp listening", "addr", cfg.listenAddr, "entityID", cfg.server.EntityID)
		errCh <- httpServer.ListenAndServe()
	}()

	select {
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
		defer cancel()
		return httpServer.Shutdown(shutdownCtx)
	case err := <-errCh:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			return err
		}
		return nil
	}
}

// appConfig is the fully resolved binary configuration.
type appConfig struct {
	listenAddr string
	server     ServerConfig
}

// configFromEnv reads MOCK_SAML_* environment variables into an appConfig.
// MOCK_SAML_ENTITY_ID and MOCK_SAML_BASE_URL have no defaults: the entity ID
// must be the exact string the provider config seals as its expected issuer,
// and the base URL must be the exact URL callers (Eshu's SP, and eventually a
// browser test driver) reach this container at, which depends on the compose
// network the caller runs on.
func configFromEnv(getenv func(string) string) (appConfig, error) {
	entityID := strings.TrimSpace(getenv(envEntityID))
	if entityID == "" {
		return appConfig{}, fmt.Errorf("%s is required", envEntityID)
	}
	baseURL := strings.TrimRight(strings.TrimSpace(getenv(envBaseURL)), "/")
	if baseURL == "" {
		return appConfig{}, fmt.Errorf("%s is required", envBaseURL)
	}
	if parsed, err := url.Parse(baseURL); err != nil || !parsed.IsAbs() {
		return appConfig{}, fmt.Errorf("%s must be an absolute URL: %q", envBaseURL, getenv(envBaseURL))
	}
	listenAddr := defaultString(getenv(envListenAddr), defaultListenAddr)
	subject := defaultString(getenv(envSubject), defaultSubject)
	email := defaultString(getenv(envEmail), defaultEmail)
	groups := splitAndTrim(defaultString(getenv(envGroups), defaultGroups))

	return appConfig{
		listenAddr: listenAddr,
		server: ServerConfig{
			EntityID: entityID,
			BaseURL:  baseURL,
			Identity: IdentityConfig{
				Subject: subject,
				Email:   email,
				Groups:  groups,
			},
		},
	}, nil
}

func defaultString(value, fallback string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return fallback
	}
	return value
}

// splitAndTrim splits a comma-separated env value into trimmed, non-empty
// parts, used for MOCK_SAML_GROUPS.
func splitAndTrim(value string) []string {
	parts := strings.Split(value, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}
