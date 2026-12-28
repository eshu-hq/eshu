// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package githost

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	sdkcollector "github.com/eshu-hq/eshu-sdk/collector"
	"github.com/eshu-hq/eshu-sdk/collector/stream"
	"github.com/eshu-hq/eshu/go/internal/collector"
	"github.com/eshu-hq/eshu/go/internal/collector/gitsatellite"
	contentpolicy "github.com/eshu-hq/eshu/go/internal/content/policy"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

func buildGitHostStubSatellite(t *testing.T, mode string) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	scriptPath := filepath.Join(t.TempDir(), "fake-git-satellite")
	script := "#!/bin/sh\nexport ESHU_GITHOST_STUB_MODE=" + mode + "\nexec '" + strings.ReplaceAll(exe, "'", "'\"'\"'") + "' -test.run=^TestGitHostSatelliteHelperProcess$ -- \"$@\"\n"
	// Hold syscall.ForkLock for reading across open/write/close so parallel
	// tests cannot fork and inherit the open write FD, which triggers Linux
	// ETXTBSY ("text file busy") on immediate exec (golang/go#22315).
	syscall.ForkLock.RLock()
	err = os.WriteFile(scriptPath, []byte(script), 0o755)
	syscall.ForkLock.RUnlock()
	if err != nil {
		t.Fatalf("write stub satellite: %v", err)
	}
	return scriptPath
}

