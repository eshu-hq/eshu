// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package gitsatellite

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"

	sdkcollector "github.com/eshu-hq/eshu-sdk/collector"
	"github.com/eshu-hq/eshu/go/internal/collector"
	contentpolicy "github.com/eshu-hq/eshu/go/internal/content/policy"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/scope"
)

func sampleRequest() CollectRequest {
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	return CollectRequest{
		InstanceID: "collector-git",
		Scope: scope.IngestionScope{
			ScopeID:       "git-repository-scope:repository:r_test",
			SourceSystem:  "git",
			ScopeKind:     scope.KindRepository,
			CollectorKind: scope.CollectorGit,
			PartitionKey:  "repository:r_test",
		},
		Generation: scope.ScopeGeneration{
			GenerationID:     "gen-test-1",
			ScopeID:          "git-repository-scope:repository:r_test",
			ObservedAt:       now,
			IngestedAt:       now,
			Status:           scope.GenerationStatusPending,
			TriggerKind:      scope.TriggerKindSnapshot,
			PreparseIdentity: "preparse:v2:planned",
		},
		SourceRunID: "run-test-1",
		ObservedAt:  now,
		RepoPath:    "/tmp/nonexistent-stub-repo",
	}
}

func TestResolveBinaryPath(t *testing.T) {
	t.Parallel()

	notFoundStat := func(string) (os.FileInfo, error) { return nil, os.ErrNotExist }
	foundStat := func(string) (os.FileInfo, error) { return nil, nil }
	notFoundLookPath := func(string) (string, error) { return "", os.ErrNotExist }
	foundLookPath := func(name string) (string, error) {
		if name != "eshu-collector-git-satellite" {
			t.Fatalf("unexpected lookPath name %q", name)
		}
		return "/opt/bin/eshu-collector-git-satellite", nil
	}

	// Missing default and missing PATH falls back to DefaultBinaryPath (fail closed).
	if got := resolveBinaryPathWith(nil, notFoundStat, notFoundLookPath); got != DefaultBinaryPath {
		t.Fatalf("resolveBinaryPathWith(nil, miss, miss) = %q, want %q", got, DefaultBinaryPath)
	}
	if got := resolveBinaryPathWith(func(string) string { return "  " }, notFoundStat, notFoundLookPath); got != DefaultBinaryPath {
		t.Fatalf("resolveBinaryPathWith(blank, miss, miss) = %q, want %q", got, DefaultBinaryPath)
	}
	// Present DefaultBinaryPath wins over PATH lookup.
	if got := resolveBinaryPathWith(nil, foundStat, foundLookPath); got != DefaultBinaryPath {
		t.Fatalf("resolveBinaryPathWith(nil, hit, hit) = %q, want %q", got, DefaultBinaryPath)
	}
	// Absent DefaultBinaryPath falls back to PATH lookup.
	if got := resolveBinaryPathWith(nil, notFoundStat, foundLookPath); got != "/opt/bin/eshu-collector-git-satellite" {
		t.Fatalf("resolveBinaryPathWith(nil, miss, hit) = %q, want PATH binary", got)
	}
	// Explicit env override always wins over both DefaultBinaryPath and PATH.
	want := "/custom/bin/eshu-collector-git-satellite"
	if got := resolveBinaryPathWith(func(k string) string {
		if k == BinaryEnv {
			return " " + want + " "
		}
		return ""
	}, foundStat, foundLookPath); got != want {
		t.Fatalf("resolveBinaryPathWith(env) = %q, want %q", got, want)
	}
	if got := ResolveBinaryPath(func(k string) string {
		if k == BinaryEnv {
			return " " + want + " "
		}
		return ""
	}); got != want {
		t.Fatalf("ResolveBinaryPath(env) = %q, want %q", got, want)
	}
}

