// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package parserfixture_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/collector/gitsatellite"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/replay"
	"github.com/eshu-hq/eshu/go/tools/internal/replay/parserfixture"
)

func TestNewEmitterValidatesOptions(t *testing.T) {
	dir := t.TempDir()
	filePath := filepath.Join(dir, "not-a-dir.go")
	writeGoFile(t, filePath, "package main\n")

	cases := []struct {
		name string
		opts parserfixture.EmitterOptions
		want string
	}{
		{
			name: "missing scope_id",
			opts: parserfixture.EmitterOptions{RepoID: "repo", TreePath: dir},
			want: "scope_id is required",
		},
		{
			name: "missing repo_id",
			opts: parserfixture.EmitterOptions{ScopeID: "scope", TreePath: dir},
			want: "repo_id is required",
		},
		{
			name: "missing tree_path",
			opts: parserfixture.EmitterOptions{ScopeID: "scope", RepoID: "repo"},
			want: "tree path is required",
		},
		{
			name: "missing tree dir",
			opts: parserfixture.EmitterOptions{ScopeID: "scope", RepoID: "repo", TreePath: filepath.Join(dir, "absent")},
			want: "stat tree",
		},
		{
			name: "tree is file not dir",
			opts: parserfixture.EmitterOptions{ScopeID: "scope", RepoID: "repo", TreePath: filePath},
			want: "not a directory",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parserfixture.NewEmitter(tc.opts)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("NewEmitter(%+v) error = %v, want substring %q", tc.opts, err, tc.want)
			}
		})
	}
}

func TestEmitterFailsClosedWhenSatelliteBinaryMissing(t *testing.T) {
	dir := t.TempDir()
	writeGoFile(t, filepath.Join(dir, "main.go"), "package main\n")
	missingBinary := filepath.Join(t.TempDir(), "does-not-exist-satellite")

	em, err := parserfixture.NewEmitter(parserfixture.EmitterOptions{
		ScopeID:         "parser_fixture:missing",
		RepoID:          "missing",
		TreePath:        dir,
		SatelliteBinary: missingBinary,
	})
	if err != nil {
		t.Fatalf("NewEmitter: %v", err)
	}

	_, ok, err := em.Next(context.Background())
	if err == nil || ok {
		t.Fatalf("Next() = (ok=%v, err=%v), want error and ok=false", ok, err)
	}
	if !strings.Contains(err.Error(), gitsatellite.BinaryEnv) {
		t.Fatalf("missing binary error %q does not name %s", err.Error(), gitsatellite.BinaryEnv)
	}
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing binary error %v does not wrap os.ErrNotExist", err)
	}
}

func TestEmitterFailsClosedOnSatelliteFailureModes(t *testing.T) {
	dir := t.TempDir()
	writeGoFile(t, filepath.Join(dir, "main.go"), "package main\n")

	cases := []struct {
		name           string
		mode           string
		wantSubstrings []string
	}{
		{
			name:           "non-zero exit includes stderr and env hint",
			mode:           "exit-fail",
			wantSubstrings: []string{gitsatellite.BinaryEnv, "fatal: satellite record failed on tree"},
		},
		{
			name:           "invalid json fails closed",
			mode:           "bad-json",
			wantSubstrings: []string{"decode git satellite", "parse parser fixture"},
		},
		{
			name:           "fixture missing provenance fails closed",
			mode:           "invalid-fixture",
			wantSubstrings: []string{"decode git satellite", "source_uri is required"},
		},
		{
			name:           "mismatched scope_id fails closed",
			mode:           "wrong-scope",
			wantSubstrings: []string{"returned scope_id", "parser_fixture:unexpected", "parser_fixture:fail"},
		},
		{
			name:           "mismatched repo_id fails closed",
			mode:           "wrong-repo-id",
			wantSubstrings: []string{"returned repo_id", "unexpected-repo", "fail"},
		},
		{
			name:           "mismatched source_system fails closed",
			mode:           "wrong-source-system",
			wantSubstrings: []string{"returned source_system", "github", "git"},
		},
		{
			name:           "mismatched scope_kind fails closed",
			mode:           "wrong-scope-kind",
			wantSubstrings: []string{"returned scope_kind", "organization", "repository"},
		},
		{
			name:           "mismatched collector_kind fails closed",
			mode:           "wrong-collector-kind",
			wantSubstrings: []string{"returned collector_kind", "terraform", "git"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			em, err := parserfixture.NewEmitter(parserfixture.EmitterOptions{
				ScopeID:         "parser_fixture:fail",
				RepoID:          "fail",
				TreePath:        dir,
				SatelliteBinary: buildStubRecordSatellite(t, tc.mode),
			})
			if err != nil {
				t.Fatalf("NewEmitter: %v", err)
			}
			_, ok, err := em.Next(context.Background())
			if err == nil || ok {
				t.Fatalf("Next() = (ok=%v, err=%v), want error and ok=false", ok, err)
			}
			for _, sub := range tc.wantSubstrings {
				if !strings.Contains(err.Error(), sub) {
					t.Errorf("error %q missing substring %q", err.Error(), sub)
				}
			}
		})
	}
}