func TestGitHostSatelliteHelperProcess(t *testing.T) {
	mode := os.Getenv("ESHU_GITHOST_STUB_MODE")
	if mode == "" {
		return
	}
	var args []string
	for i, arg := range os.Args {
		if arg == "--" {
			args = os.Args[i+1:]
			break
		}
	}
	if len(args) > 0 && args[0] == "version" {
		info := gitsatellite.VersionInfo{
			Version:              "0.1.0",
			ParserVersion:        "v0.1.0",
			ProtocolVersion:      sdkcollector.ProtocolVersionV1Alpha4,
			ContentPolicyPattern: contentpolicy.DefaultContentStorePathPattern,
			ContentPolicyDigest:  contentpolicy.DefaultContentStorePathPatternDigest,
		}
		if mode == "incremental-lie" || mode == "incremental-ok" {
			info.Capabilities = []string{gitsatellite.CapabilityIncrementalDelta}
		}
		_ = json.NewEncoder(os.Stdout).Encode(info)
		os.Exit(0)
	}

	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	handler := func(_ context.Context, req sdkcollector.Request, emitter *stream.Emitter) (stream.Terminal, error) {
		switch mode {
		case "incremental-lie", "incremental-ok":
			repoPayload := map[string]any{
				"repo_id":               "repository:r_test",
				"delta_generation":      true,
				"saw_delta_incremental": req.Config["delta_incremental"],
				"saw_repos_dir":         req.Config["repos_dir"],
			}
			if mode == "incremental-ok" {
				repoPayload["delta_incremental"] = true
			}
			_ = emitter.EmitFact(sdkcollector.Fact{
				Kind:             "repository",
				SchemaVersion:    "1.0.0",
				StableKey:        "repository:r_test",
				SourceConfidence: sdkcollector.SourceConfidenceObserved,
				ObservedAt:       now,
				SourceRef: sdkcollector.SourceRef{
					SourceSystem: req.Claim.SourceSystem,
					ScopeID:      req.Claim.Scope.ID,
					GenerationID: req.Claim.GenerationID,
					FactKey:      "repository:r_test",
					URI:          "git://repository-r_test",
					RecordID:     "repository:r_test",
				},
				Payload: repoPayload,
			})
			_ = emitter.EmitStatus(sdkcollector.Status{Class: sdkcollector.StatusComplete, FactCount: 1})
			return stream.Terminal{
				ProtocolVersion: sdkcollector.ProtocolVersionV1Alpha4,
				State:           sdkcollector.ResultComplete,
				Claim:           req.Claim,
				Generation:      sdkcollector.Generation{ID: req.Claim.GenerationID, ObservedAt: now},
			}, nil
		case "retryable":
			_ = emitter.EmitStatus(sdkcollector.Status{
				Class:             sdkcollector.StatusFailure,
				FailureClass:      "workspace_prepare_failed",
				RetryAfterSeconds: 15,
			})
			return stream.Terminal{
				ProtocolVersion: sdkcollector.ProtocolVersionV1Alpha4,
				State:           sdkcollector.ResultRetryable,
				Claim:           req.Claim,
				Generation:      sdkcollector.Generation{ID: req.Claim.GenerationID, ObservedAt: now},
				Metadata:        map[string]any{"failure_class": "workspace_prepare_failed"},
			}, nil
		case "terminal":
			_ = emitter.EmitStatus(sdkcollector.Status{
				Class:        sdkcollector.StatusFailure,
				FailureClass: "invalid_config",
			})
			return stream.Terminal{
				ProtocolVersion: sdkcollector.ProtocolVersionV1Alpha4,
				State:           sdkcollector.ResultTerminal,
				Claim:           req.Claim,
				Generation:      sdkcollector.Generation{ID: req.Claim.GenerationID, ObservedAt: now},
				Metadata:        map[string]any{"failure_class": "invalid_config"},
			}, nil
		case "preparse-drop-reason":
			_ = emitter.EmitFact(sdkcollector.Fact{
				Kind:             "repository",
				SchemaVersion:    "1.0.0",
				StableKey:        "repository:r_test",
				SourceConfidence: sdkcollector.SourceConfidenceObserved,
				ObservedAt:       now,
				SourceRef: sdkcollector.SourceRef{
					SourceSystem: req.Claim.SourceSystem,
					ScopeID:      req.Claim.Scope.ID,
					GenerationID: req.Claim.GenerationID,
					FactKey:      "repository:r_test",
					URI:          "git://repository-r_test",
					RecordID:     "repository:r_test",
				},
				Payload: map[string]any{"repo_id": "repository:r_test"},
			})
			_ = emitter.EmitStatus(sdkcollector.Status{Class: sdkcollector.StatusComplete, FactCount: 1})
			return stream.Terminal{
				ProtocolVersion: sdkcollector.ProtocolVersionV1Alpha4,
				State:           sdkcollector.ResultComplete,
				Claim:           req.Claim,
				Generation:      sdkcollector.Generation{ID: req.Claim.GenerationID, ObservedAt: now},
				Metadata: map[string]any{
					"stream_dropped":       true,
					"stream_dropped_paths": []string{"broken.go"},
					"preparse_drop_reason": "content_read_failed",
				},
			}, nil
		case "emit-one-then-sleep":
			_ = emitter.EmitFact(sdkcollector.Fact{
				Kind:             "repository",
				SchemaVersion:    "1.0.0",
				StableKey:        "repository:r_test",
				SourceConfidence: sdkcollector.SourceConfidenceObserved,
				ObservedAt:       now,
				SourceRef: sdkcollector.SourceRef{
					SourceSystem: req.Claim.SourceSystem,
					ScopeID:      req.Claim.Scope.ID,
					GenerationID: req.Claim.GenerationID,
					FactKey:      "repository:r_test",
					URI:          "git://repository-r_test",
					RecordID:     "repository:r_test",
				},
				Payload: map[string]any{"repo_id": "repository:r_test"},
			})
			time.Sleep(30 * time.Second)
			return stream.Terminal{
				ProtocolVersion: sdkcollector.ProtocolVersionV1Alpha4,
				State:           sdkcollector.ResultComplete,
				Claim:           req.Claim,
				Generation:      sdkcollector.Generation{ID: req.Claim.GenerationID, ObservedAt: now},
			}, nil
		case "sibling-abort":
			displayName, _ := req.Config["display_name"].(string)
			if displayName == "slow" {
				time.Sleep(30 * time.Second)
			}
			_ = emitter.EmitStatus(sdkcollector.Status{
				Class:        sdkcollector.StatusFailure,
				FailureClass: "invalid_config",
			})
			return stream.Terminal{
				ProtocolVersion: sdkcollector.ProtocolVersionV1Alpha4,
				State:           sdkcollector.ResultTerminal,
				Claim:           req.Claim,
				Generation:      sdkcollector.Generation{ID: req.Claim.GenerationID, ObservedAt: now},
				Metadata:        map[string]any{"failure_class": "invalid_config"},
			}, nil
		default:
			return stream.Terminal{
				ProtocolVersion: sdkcollector.ProtocolVersionV1Alpha4,
				State:           sdkcollector.ResultTerminal,
				Claim:           req.Claim,
				Generation:      sdkcollector.Generation{ID: req.Claim.GenerationID, ObservedAt: now},
			}, nil
		}
	}
	if err := stream.Run(context.Background(), os.Stdin, os.Stdout, handler, stream.RunOptions{
		MaxRequestBytes: stream.DefaultMaxRequestBytes,
		MaxFrameBytes:   gitsatellite.DefaultMaxFrameBytes,
	}); err != nil {
		_, _ = os.Stderr.WriteString(err.Error() + "\n")
		os.Exit(1)
	}
	os.Exit(0)
}

