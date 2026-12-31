// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package handlers

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"testing"

	factstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/store"

	"github.com/eshu-hq/eshu/go/internal/app/reducer/graph"
	"github.com/eshu-hq/eshu/go/internal/reducer"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
)

// envFunc builds a getenv closure backed by a fixed map.
func envFunc(values map[string]string) func(string) string {
	return func(key string) string { return values[key] }
}

// TestSecretsIAMGraphProjectionWriterDefaultsOff proves an unset flag keeps the
// writer nil, which keeps DomainSecretsIAMGraphProjection unregistered. This is
// the ADR #1314 §14 default: live graph writes never start without an explicit
// opt-in.
func TestSecretsIAMGraphProjectionWriterDefaultsOff(t *testing.T) {
	t.Parallel()

	writer, err := SecretsIAMGraphProjectionWriter(envFunc(nil), nil, 100, nil)
	if err != nil {
		t.Fatalf("writer error = %v, want nil", err)
	}
	if writer != nil {
		t.Fatalf("writer = %v, want nil when flag is unset", writer)
	}
}

// TestSecretsIAMGraphProjectionWriterEnabled proves a truthy flag constructs a
// live writer so the additive registry gate registers the projection domain.
func TestSecretsIAMGraphProjectionWriterEnabled(t *testing.T) {
	t.Parallel()

	getenv := envFunc(map[string]string{secretsIAMGraphProjectionEnabledEnv: "true"})
	writer, err := SecretsIAMGraphProjectionWriter(getenv, nil, 100, nil)
	if err != nil {
		t.Fatalf("writer error = %v, want nil", err)
	}
	if writer == nil {
		t.Fatal("writer = nil, want a live writer when flag is enabled")
	}
}

// TestSecretsIAMGraphProjectionWriterMalformed proves a non-boolean value is a
// hard error, never a silent default, so a typo cannot read as either state.
func TestSecretsIAMGraphProjectionWriterMalformed(t *testing.T) {
	t.Parallel()

	getenv := envFunc(map[string]string{secretsIAMGraphProjectionEnabledEnv: "yes-please"})
	if _, err := SecretsIAMGraphProjectionWriter(getenv, nil, 100, nil); err == nil {
		t.Fatal("writer error = nil, want non-nil for malformed flag value")
	}
}

// TestSecretsIAMGraphProjectionWriterLogsDisabledStartup proves that when the
// opt-in flag is off and a logger is provided, startup emits an explicit INFO
// log naming the env var, domain, and enabled=false.
func TestSecretsIAMGraphProjectionWriterLogsDisabledStartup(t *testing.T) {
	t.Parallel()

	var buf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))

	writer, err := SecretsIAMGraphProjectionWriter(envFunc(nil), nil, 100, logger)
	if err != nil {
		t.Fatalf("writer error = %v, want nil", err)
	}
	if writer != nil {
		t.Fatalf("writer = %v, want nil when flag is unset", writer)
	}

	var entry map[string]any
	if err := json.Unmarshal(buf.Bytes(), &entry); err != nil {
		t.Fatalf("unmarshal startup log %q: %v", buf.String(), err)
	}
	if got, want := entry["level"], "INFO"; got != want {
		t.Fatalf("level = %v, want %q", got, want)
	}
	if got, want := entry["msg"], "secrets/IAM graph projection disabled; set env var to enable live exact-only graph writes"; got != want {
		t.Fatalf("msg = %v, want %q", got, want)
	}
	if got, want := entry["env_var"], secretsIAMGraphProjectionEnabledEnv; got != want {
		t.Fatalf("env_var = %v, want %q", got, want)
	}
	if got, want := entry["domain"], string(reducer.DomainSecretsIAMGraphProjection); got != want {
		t.Fatalf("domain = %v, want %q", got, want)
	}
	if got, ok := entry["enabled"].(bool); !ok || got {
		t.Fatalf("enabled = %v (%T), want false", entry["enabled"], entry["enabled"])
	}
}

// TestSecretsIAMGraphProjectionWriterLogsEnabledStartup proves that when the
// opt-in flag is on and a logger is provided, startup emits the WARN log naming
// the env var and domain.
func TestSecretsIAMGraphProjectionWriterLogsEnabledStartup(t *testing.T) {
	t.Parallel()

	var buf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))

	getenv := envFunc(map[string]string{secretsIAMGraphProjectionEnabledEnv: "true"})
	writer, err := SecretsIAMGraphProjectionWriter(getenv, nil, 100, logger)
	if err != nil {
		t.Fatalf("writer error = %v, want nil", err)
	}
	if writer == nil {
		t.Fatal("writer = nil, want live writer when flag is enabled")
	}

	var entry map[string]any
	if err := json.Unmarshal(buf.Bytes(), &entry); err != nil {
		t.Fatalf("unmarshal startup log %q: %v", buf.String(), err)
	}
	if got, want := entry["level"], "WARN"; got != want {
		t.Fatalf("level = %v, want %q", got, want)
	}
	if got, want := entry["msg"], "secrets/IAM graph projection ENABLED: live exact-only graph writes are active"; got != want {
		t.Fatalf("msg = %v, want %q", got, want)
	}
	if got, want := entry["env_var"], secretsIAMGraphProjectionEnabledEnv; got != want {
		t.Fatalf("env_var = %v, want %q", got, want)
	}
	if got, want := entry["domain"], string(reducer.DomainSecretsIAMGraphProjection); got != want {
		t.Fatalf("domain = %v, want %q", got, want)
	}
}

// TestSecretsIAMWiringConstructsTrustChainLoaderAndFollowUp verifies that the
// extracted trustchain evidence loader and follow-up writer wire directly into
// BuildSupplyChainSecurityHandlers and secretsIAMGraphProjectionFollowUpWriter.
func TestSecretsIAMWiringConstructsTrustChainLoaderAndFollowUp(t *testing.T) {
	t.Parallel()

	database := &fake.ExecQueryer{}
	if got := secretsIAMGraphProjectionFollowUpWriter(database, nil); got != nil {
		t.Fatalf("secretsIAMGraphProjectionFollowUpWriter(nil graphWriter) = %#v, want nil", got)
	}
	graphWriter, err := SecretsIAMGraphProjectionWriter(envFunc(map[string]string{
		secretsIAMGraphProjectionEnabledEnv: "true",
	}), nil, 100, nil)
	if err != nil {
		t.Fatalf("SecretsIAMGraphProjectionWriter() error = %v", err)
	}
	followUp := secretsIAMGraphProjectionFollowUpWriter(database, graphWriter)
	if followUp == nil {
		t.Fatal("secretsIAMGraphProjectionFollowUpWriter(non-nil graphWriter) = nil")
	}
	handlers := BuildSupplyChainSecurityHandlers(database, factstore.FactStore{}, graphWriter, graph.EndpointPresenceWirings{}, nil)
	if handlers.SecretsIAMTrustChainEvidenceLoader == nil {
		t.Fatal("SecretsIAMTrustChainEvidenceLoader = nil")
	}
	if handlers.SecretsIAMGraphProjectionFollowUp == nil {
		t.Fatal("SecretsIAMGraphProjectionFollowUp = nil")
	}
}