func TestVerifyReadinessAcceptsMatchingSatelliteAndFailsClosedOnDrift(t *testing.T) {
	t.Parallel()

	okClient := Client{BinaryPath: buildStubSatellite(t, "ok")}
	info, err := okClient.VerifyReadiness(context.Background())
	if err != nil {
		t.Fatalf("VerifyReadiness(ok) error = %v, want nil", err)
	}
	if info.ProtocolVersion != sdkcollector.ProtocolVersionV1Alpha4 {
		t.Fatalf("ProtocolVersion = %q, want %q", info.ProtocolVersion, sdkcollector.ProtocolVersionV1Alpha4)
	}
	if info.ContentPolicyDigest != contentpolicy.DefaultContentStorePathPatternDigest {
		t.Fatalf("ContentPolicyDigest = %q, want %q", info.ContentPolicyDigest, contentpolicy.DefaultContentStorePathPatternDigest)
	}

	badProtoClient := Client{BinaryPath: buildStubSatellite(t, "bad-protocol")}
	if _, err := badProtoClient.VerifyReadiness(context.Background()); !errors.Is(err, ErrProtocolMismatch) {
		t.Fatalf("VerifyReadiness(bad-protocol) error = %v, want ErrProtocolMismatch", err)
	}

	badDigestClient := Client{BinaryPath: buildStubSatellite(t, "bad-digest")}
	if _, err := badDigestClient.VerifyReadiness(context.Background()); !errors.Is(err, ErrContentPolicyMismatch) {
		t.Fatalf("VerifyReadiness(bad-digest) error = %v, want ErrContentPolicyMismatch", err)
	}

	badJSONClient := Client{BinaryPath: buildStubSatellite(t, "bad-json")}
	if _, err := badJSONClient.VerifyReadiness(context.Background()); err == nil {
		t.Fatal("VerifyReadiness(bad-json) error = nil, want decode error")
	}

	missingClient := Client{BinaryPath: filepath.Join(t.TempDir(), "does-not-exist")}
	if _, err := missingClient.VerifyReadiness(context.Background()); err == nil {
		t.Fatal("VerifyReadiness(missing) error = nil, want exec error")
	}
}

func TestStreamRepositoryStreamsFactsPropagatesTraceAndProtectsCredentials(t *testing.T) {
	t.Parallel()

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	tp := sdktrace.NewTracerProvider()
	defer func() { _ = tp.Shutdown(context.Background()) }()
	tracer := tp.Tracer("test")
	ctx, span := tracer.Start(context.Background(), "parent")
	defer span.End()

	req := sampleRequest()
	req.Credentials = Credentials{Username: "x-access-token", Token: "ghp_supersecret"}
	var gotTerm TerminalMetadata
	req.OnTerminal = func(meta TerminalMetadata) {
		gotTerm = meta
	}

	if strings.Contains(req.Credentials.String(), "ghp_supersecret") {
		t.Fatalf("Credentials.String() leaked secret: %q", req.Credentials.String())
	}

	client := Client{
		BinaryPath: buildStubSatellite(t, "ok"),
		Tracer:     tracer,
		Logger:     logger,
	}
	gen, err := client.StreamRepository(ctx, req)
	if err != nil {
		t.Fatalf("StreamRepository() error = %v", err)
	}
	if gen.Unchanged {
		t.Fatal("Unchanged = true, want false")
	}

	var envs []facts.Envelope
	for env := range gen.Facts {
		envs = append(envs, env)
	}
	if err := gen.FactStreamErr(); err != nil {
		t.Fatalf("FactStreamErr() = %v, want nil", err)
	}
	if len(envs) != 2 {
		t.Fatalf("streamed fact count = %d, want 2", len(envs))
	}
	if gen.FactCountAtomic.Load() != 2 {
		t.Fatalf("FactCountAtomic = %d, want 2", gen.FactCountAtomic.Load())
	}
	if sawCreds, _ := envs[0].Payload["saw_stdin_creds"].(bool); !sawCreds {
		t.Fatal("satellite did not receive credentials over stdin Request.Config")
	}
	sawTP, _ := envs[0].Payload["saw_traceparent"].(string)
	wantTraceID := trace.SpanFromContext(ctx).SpanContext().TraceID().String()
	if !strings.Contains(sawTP, wantTraceID) {
		t.Fatalf("propagated traceparent = %q, want trace ID %q", sawTP, wantTraceID)
	}
	if strings.Contains(logBuf.String(), "ghp_supersecret") {
		t.Fatalf("structured logs leaked credential: %s", logBuf.String())
	}
	if gotTerm.SourceCommitSHA != "abc1234" || gotTerm.FreshnessHint != "hint-complete" {
		t.Fatalf("unexpected TerminalMetadata: %+v", gotTerm)
	}
	if gen.Generation.PreparseIdentityDropped.Load() {
		t.Fatal("PreparseIdentityDropped = true on clean run, want false")
	}
}

