// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package artifacts

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"reflect"
	"strings"
	"testing"

	contentartifacts "github.com/eshu-hq/eshu/go/internal/content/artifacts"
)

// TestDeriveMapsEveryStartupCheckResult feeds the real results of
// CheckEncoding and CheckFence into a Deriver and pins the outcome of each:
// every unsupported encoding result is encoding_unsupported, and every
// unsupported fence result, the failed catalog read (fence_check_failed)
// included, is fence_missing (decision record section 3.1, item 7). Neither
// sends a derive statement.
func TestDeriveMapsEveryStartupCheckResult(t *testing.T) {
	ctx := context.Background()
	utf8 := CheckEncoding(ctx, &encodingQueryer{value: "UTF8"}, nil)
	allFired := CheckFence(ctx, &fenceQueryer{rows: allFenceRows()}, nil)
	cases := []struct {
		name       string
		encoding   Encoding
		fence      Fence
		wantReason string
		want       Outcome
	}{
		{"encoding read failed", CheckEncoding(ctx, &encodingQueryer{err: errors.New("down")}, nil), allFired, ReasonEncodingCheckFailed, OutcomeEncodingUnsupported},
		{"encoding not UTF8", CheckEncoding(ctx, &encodingQueryer{value: "LATIN1"}, nil), allFired, ReasonEncodingUnsupported, OutcomeEncodingUnsupported},
		{"fence catalog read failed", utf8, CheckFence(ctx, &fenceQueryer{err: errors.New("down")}, nil), ReasonFenceCheckFailed, OutcomeFenceMissing},
		{"fence rows unreadable", utf8, CheckFence(ctx, &fenceQueryer{rows: allFenceRows(), rowsErr: errors.New("reset")}, nil), ReasonFenceCheckFailed, OutcomeFenceMissing},
		{"fence trigger absent", utf8, CheckFence(ctx, &fenceQueryer{rows: without("content_files_version_fence_delete")}, nil), ReasonVersionFenceMissing, OutcomeFenceMissing},
		{"fence trigger disabled", utf8, CheckFence(ctx, &fenceQueryer{rows: withEnabled("config_artifact_fence_pending_commit", "D")}, nil), ReasonVersionFenceMissing, OutcomeFenceMissing},
		{"fence trigger replica only", utf8, CheckFence(ctx, &fenceQueryer{rows: withEnabled("content_files_version_fence_insert", "R")}, nil), ReasonVersionFenceMissing, OutcomeFenceMissing},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if reason := tc.encoding.Reason + tc.fence.Reason; reason != tc.wantReason {
				t.Fatalf("check reasons = %q, want %q", reason, tc.wantReason)
			}
			fake := &deriveFakeDB{version: int64Ptr(1)}
			config := supportedConfig()
			config.Encoding, config.Fence = tc.encoding, tc.fence
			result := newTestDeriver(t, fake, config, rowsLoad(composeRow())).DeriveRepository(ctx, Request{RepoID: "repo-a", Trigger: TriggerWrite})
			if result.Outcome != tc.want || len(fake.statements()) != 0 {
				t.Fatalf("Outcome = %q with statements %v, want %q and none", result.Outcome, fake.statements(), tc.want)
			}
		})
	}
	fake := &deriveFakeDB{version: int64Ptr(1)}
	config := supportedConfig()
	config.Encoding, config.Fence = utf8, allFired
	if result := newTestDeriver(t, fake, config, rowsLoad(composeRow())).DeriveRepository(ctx, Request{RepoID: "repo-a", Trigger: TriggerWrite}); result.Outcome != OutcomeOK {
		t.Fatalf("supported checks: Outcome = %q, want ok", result.Outcome)
	}
}

// lockCalls returns the arguments of every repository-lock statement sent.
func lockCalls(t *testing.T, fake *deriveFakeDB) [][]any {
	t.Helper()
	fake.mu.Lock()
	defer fake.mu.Unlock()
	var out [][]any
	for _, call := range fake.calls {
		if call.sql == repoLockSQL {
			if !call.inTx {
				t.Fatal("repository lock taken outside a transaction")
			}
			out = append(out, call.args)
		}
	}
	return out
}

// TestDeriveWriteAndFailureRecordShareOneRepositoryLock: the successful write
// and the failure-only update take the repository lock through one helper,
// with one key string, 'config_artifact_paths:' || repo_id, so they contend
// on the same advisory lock.
func TestDeriveWriteAndFailureRecordShareOneRepositoryLock(t *testing.T) {
	const wantKey = "config_artifact_paths:repo-a"
	success := &deriveFakeDB{version: int64Ptr(2)}
	if result := newTestDeriver(t, success, supportedConfig(), rowsLoad(composeRow())).DeriveRepository(context.Background(), Request{RepoID: "repo-a", Trigger: TriggerWrite}); result.Outcome != OutcomeOK {
		t.Fatalf("success derive = %+v", result)
	}
	failure := &deriveFakeDB{version: int64Ptr(2)}
	failing := func(context.Context, contentartifacts.Reader, contentartifacts.Repository, []contentartifacts.File, bool, int) ([]map[string]any, contentartifacts.ReadStats, error) {
		return nil, contentartifacts.ReadStats{}, errFakeLoad
	}
	if result := newTestDeriver(t, failure, supportedConfig(), failing).DeriveRepository(context.Background(), Request{RepoID: "repo-a", Trigger: TriggerWrite}); !result.FailureRecorded {
		t.Fatalf("failing derive = %+v, want the failure recorded", result)
	}
	writeLocks, failureLocks := lockCalls(t, success), lockCalls(t, failure)
	if len(writeLocks) != 1 || len(failureLocks) != 1 {
		t.Fatalf("lock calls: write %v, failure %v; want one each", writeLocks, failureLocks)
	}
	if len(writeLocks[0]) != 1 || writeLocks[0][0] != wantKey {
		t.Fatalf("write lock args = %v, want [%q]", writeLocks[0], wantKey)
	}
	if len(failureLocks[0]) != 1 || failureLocks[0][0] != writeLocks[0][0] {
		t.Fatalf("failure lock args = %v, want the write's key %v", failureLocks[0], writeLocks[0])
	}
	if got := repoLockKey("repo-a"); got != wantKey {
		t.Fatalf("repoLockKey() = %q, want %q", got, wantKey)
	}
}