func TestEmitterHonorsCustomGenerationIDAndEnvResolution(t *testing.T) {
	dir := t.TempDir()
	writeGoFile(t, filepath.Join(dir, "service.go"), "package svc\n")

	stub := buildStubRecordSatellite(t, "walk-tree")
	t.Setenv(gitsatellite.BinaryEnv, stub)

	const (
		scopeID = "git:custom-scope"
		repoID  = "custom-repo"
		genID   = "gen-custom-42"
	)
	em, err := parserfixture.NewEmitter(parserfixture.EmitterOptions{
		ScopeID:      scopeID,
		RepoID:       repoID,
		TreePath:     dir,
		GenerationID: genID,
	})
	if err != nil {
		t.Fatalf("NewEmitter: %v", err)
	}

	gen, ok, err := em.Next(context.Background())
	if err != nil || !ok {
		t.Fatalf("Next() = (ok=%v, err=%v), want ok=true err=nil", ok, err)
	}
	if gen.Scope.ScopeID != scopeID {
		t.Fatalf("Scope.ScopeID = %q, want %q", gen.Scope.ScopeID, scopeID)
	}
	if gen.Generation.GenerationID != genID {
		t.Fatalf("Generation.GenerationID = %q, want %q", gen.Generation.GenerationID, genID)
	}
	var envs []facts.Envelope
	for env := range gen.Facts {
		envs = append(envs, env)
	}
	if len(envs) != 1 {
		t.Fatalf("emitted %d envelopes, want 1", len(envs))
	}
	wantFactID := facts.StableID("GoGitCollectorFact", map[string]any{
		"fact_key":      "file:" + repoID + ":service.go",
		"fact_kind":     "file",
		"generation_id": genID,
		"scope_id":      scopeID,
	})
	if envs[0].FactID != wantFactID {
		t.Errorf("FactID = %q, want %q", envs[0].FactID, wantFactID)
	}
	if envs[0].GenerationID != genID || envs[0].SourceRef.GenerationID != genID {
		t.Errorf("envelope/source_ref generation_id = %q/%q, want %q", envs[0].GenerationID, envs[0].SourceRef.GenerationID, genID)
	}

	// Second Next signals end-of-batch, third Next restarts cleanly.
	if _, ok, err := em.Next(context.Background()); err != nil || ok {
		t.Fatalf("second Next() = (ok=%v, err=%v), want ok=false err=nil", ok, err)
	}
	if gen2, ok, err := em.Next(context.Background()); err != nil || !ok {
		t.Fatalf("third Next() = (ok=%v, err=%v), want ok=true err=nil", ok, err)
	} else {
		for range gen2.Facts {
		}
	}
}

func TestEmitterDefaultGenerationIDAndRecordRoundTripParity(t *testing.T) {
	dir := t.TempDir()
	writeGoFile(t, filepath.Join(dir, "a.go"), "package a\n")
	writeGoFile(t, filepath.Join(dir, "sub", "b.go"), "package sub\n")

	const (
		scopeID = "parser_fixture:stub_roundtrip"
		repoID  = "stub_roundtrip"
	)
	em, err := parserfixture.NewEmitter(parserfixture.EmitterOptions{
		ScopeID:         scopeID,
		RepoID:          repoID,
		TreePath:        dir,
		SatelliteBinary: buildStubRecordSatellite(t, "walk-tree"),
	})
	if err != nil {
		t.Fatalf("NewEmitter: %v", err)
	}

	live := drainEnvelopes(t, em)
	if len(live) != 2 {
		t.Fatalf("emitted %d envelopes, want 2", len(live))
	}
	wantGen := replay.DerivedGenerationID(scopeID)
	for _, env := range live {
		if env.GenerationID != wantGen {
			t.Errorf("envelope %q generation_id = %q, want %q", env.StableFactKey, env.GenerationID, wantGen)
		}
	}

	outPath := filepath.Join(t.TempDir(), "stub.fixture.json")
	if err := parserfixture.Record(context.Background(), parserfixture.RecordOptions{
		Emitter: em,
		Path:    outPath,
	}); err != nil {
		t.Fatalf("Record: %v", err)
	}

	src, err := parserfixture.NewSource(outPath)
	if err != nil {
		t.Fatalf("NewSource: %v", err)
	}
	replayed := drainEnvelopes(t, src)
	if len(replayed) != len(live) {
		t.Fatalf("replayed %d envelopes, want %d", len(replayed), len(live))
	}
	for i := range live {
		assertEnvelopeEqual(t, live[i], replayed[i])
	}
}