func sumInt64CounterByAttr(t *testing.T, reader *sdkmetric.ManualReader, metricName, attrKey, attrVal string) int64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("collect metrics: %v", err)
	}
	var total int64
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != metricName {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				continue
			}
			for _, dp := range sum.DataPoints {
				if val, exists := dp.Attributes.Value(attribute.Key(attrKey)); exists && val.AsString() == attrVal {
					total += dp.Value
				}
			}
		}
	}
	return total
}

func TestGitSourceFailureStatesRecordFailedOnceAndNeverSucceeded(t *testing.T) {
	t.Parallel()

	cases := []struct {
		mode          string
		wantRetryable bool
	}{
		{mode: "retryable", wantRetryable: true},
		{mode: "terminal", wantRetryable: false},
	}

	for _, tc := range cases {
		t.Run(tc.mode, func(t *testing.T) {
			t.Parallel()

			repoDir := t.TempDir()
			if err := os.WriteFile(filepath.Join(repoDir, "main.go"), []byte("package main\n"), 0o600); err != nil {
				t.Fatalf("write main.go: %v", err)
			}

			reader := sdkmetric.NewManualReader()
			mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
			defer func() { _ = mp.Shutdown(context.Background()) }()
			instruments, err := telemetry.NewInstruments(mp.Meter("test"))
			if err != nil {
				t.Fatalf("NewInstruments: %v", err)
			}

			source := &GitSource{
				Component: "collector-git",
				Selector: staticSelector{
					batch: SelectionBatch{
						ObservedAt: time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC),
						Repositories: []SelectedRepository{
							{RepoPath: repoDir, DisplayName: "demo"},
						},
					},
				},
				Satellite: gitsatellite.Client{
					BinaryPath: buildGitHostStubSatellite(t, tc.mode),
				},
				Instruments:     instruments,
				SnapshotWorkers: 1,
			}

			_, ok, err := source.Next(context.Background())
			if err == nil || ok {
				t.Fatalf("Next() = (ok=%v, err=%v), want failure error", ok, err)
			}
			if got := collector.IsRetryable(err); got != tc.wantRetryable {
				t.Fatalf("IsRetryable(%v) = %v, want %v", err, got, tc.wantRetryable)
			}

			if got := sumInt64CounterByAttr(t, reader, "eshu_dp_repos_snapshotted_total", "status", "succeeded"); got != 0 {
				t.Fatalf("eshu_dp_repos_snapshotted_total{status=succeeded} = %d, want 0", got)
			}
			if got := sumInt64CounterByAttr(t, reader, "eshu_dp_repos_snapshotted_total", "status", "failed"); got != 1 {
				t.Fatalf("eshu_dp_repos_snapshotted_total{status=failed} = %d, want 1", got)
			}
		})
	}
}

