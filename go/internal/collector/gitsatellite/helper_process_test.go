// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package gitsatellite

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	sdkcollector "github.com/eshu-hq/eshu-sdk/collector"
	"github.com/eshu-hq/eshu-sdk/collector/stream"
	"github.com/eshu-hq/eshu/go/internal/contentpolicy"
)

func buildStubSatellite(t *testing.T, mode string) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	scriptPath := filepath.Join(t.TempDir(), "fake-satellite")
	script := "#!/bin/sh\nexport ESHU_GITSATELLITE_HELPER_MODE=" + mode + "\nexec " + shellQuote(exe) + " -test.run=^TestSatelliteHelperProcess$ -- \"$@\"\n"
	if err := os.WriteFile(scriptPath, []byte(script), 0o755); err != nil {
		t.Fatalf("write stub satellite: %v", err)
	}
	return scriptPath
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'"
}

func TestSatelliteHelperProcess(t *testing.T) {
	mode := os.Getenv("ESHU_GITSATELLITE_HELPER_MODE")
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
		runHelperVersion(mode)
		os.Exit(0)
	}
	runHelperCollect(mode, args)
	os.Exit(0)
}

func runHelperVersion(mode string) {
	info := VersionInfo{
		Version:              "0.1.0",
		ParserVersion:        "v0.1.0",
		ProtocolVersion:      sdkcollector.ProtocolVersionV1Alpha4,
		ContentPolicyPattern: contentpolicy.DefaultContentStorePathPattern,
		ContentPolicyDigest:  contentpolicy.DefaultContentStorePathPatternDigest,
	}
	switch mode {
	case "bad-protocol":
		info.ProtocolVersion = sdkcollector.ProtocolVersionV1Alpha3
	case "bad-digest":
		info.ContentPolicyDigest = "0000000000000000000000000000000000000000000000000000000000000000"
	case "bad-json":
		_, _ = os.Stdout.WriteString("{not-json")
		return
	}
	_ = json.NewEncoder(os.Stdout).Encode(info)
}

