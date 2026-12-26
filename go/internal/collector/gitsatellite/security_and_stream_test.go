// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package gitsatellite

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestStreamRepositoryCancelsFloodingSatelliteOnRejectedFact(t *testing.T) {
	t.Parallel()

	for _, mode := range []string{"flood-after-bad-fact", "flood-after-good-then-bad-fact"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()

			client := Client{BinaryPath: buildStubSatellite(t, mode)}
			done := make(chan error, 1)
			start := time.Now()
			go func() {
				gen, err := client.StreamRepository(context.Background(), sampleRequest())
				if err != nil {
					done <- err
					return
				}
				for range gen.Facts {
				}
				done <- gen.FactStreamErr()
			}()

			select {
			case err := <-done:
				if err == nil {
					t.Fatalf("mode %s: expected validation error from flooding satellite, got nil", mode)
				}
				if elapsed := time.Since(start); elapsed >= 3*time.Second {
					t.Fatalf("mode %s: took %s, want < 3s", mode, elapsed)
				}
			case <-time.After(3 * time.Second):
				t.Fatalf("mode %s: StreamRepository hung past 3s on flooding satellite", mode)
			}
		})
	}
}

func TestStreamRepositoryDoesNotInvokeOnTerminalOnFailure(t *testing.T) {
	t.Parallel()

	for _, mode := range []string{"retryable", "terminal"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()

			var called atomic.Bool
			req := sampleRequest()
			req.OnTerminal = func(TerminalMetadata) {
				called.Store(true)
			}
			client := Client{BinaryPath: buildStubSatellite(t, mode)}
			_, err := client.StreamRepository(context.Background(), req)
			if err == nil {
				t.Fatalf("StreamRepository(%s) error = nil, want failure", mode)
			}
			if called.Load() {
				t.Fatalf("OnTerminal was invoked for failed state %q, want never called on failure", mode)
			}
		})
	}
}

func TestChildProcessEnvironmentAllowlistExcludesParentSecrets(t *testing.T) {
	t.Setenv("ESHU_GIT_TOKEN", "secret-git-token-canary")
	t.Setenv("GITHUB_TOKEN", "ghp_github_token_canary")
	t.Setenv("GITLAB_TOKEN", "glpat-gitlab-token-canary")
	t.Setenv("ESHU_GITHUB_APP_PRIVATE_KEY", "-----BEGIN-CANARY-----")
	t.Setenv("ESHU_POSTGRES_DSN", "postgres://user:pass@host/db")
	t.Setenv("ESHU_NEO4J_PASSWORD", "neo4j-secret-canary")
	t.Setenv("DATABASE_URL", "postgres://dbuser:dbpass@host/db")
	t.Setenv("ESHU_LOG_LEVEL", "debug")
	t.Setenv("TZ", "UTC")

	client := Client{BinaryPath: buildStubSatellite(t, "env-audit")}

	info, err := client.VerifyReadiness(context.Background())
	if err != nil {
		t.Fatalf("VerifyReadiness(env-audit) error = %v", err)
	}
	if info.Version != "env-ok:debug:UTC" {
		t.Fatalf("VerifyReadiness env forwarding = %q, want %q", info.Version, "env-ok:debug:UTC")
	}

	gen, err := client.StreamRepository(context.Background(), sampleRequest())
	if err != nil {
		t.Fatalf("StreamRepository(env-audit) error = %v", err)
	}
	var sawLogLevel, sawTZ string
	for env := range gen.Facts {
		sawLogLevel, _ = env.Payload["saw_log_level"].(string)
		sawTZ, _ = env.Payload["saw_tz"].(string)
	}
	if err := gen.FactStreamErr(); err != nil {
		t.Fatalf("FactStreamErr(env-audit) = %v", err)
	}
	if sawLogLevel != "debug" || sawTZ != "UTC" {
		t.Fatalf("collect env forwarding = (log_level=%q, tz=%q), want (debug, UTC)", sawLogLevel, sawTZ)
	}
}

func TestStderrRedactsURLUserinfoAndTokensInErrors(t *testing.T) {
	t.Parallel()

	client := Client{BinaryPath: buildStubSatellite(t, "stderr-secret-fail")}

	_, readyErr := client.VerifyReadiness(context.Background())
	if readyErr == nil {
		t.Fatal("VerifyReadiness(stderr-secret-fail) error = nil, want error")
	}
	assertNoSecretsInError(t, "VerifyReadiness", readyErr)

	gen, streamErr := client.StreamRepository(context.Background(), sampleRequest())
	if streamErr == nil {
		for range gen.Facts {
		}
		streamErr = gen.FactStreamErr()
	}
	if streamErr == nil {
		t.Fatal("StreamRepository(stderr-secret-fail) error = nil, want error")
	}
	assertNoSecretsInError(t, "StreamRepository", streamErr)
}