func TestEmitterPropagatesContextCancellation(t *testing.T) {
	dir := t.TempDir()
	writeGoFile(t, filepath.Join(dir, "a.go"), "package a\n")
	stub := buildStubRecordSatellite(t, "sleep")

	t.Run("pre_canceled", func(t *testing.T) {
		em, err := parserfixture.NewEmitter(parserfixture.EmitterOptions{
			ScopeID:         "parser_fixture:cancel",
			RepoID:          "cancel",
			TreePath:        dir,
			SatelliteBinary: stub,
		})
		if err != nil {
			t.Fatalf("NewEmitter: %v", err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		_, ok, err := em.Next(ctx)
		if err == nil || ok {
			t.Fatalf("Next(canceled) = (ok=%v, err=%v), want error and ok=false", ok, err)
		}
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Next(canceled) error = %v, want wrapped context.Canceled", err)
		}
	})

	t.Run("mid_run_timeout", func(t *testing.T) {
		em, err := parserfixture.NewEmitter(parserfixture.EmitterOptions{
			ScopeID:         "parser_fixture:cancel_mid_run",
			RepoID:          "cancel_mid_run",
			TreePath:        dir,
			SatelliteBinary: stub,
		})
		if err != nil {
			t.Fatalf("NewEmitter: %v", err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
		defer cancel()

		start := time.Now()
		_, ok, err := em.Next(ctx)
		elapsed := time.Since(start)
		if err == nil || ok {
			t.Fatalf("Next(timeout) = (ok=%v, err=%v), want error and ok=false", ok, err)
		}
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("Next(timeout) error = %v, want wrapped context.DeadlineExceeded", err)
		}
		if elapsed >= 5*time.Second {
			t.Fatalf("Next(timeout) took %v, want < 5s (child must terminate promptly on deadline)", elapsed)
		}
	})
}

func TestEmitterDoesNotForwardParentSecretsToSatellite(t *testing.T) {
	dir := t.TempDir()
	writeGoFile(t, filepath.Join(dir, "main.go"), "package main\n")

	t.Setenv("GITHUB_TOKEN", "ghp_secret123")
	t.Setenv("ESHU_POSTGRES_DSN", "postgres://u:p@h/db")

	em, err := parserfixture.NewEmitter(parserfixture.EmitterOptions{
		ScopeID:         "parser_fixture:env_audit",
		RepoID:          "env_audit",
		TreePath:        dir,
		SatelliteBinary: buildStubRecordSatellite(t, "env-audit"),
	})
	if err != nil {
		t.Fatalf("NewEmitter: %v", err)
	}
	envs := drainEnvelopes(t, em)
	if len(envs) != 1 {
		t.Fatalf("emitted %d envelopes, want 1", len(envs))
	}
}

func TestEmitterRedactsSecretsInSatelliteStderr(t *testing.T) {
	dir := t.TempDir()
	writeGoFile(t, filepath.Join(dir, "main.go"), "package main\n")

	em, err := parserfixture.NewEmitter(parserfixture.EmitterOptions{
		ScopeID:         "parser_fixture:stderr_redact",
		RepoID:          "stderr_redact",
		TreePath:        dir,
		SatelliteBinary: buildStubRecordSatellite(t, "stderr-secret-fail"),
	})
	if err != nil {
		t.Fatalf("NewEmitter: %v", err)
	}
	_, ok, err := em.Next(context.Background())
	if err == nil || ok {
		t.Fatalf("Next() = (ok=%v, err=%v), want error and ok=false", ok, err)
	}
	msg := err.Error()
	if !strings.Contains(msg, gitsatellite.BinaryEnv) {
		t.Errorf("error %q missing %s hint", msg, gitsatellite.BinaryEnv)
	}
	if !strings.Contains(msg, "<redacted>") {
		t.Errorf("error %q did not redact secrets", msg)
	}
	for _, secret := range []string{
		"ghp_SuperSecretToken987654",
		"eyJsecretToken",
		"glpat-GitLabSecret123",
		"my_db_pass",
		"x-access-token:",
	} {
		if strings.Contains(msg, secret) {
			t.Errorf("error %q leaked secret %q", msg, secret)
		}
	}
}

func TestEmitterPreservesRecordedFencingToken(t *testing.T) {
	dir := t.TempDir()
	writeGoFile(t, filepath.Join(dir, "explicit.go"), "package explicit\n")

	em, err := parserfixture.NewEmitter(parserfixture.EmitterOptions{
		ScopeID:         "parser_fixture:fencing",
		RepoID:          "fencing",
		TreePath:        dir,
		SatelliteBinary: buildStubRecordSatellite(t, "fencing-token"),
	})
	if err != nil {
		t.Fatalf("NewEmitter: %v", err)
	}
	envs := drainEnvelopes(t, em)
	if len(envs) != 2 {
		t.Fatalf("emitted %d envelopes, want 2", len(envs))
	}
	gotTokens := map[string]int64{}
	for _, env := range envs {
		gotTokens[env.StableFactKey] = env.FencingToken
	}
	if got := gotTokens["file:fencing:explicit.go"]; got != 7 {
		t.Errorf("explicit.go FencingToken = %d, want 7", got)
	}
	if got := gotTokens["file:fencing:omitted.go"]; got != 0 {
		t.Errorf("omitted.go FencingToken = %d, want 0", got)
	}
}