// guardCopyNote names the copy of the derive's load call that the extractor
// guard digests, so a failure here says what else must change.
const guardCopyNote = "the extractor guard in go/internal/content/artifacts copies these arguments " +
	"(version_digest_test.go deriveGuardRows); change both and bump ExtractorVersion"

// TestDeriveCallsLoadConfigPathsWithTheGuardArguments records the arguments
// the real Deriver passes to its step-2 load and pins them to the call the
// extractor guard digests: the repository id with no name, no supplied file
// list, and the whole-window allowance. It also pins that production wires
// contentartifacts.LoadConfigPaths, the function the guard calls. The guard
// pins the ListLimit and AllowanceWholeWindow constants; LoadConfigPaths reads
// ListLimit itself, so ListLimit is not a call argument. Without this test a
// derive that passed a smaller allowance, a name or a file list would store
// other rows than the pinned output while the guard stayed green.
func TestDeriveCallsLoadConfigPathsWithTheGuardArguments(t *testing.T) {
	production, err := NewDeriver(&deriveFakeDB{}, supportedConfig())
	if err != nil {
		t.Fatalf("NewDeriver() error = %v", err)
	}
	if got, want := reflect.ValueOf(production.load).Pointer(), reflect.ValueOf(contentartifacts.LoadConfigPaths).Pointer(); got != want {
		t.Fatalf("production load is not contentartifacts.LoadConfigPaths; %s", guardCopyNote)
	}

	type loadCall struct {
		reader      contentartifacts.Reader
		repo        contentartifacts.Repository
		files       []contentartifacts.File
		hasFileList bool
		allowance   int
	}
	var calls []loadCall
	record := func(_ context.Context, reader contentartifacts.Reader, repo contentartifacts.Repository, files []contentartifacts.File, hasFileList bool, allowance int) ([]map[string]any, contentartifacts.ReadStats, error) {
		calls = append(calls, loadCall{reader, repo, files, hasFileList, allowance})
		return []map[string]any{composeRow()}, contentartifacts.ReadStats{}, nil
	}
	fake := &deriveFakeDB{version: int64Ptr(1)}
	deriver := newTestDeriver(t, fake, supportedConfig(), record)
	if result := deriver.DeriveRepository(context.Background(), Request{RepoID: "repo-a", Trigger: TriggerWrite}); result.Outcome != OutcomeOK {
		t.Fatalf("DeriveRepository() = %+v, want ok", result)
	}
	if len(calls) != 1 {
		t.Fatalf("load calls = %d, want 1", len(calls))
	}
	call := calls[0]
	if call.reader != deriver.reader {
		t.Fatalf("load reader = %T, want the Deriver's content_files reader", call.reader)
	}
	if want := (contentartifacts.Repository{ID: "repo-a"}); call.repo != want {
		t.Fatalf("load repository = %+v, want %+v (id only, no name); %s", call.repo, want, guardCopyNote)
	}
	if call.files != nil || call.hasFileList {
		t.Fatalf("load files = %v, hasFileList = %v; want nil and false (the load lists the files itself); %s", call.files, call.hasFileList, guardCopyNote)
	}
	if call.allowance != contentartifacts.AllowanceWholeWindow {
		t.Fatalf("load allowance = %d, want contentartifacts.AllowanceWholeWindow (%d); %s", call.allowance, contentartifacts.AllowanceWholeWindow, guardCopyNote)
	}
}

func TestDeriveWarnsOnMalformedKustomizeYAML(t *testing.T) {
	var logBuf bytes.Buffer
	cfg := supportedConfig()
	cfg.Logger = slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelWarn}))

	loadWithErrors := func(context.Context, contentartifacts.Reader, contentartifacts.Repository, []contentartifacts.File, bool, int) ([]map[string]any, contentartifacts.ReadStats, error) {
		return []map[string]any{composeRow()}, contentartifacts.ReadStats{KustomizeYAMLDecodeErrors: 2}, nil
	}
	fake := &deriveFakeDB{version: int64Ptr(1)}
	result := newTestDeriver(t, fake, cfg, loadWithErrors).DeriveRepository(context.Background(), Request{RepoID: "repo-a", Trigger: TriggerRepair})
	if result.Outcome != OutcomeOK {
		t.Fatalf("DeriveRepository() outcome = %q, want ok", result.Outcome)
	}
	if result.Stats.KustomizeYAMLDecodeErrors != 2 {
		t.Fatalf("result.Stats.KustomizeYAMLDecodeErrors = %d, want 2", result.Stats.KustomizeYAMLDecodeErrors)
	}
	logged := logBuf.String()
	for _, want := range []string{
		"level=WARN",
		"config artifact derive skipped malformed kustomize yaml",
		"repo_id=repo-a",
		"trigger=repair",
		"failure_class=malformed_kustomize_yaml",
		"kustomize_yaml_decode_errors=2",
	} {
		if !strings.Contains(logged, want) {
			t.Fatalf("expected %q in warning log, got %q", want, logged)
		}
	}
}