func runHelperCollect(mode string, args []string) {
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	handler := func(ctx context.Context, req sdkcollector.Request, emitter *stream.Emitter) (stream.Terminal, error) {
		switch mode {
		case "unchanged":
			_ = emitter.EmitStatus(sdkcollector.Status{Class: sdkcollector.StatusComplete})
			return stream.Terminal{
				ProtocolVersion: sdkcollector.ProtocolVersionV1Alpha4,
				State:           sdkcollector.ResultUnchanged,
				Claim:           req.Claim,
				Generation:      sdkcollector.Generation{ID: req.Claim.GenerationID, ObservedAt: now, FreshnessHint: "hint-unchanged"},
				Metadata: map[string]any{
					"preparse_decision":     "skipped",
					"content_policy_digest": contentpolicy.DefaultContentStorePathPatternDigest,
				},
			}, nil
		case "retryable":
			_ = emitter.EmitStatus(sdkcollector.Status{
				Class:             sdkcollector.StatusFailure,
				FailureClass:      "workspace_prepare_failed",
				RetryAfterSeconds: 30,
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
		case "claim-mismatch":
			badClaim := req.Claim
			badClaim.GenerationID = "gen-wrong"
			_ = emitter.EmitStatus(sdkcollector.Status{Class: sdkcollector.StatusComplete})
			return stream.Terminal{
				ProtocolVersion: sdkcollector.ProtocolVersionV1Alpha4,
				State:           sdkcollector.ResultComplete,
				Claim:           badClaim,
				Generation:      sdkcollector.Generation{ID: badClaim.GenerationID, ObservedAt: now},
			}, nil
		case "bad-fact-kind":
			_ = emitter.EmitFact(sdkcollector.Fact{
				Kind:             "undeclared.kind",
				SchemaVersion:    "1.0.0",
				StableKey:        "k1",
				SourceConfidence: sdkcollector.SourceConfidenceObserved,
				ObservedAt:       now,
				SourceRef: sdkcollector.SourceRef{
					SourceSystem: req.Claim.SourceSystem,
					ScopeID:      req.Claim.Scope.ID,
					GenerationID: req.Claim.GenerationID,
					FactKey:      "k1",
					URI:          "git://repo/main.go",
					RecordID:     "k1",
				},
				Payload: map[string]any{"ok": true},
			})
			_ = emitter.EmitStatus(sdkcollector.Status{Class: sdkcollector.StatusComplete, FactCount: 1})
			return stream.Terminal{
				ProtocolVersion: sdkcollector.ProtocolVersionV1Alpha4,
				State:           sdkcollector.ResultComplete,
				Claim:           req.Claim,
				Generation:      sdkcollector.Generation{ID: req.Claim.GenerationID, ObservedAt: now},
			}, nil
		default:
			if strings.Contains(strings.Join(args, " "), "ghp_supersecret") {
				return stream.Terminal{}, errors.New("credential leaked into argv")
			}
			for _, envEntry := range os.Environ() {
				if strings.Contains(envEntry, "ghp_supersecret") {
					return stream.Terminal{}, errors.New("credential leaked into env")
				}
			}
			creds, _ := req.Config["credentials"].(map[string]any)
			hasCredToken := creds != nil && creds["token"] == "ghp_supersecret"
			traceparent, _ := req.Config["traceparent"].(string)

			_ = emitter.EmitStatus(sdkcollector.Status{Class: sdkcollector.StatusProgress})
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
				Payload: map[string]any{
					"repo_id":          "repository:r_test",
					"saw_stdin_creds":  hasCredToken,
					"saw_traceparent":  traceparent,
					"stream_drop_mode": mode == "stream-dropped",
				},
			})
			_ = emitter.EmitFact(sdkcollector.Fact{
				Kind:             "file",
				SchemaVersion:    "1.0.0",
				StableKey:        "file:r_test:main.go",
				SourceConfidence: sdkcollector.SourceConfidenceObserved,
				ObservedAt:       now,
				SourceRef: sdkcollector.SourceRef{
					SourceSystem: req.Claim.SourceSystem,
					ScopeID:      req.Claim.Scope.ID,
					GenerationID: req.Claim.GenerationID,
					FactKey:      "file:r_test:main.go",
					URI:          "git://repository-r_test/main.go",
					RecordID:     "file:r_test:main.go",
				},
				Payload: map[string]any{"relative_path": "main.go"},
			})
			_ = emitter.EmitStatus(sdkcollector.Status{Class: sdkcollector.StatusComplete, FactCount: 2})
			meta := map[string]any{
				"source_commit_sha":     "abc1234",
				"preparse_identity":     "preparse:v2:test",
				"content_policy_digest": contentpolicy.DefaultContentStorePathPatternDigest,
			}
			if mode == "stream-dropped" {
				meta["stream_dropped"] = true
				meta["stream_dropped_paths"] = []string{"broken.go"}
				meta["preparse_identity"] = ""
			}
			return stream.Terminal{
				ProtocolVersion: sdkcollector.ProtocolVersionV1Alpha4,
				State:           sdkcollector.ResultComplete,
				Claim:           req.Claim,
				Generation:      sdkcollector.Generation{ID: req.Claim.GenerationID, ObservedAt: now, FreshnessHint: "hint-complete"},
				Metadata:        meta,
			}, nil
		}
	}
	if err := stream.Run(context.Background(), os.Stdin, os.Stdout, handler, stream.RunOptions{
		MaxRequestBytes: stream.DefaultMaxRequestBytes,
		MaxFrameBytes:   DefaultMaxFrameBytes,
	}); err != nil {
		_, _ = os.Stderr.WriteString(err.Error() + "\n")
		os.Exit(1)
	}
}