func assertNoSecretsInError(t *testing.T, label string, err error) {
	t.Helper()
	msg := err.Error()
	for _, secret := range []string{
		"ghp_SuperSecretToken987654",
		"x-access-token:",
		"eyJsecretToken",
		"glpat-GitLabSecret123",
		"my_db_pass",
	} {
		if strings.Contains(msg, secret) {
			t.Errorf("%s error leaked secret %q in: %s", label, secret, msg)
		}
	}
}

func TestFactStreamErrConcurrentReadsAreRaceFree(t *testing.T) {
	t.Parallel()

	client := Client{BinaryPath: buildStubSatellite(t, "ok")}
	gen, err := client.StreamRepository(context.Background(), sampleRequest())
	if err != nil {
		t.Fatalf("StreamRepository(ok) error = %v", err)
	}

	var wg sync.WaitGroup
	stop := make(chan struct{})
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				_ = gen.FactStreamErr()
				select {
				case <-stop:
					return
				default:
				}
			}
		}()
	}

	for range gen.Facts {
	}
	close(stop)
	wg.Wait()

	if err := gen.FactStreamErr(); err != nil {
		t.Fatalf("FactStreamErr() = %v, want nil", err)
	}
}

func TestStreamRepositoryParsesPreparseDropReason(t *testing.T) {
	t.Parallel()

	var gotMeta TerminalMetadata
	req := sampleRequest()
	req.OnTerminal = func(meta TerminalMetadata) {
		gotMeta = meta
	}
	client := Client{BinaryPath: buildStubSatellite(t, "preparse-drop-reason")}
	gen, err := client.StreamRepository(context.Background(), req)
	if err != nil {
		t.Fatalf("StreamRepository(preparse-drop-reason) error = %v", err)
	}
	for range gen.Facts {
	}
	if err := gen.FactStreamErr(); err != nil {
		t.Fatalf("FactStreamErr() = %v, want nil", err)
	}
	if gotMeta.PreparseDropReason != "content_read_failed" {
		t.Fatalf("PreparseDropReason = %q, want %q", gotMeta.PreparseDropReason, "content_read_failed")
	}
}

func TestAllowedChildEnvFiltersNonSecretTuningAndRejectsSecrets(t *testing.T) {
	t.Parallel()

	got := allowedChildEnv([]string{
		"PATH=/usr/bin",
		"LC_ALL=C.UTF-8",
		"OTEL_EXPORTER_OTLP_ENDPOINT=http://localhost:4318",
		"SCIP_TIMEOUT=30s",
		"GOPROXY=off",
		"ESHU_COLLECTOR_GIT_SATELLITE_MAX_WORKERS=4",
		"ESHU_COLLECTOR_GIT_SATELLITE_TOKEN=nope",
		"ESHU_GIT_TOKEN=nope",
		"GITHUB_TOKEN=nope",
		"GITLAB_TOKEN=nope",
		"ESHU_GITHUB_APP_ID=123",
		"ESHU_POSTGRES_PASSWORD=nope",
		"ESHU_NEO4J_URI=bolt://nope",
		"DATABASE_URL=postgres://nope",
		"AWS_SECRET_ACCESS_KEY=nope",
	})
	allowed := make(map[string]bool, len(got))
	for _, entry := range got {
		k, _, _ := strings.Cut(entry, "=")
		allowed[k] = true
	}
	for _, want := range []string{"PATH", "LC_ALL", "OTEL_EXPORTER_OTLP_ENDPOINT", "SCIP_TIMEOUT", "GOPROXY", "ESHU_COLLECTOR_GIT_SATELLITE_MAX_WORKERS"} {
		if !allowed[want] {
			t.Errorf("expected %q to be forwarded in child env, got %v", want, got)
		}
	}
	for _, deny := range []string{"ESHU_COLLECTOR_GIT_SATELLITE_TOKEN", "ESHU_GIT_TOKEN", "GITHUB_TOKEN", "GITLAB_TOKEN", "ESHU_GITHUB_APP_ID", "ESHU_POSTGRES_PASSWORD", "ESHU_NEO4J_URI", "DATABASE_URL", "AWS_SECRET_ACCESS_KEY"} {
		if allowed[deny] {
			t.Errorf("secret/non-allowlisted var %q leaked into child env: %v", deny, got)
		}
	}
}