func TestStreamRepositoryHandlesUnchangedRetryableTerminalAndValidationErrors(t *testing.T) {
	t.Parallel()

	t.Run("unchanged", func(t *testing.T) {
		t.Parallel()
		client := Client{BinaryPath: buildStubSatellite(t, "unchanged")}
		gen, err := client.StreamRepository(context.Background(), sampleRequest())
		if err != nil {
			t.Fatalf("StreamRepository(unchanged) error = %v", err)
		}
		if !gen.Unchanged {
			t.Fatal("Unchanged = false, want true")
		}
		if gen.Generation.FreshnessHint != "hint-unchanged" {
			t.Fatalf("FreshnessHint = %q, want hint-unchanged", gen.Generation.FreshnessHint)
		}
		if err := gen.FactStreamErr(); err != nil {
			t.Fatalf("FactStreamErr() = %v, want nil", err)
		}
	})

	t.Run("retryable", func(t *testing.T) {
		t.Parallel()
		client := Client{BinaryPath: buildStubSatellite(t, "retryable")}
		_, err := client.StreamRepository(context.Background(), sampleRequest())
		if err == nil {
			t.Fatal("StreamRepository(retryable) error = nil, want retryable error")
		}
		if !collector.IsRetryable(err) {
			t.Fatalf("IsRetryable(%v) = false, want true", err)
		}
	})

	t.Run("terminal", func(t *testing.T) {
		t.Parallel()
		client := Client{BinaryPath: buildStubSatellite(t, "terminal")}
		_, err := client.StreamRepository(context.Background(), sampleRequest())
		if err == nil {
			t.Fatal("StreamRepository(terminal) error = nil, want non-retryable error")
		}
		if collector.IsRetryable(err) {
			t.Fatalf("IsRetryable(%v) = true, want false", err)
		}
	})

	t.Run("claim-mismatch", func(t *testing.T) {
		t.Parallel()
		client := Client{BinaryPath: buildStubSatellite(t, "claim-mismatch")}
		_, err := client.StreamRepository(context.Background(), sampleRequest())
		if err == nil {
			t.Fatal("StreamRepository(claim-mismatch) error = nil, want claim mismatch error")
		}
	})

	t.Run("undeclared-fact-kind", func(t *testing.T) {
		t.Parallel()
		client := Client{BinaryPath: buildStubSatellite(t, "bad-fact-kind")}
		gen, err := client.StreamRepository(context.Background(), sampleRequest())
		if err == nil {
			for range gen.Facts {
			}
			err = gen.FactStreamErr()
		}
		if err == nil {
			t.Fatal("expected StreamValidator rejection for undeclared fact kind, got nil")
		}
	})

	t.Run("stream-dropped", func(t *testing.T) {
		t.Parallel()
		client := Client{BinaryPath: buildStubSatellite(t, "stream-dropped")}
		gen, err := client.StreamRepository(context.Background(), sampleRequest())
		if err != nil {
			t.Fatalf("StreamRepository(stream-dropped) error = %v", err)
		}
		for range gen.Facts {
		}
		if err := gen.FactStreamErr(); err != nil {
			t.Fatalf("FactStreamErr() = %v, want nil", err)
		}
		if !gen.Generation.PreparseIdentityDropped.Load() {
			t.Fatal("PreparseIdentityDropped = false, want true")
		}
		gotPaths := gen.Generation.PreparseIdentityDroppedPaths.Sorted()
		if len(gotPaths) != 1 || gotPaths[0] != "broken.go" {
			t.Fatalf("StreamDroppedPaths = %v, want [broken.go]", gotPaths)
		}
	})
}

func TestLiveSatelliteReadinessAndStreamIfConfigured(t *testing.T) {
	t.Parallel()

	bin := strings.TrimSpace(os.Getenv(BinaryEnv))
	if bin == "" {
		t.Skipf("set %s to run live satellite verification", BinaryEnv)
	}

	client := Client{BinaryPath: bin}
	info, err := client.VerifyReadiness(context.Background())
	if err != nil {
		t.Fatalf("live VerifyReadiness(%q) error = %v", bin, err)
	}
	t.Logf("live satellite verified: version=%s parser=%s protocol=%s digest=%s",
		info.Version, info.ParserVersion, info.ProtocolVersion, info.ContentPolicyDigest)

	repoDir := t.TempDir()
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repoDir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=test",
			"GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=test",
			"GIT_COMMITTER_EMAIL=test@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}
	runGit("init", "-b", "main")
	if err := os.WriteFile(filepath.Join(repoDir, "main.go"), []byte("package main\nfunc main() {}\n"), 0o600); err != nil {
		t.Fatalf("write main.go: %v", err)
	}
	runGit("add", ".")
	runGit("commit", "-m", "init")

	req := sampleRequest()
	req.RepoPath = repoDir
	req.RemoteURL = "https://github.com/acme/live-smoke.git"
	req.DisplayName = "live-smoke"

	var term TerminalMetadata
	req.OnTerminal = func(meta TerminalMetadata) { term = meta }

	gen, err := client.StreamRepository(context.Background(), req)
	if err != nil {
		t.Fatalf("live StreamRepository error = %v", err)
	}
	var count int
	kinds := make(map[string]int)
	for env := range gen.Facts {
		count++
		kinds[env.FactKind]++
	}
	if err := gen.FactStreamErr(); err != nil {
		t.Fatalf("live FactStreamErr() = %v", err)
	}
	if count == 0 || kinds["repository"] != 1 || kinds["file"] < 1 || kinds["content"] < 1 {
		t.Fatalf("unexpected live streamed facts: total=%d kinds=%v", count, kinds)
	}
	if term.FreshnessHint == "" || term.SourceCommitSHA == "" {
		t.Fatalf("live terminal metadata missing freshness_hint or source_commit_sha: %+v", term)
	}
}