func TestGitSourceRecordsPreparseIdentityDroppedWhenSatelliteReportsDropReason(t *testing.T) {
	t.Parallel()

	repoDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(repoDir, "main.go"), []byte("package main\n"), 0o600); err != nil {
		t.Fatalf("write main.go: %v", err)
	}

	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	defer func() { _ = mp.Shutdown(context.Background()) }()
	instruments, err := telemetry.NewInstruments(mp.Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}

	source := &GitSource{
		Component: "collector-git",
		Selector: staticSelector{
			batch: SelectionBatch{
				ObservedAt: time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC),
				Repositories: []SelectedRepository{
					{RepoPath: repoDir, DisplayName: "demo"},
				},
			},
		},
		Satellite: gitsatellite.Client{
			BinaryPath: buildGitHostStubSatellite(t, "preparse-drop-reason"),
		},
		Instruments:     instruments,
		SnapshotWorkers: 1,
	}

	gen, ok, err := source.Next(context.Background())
	if err != nil || !ok {
		t.Fatalf("Next() = (ok=%v, err=%v), want (true, nil)", ok, err)
	}
	for range gen.Facts {
	}
	if err := gen.FactStreamErr(); err != nil {
		t.Fatalf("FactStreamErr() = %v, want nil", err)
	}

	if got := sumInt64CounterByAttr(t, reader, "eshu_dp_repos_snapshotted_total", "status", "succeeded"); got != 1 {
		t.Fatalf("eshu_dp_repos_snapshotted_total{status=succeeded} = %d, want 1", got)
	}
	if got := sumInt64CounterByAttr(t, reader, "eshu_dp_repos_snapshotted_total", "status", "failed"); got != 0 {
		t.Fatalf("eshu_dp_repos_snapshotted_total{status=failed} = %d, want 0", got)
	}
	if got := sumInt64CounterByAttr(t, reader, "eshu_dp_collector_preparse_identity_dropped_total", "reason", "content_read_failed"); got != 1 {
		t.Fatalf("eshu_dp_collector_preparse_identity_dropped_total{reason=content_read_failed} = %d, want 1", got)
	}
}

func TestGitSourceSiblingFailureAbortsSlowSatellitePromptly(t *testing.T) {
	t.Parallel()

	slowDir := t.TempDir()
	failDir := t.TempDir()
	for _, dir := range []string{slowDir, failDir} {
		if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n"), 0o600); err != nil {
			t.Fatalf("write main.go: %v", err)
		}
	}

	source := &GitSource{
		Component: "collector-git",
		Selector: staticSelector{
			batch: SelectionBatch{
				ObservedAt: time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC),
				Repositories: []SelectedRepository{
					{RepoPath: slowDir, DisplayName: "slow"},
					{RepoPath: failDir, DisplayName: "fail"},
				},
			},
		},
		Satellite: gitsatellite.Client{
			BinaryPath: buildGitHostStubSatellite(t, "sibling-abort"),
		},
		SnapshotWorkers: 2,
	}

	start := time.Now()
	_, ok, err := source.Next(context.Background())
	elapsed := time.Since(start)
	if err == nil || ok {
		t.Fatalf("Next() = (ok=%v, err=%v), want failure error", ok, err)
	}
	if elapsed > 5*time.Second {
		t.Fatalf("Next() took %v after sibling failure; slow sibling was not aborted promptly", elapsed)
	}
}

func TestGitSourceFactStreamErrCancelsHandedOffRepoContext(t *testing.T) {
	t.Parallel()

	repoDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(repoDir, "main.go"), []byte("package main\n"), 0o600); err != nil {
		t.Fatalf("write main.go: %v", err)
	}

	source := &GitSource{
		Component: "collector-git",
		Selector: staticSelector{
			batch: SelectionBatch{
				ObservedAt: time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC),
				Repositories: []SelectedRepository{
					{RepoPath: repoDir, DisplayName: "mid-stream"},
				},
			},
		},
		Satellite: gitsatellite.Client{
			BinaryPath: buildGitHostStubSatellite(t, "emit-one-then-sleep"),
		},
		SnapshotWorkers: 1,
	}

	gen, ok, err := source.Next(context.Background())
	if err != nil || !ok {
		t.Fatalf("Next() = (ok=%v, err=%v), want (true, nil)", ok, err)
	}
	if _, gotFact := <-gen.Facts; !gotFact {
		t.Fatal("expected initial streamed fact before mid-stream cancel")
	}

	start := time.Now()
	_ = gen.FactStreamErr()
	for range gen.Facts {
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("FactStreamErr() did not cancel handed-off satellite promptly: waited %v", elapsed)
	}
}