func TestDefaultContractPinsManifestFamilies(t *testing.T) {
	t.Parallel()

	contract := DefaultContract()
	if contract.ProtocolVersion != sdkcollector.ProtocolVersionV1Alpha4 {
		t.Fatalf("ProtocolVersion = %q, want %q", contract.ProtocolVersion, sdkcollector.ProtocolVersionV1Alpha4)
	}

	type wantFact struct {
		kind             string
		schemaVersion    string
		tombstoneAllowed bool
		derivedAllowed   bool
	}
	want := []wantFact{
		{kind: "repository", schemaVersion: "1.0.0"},
		{kind: "file", schemaVersion: "1.0.0", tombstoneAllowed: true},
		{kind: "content", schemaVersion: "1.0.0", tombstoneAllowed: true},
		{kind: "content_entity", schemaVersion: "1.0.0"},
		{kind: "shared_followup", schemaVersion: "1.0.0"},
		{kind: "code_dataflow_scanned", schemaVersion: "1.0.0"},
		{kind: "code_dataflow_function", schemaVersion: "1.0.0"},
		{kind: "code_taint_evidence", schemaVersion: "1.0.0"},
		{kind: "code_interproc_evidence", schemaVersion: "1.0.0"},
		{kind: "code_function_summary", schemaVersion: "1.0.0"},
		{kind: "code_function_source", schemaVersion: "1.0.0"},
		{kind: "codeowners.ownership", schemaVersion: "1.0.0"},
		{kind: "submodule.pin", schemaVersion: "1.0.0"},
		{kind: "runtime_declaration.version", schemaVersion: "1.0.0"},
		{kind: "ci.workflow_image_evidence", schemaVersion: "1.0.0"},
		{kind: "terraform_state_candidate", schemaVersion: "1.0.0"},
		{kind: "terraform_state_warning", schemaVersion: "1.0.0"},
		{kind: "service_catalog.entity", schemaVersion: "1.0.0"},
		{kind: "service_catalog.ownership", schemaVersion: "1.0.0"},
		{kind: "service_catalog.repository_link", schemaVersion: "1.0.0"},
		{kind: "service_catalog.dependency", schemaVersion: "1.0.0"},
		{kind: "service_catalog.api_link", schemaVersion: "1.0.0"},
		{kind: "service_catalog.operational_link", schemaVersion: "1.0.0"},
		{kind: "service_catalog.scorecard_definition", schemaVersion: "1.0.0"},
		{kind: "service_catalog.scorecard_result", schemaVersion: "1.0.0"},
		{kind: "service_catalog.warning", schemaVersion: "1.0.0"},
		{kind: "documentation_source", schemaVersion: "1.0.0"},
		{kind: "documentation_document", schemaVersion: "1.0.0"},
		{kind: "documentation_section", schemaVersion: "1.1.0"},
		{kind: "documentation_link", schemaVersion: "1.0.0"},
		{kind: "documentation_entity_mention", schemaVersion: "1.0.0", derivedAllowed: true},
		{kind: "documentation_claim_candidate", schemaVersion: "1.0.0", derivedAllowed: true},
		{kind: "documentation_finding", schemaVersion: "1.0.0", derivedAllowed: true},
		{kind: "documentation_evidence_packet", schemaVersion: "1.0.0", derivedAllowed: true},
		{kind: "observability.source_instance", schemaVersion: "1.0.0"},
		{kind: "observability.declared_folder", schemaVersion: "1.0.0"},
		{kind: "observability.declared_dashboard", schemaVersion: "1.0.0"},
		{kind: "observability.declared_datasource", schemaVersion: "1.0.0"},
		{kind: "observability.declared_alert_rule", schemaVersion: "1.0.0"},
		{kind: "observability.declared_scrape_config", schemaVersion: "1.0.0"},
		{kind: "observability.declared_metric_rule", schemaVersion: "1.0.0"},
		{kind: "observability.declared_metric_route", schemaVersion: "1.0.0"},
		{kind: "observability.declared_log_route", schemaVersion: "1.0.0"},
		{kind: "observability.declared_trace_route", schemaVersion: "1.0.0"},
		{kind: "observability.applied_resource", schemaVersion: "1.0.0"},
		{kind: "observability.applied_sync_state", schemaVersion: "1.0.0"},
		{kind: "observability.coverage_warning", schemaVersion: "1.0.0"},
	}

	if len(contract.Facts) != len(want) {
		t.Fatalf("len(DefaultContract().Facts) = %d, want %d", len(contract.Facts), len(want))
	}
	seen := make(map[string]struct{}, len(want))
	for i, w := range want {
		got := contract.Facts[i]
		if _, dup := seen[got.Kind]; dup {
			t.Fatalf("duplicate fact kind %q at index %d", got.Kind, i)
		}
		seen[got.Kind] = struct{}{}
		if got.Kind != w.kind {
			t.Fatalf("Facts[%d].Kind = %q, want %q", i, got.Kind, w.kind)
		}
		if len(got.SchemaVersions) != 1 || got.SchemaVersions[0] != w.schemaVersion {
			t.Fatalf("Facts[%d] (%s) SchemaVersions = %v, want [%s]", i, got.Kind, got.SchemaVersions, w.schemaVersion)
		}
		wantConf := []sdkcollector.SourceConfidence{sdkcollector.SourceConfidenceObserved}
		if w.derivedAllowed {
			wantConf = append(wantConf, sdkcollector.SourceConfidenceDerived)
		}
		if len(got.SourceConfidence) != len(wantConf) {
			t.Fatalf("Facts[%d] (%s) SourceConfidence = %v, want %v", i, got.Kind, got.SourceConfidence, wantConf)
		}
		for j := range wantConf {
			if got.SourceConfidence[j] != wantConf[j] {
				t.Fatalf("Facts[%d] (%s) SourceConfidence = %v, want %v", i, got.Kind, got.SourceConfidence, wantConf)
			}
		}
		if got.TombstoneAllowed != w.tombstoneAllowed {
			t.Fatalf("Facts[%d] (%s) TombstoneAllowed = %v, want %v", i, got.Kind, got.TombstoneAllowed, w.tombstoneAllowed)
		}
	}

	sdkReq, err := buildSDKRequest(context.Background(), sampleRequest(), contract, time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("buildSDKRequest(DefaultContract()) error = %v", err)
	}
	sv, err := sdkcollector.NewValidator(contract).NewStreamValidator(sdkReq.Claim)
	if err != nil {
		t.Fatalf("NewStreamValidator(DefaultContract()) error = %v", err)
	}
	if _, err := sv.Finalize(sdkcollector.ResultUnchanged, sdkcollector.Generation{
		ID:         sdkReq.Claim.GenerationID,
		ObservedAt: time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC),
	}); err != nil {
		t.Fatalf("Finalize(unchanged) error = %v", err)
	}
}

func TestBuildRequestConfigDeltaIncremental(t *testing.T) {
	t.Parallel()

	base := sampleRequest()
	base.ReposDir = "/var/lib/eshu/repos"
	cfgDefault := buildRequestConfig(context.Background(), base)
	if _, present := cfgDefault["delta_incremental"]; present {
		t.Fatalf("expected delta_incremental omitted when false, got %#v", cfgDefault["delta_incremental"])
	}
	if cfgDefault["repos_dir"] != "/var/lib/eshu/repos" {
		t.Fatalf("repos_dir = %#v, want /var/lib/eshu/repos", cfgDefault["repos_dir"])
	}

	inc := base
	inc.DeltaIncremental = true
	cfgInc := buildRequestConfig(context.Background(), inc)
	if got, ok := cfgInc["delta_incremental"].(bool); !ok || !got {
		t.Fatalf("delta_incremental = %#v, want true", cfgInc["delta_incremental"])
	}
}
