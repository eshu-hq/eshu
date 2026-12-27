// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package githost

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/collector"
	"github.com/eshu-hq/eshu/go/internal/collector/gitsatellite"
	"github.com/eshu-hq/eshu/go/internal/facts"
)

type staticSelector struct {
	batch SelectionBatch
	err   error
}

func (s staticSelector) SelectRepositories(context.Context) (SelectionBatch, error) {
	return s.batch, s.err
}

type fakeSatellite struct {
	readyErr   error
	readyCalls atomic.Int64
	streamReqs []gitsatellite.CollectRequest
	streamErr  error
}

func (f *fakeSatellite) VerifyReadiness(context.Context) (gitsatellite.VersionInfo, error) {
	f.readyCalls.Add(1)
	if f.readyErr != nil {
		return gitsatellite.VersionInfo{}, f.readyErr
	}
	return gitsatellite.VersionInfo{Version: "0.1.0", ProtocolVersion: "collector-sdk/v1alpha4"}, nil
}

func (f *fakeSatellite) StreamRepository(_ context.Context, req gitsatellite.CollectRequest) (collector.CollectedGeneration, error) {
	f.streamReqs = append(f.streamReqs, req)
	if f.streamErr != nil {
		return collector.CollectedGeneration{}, f.streamErr
	}
	if req.OnTerminal != nil {
		req.OnTerminal(gitsatellite.TerminalMetadata{FactCount: 1, FreshnessHint: "hint-1"})
	}
	return collector.FactsFromSlice(req.Scope, req.Generation, []facts.Envelope{
		{
			FactID:        "f1",
			ScopeID:       req.Scope.ScopeID,
			GenerationID:  req.Generation.GenerationID,
			FactKind:      "repository",
			StableFactKey: "repository:r1",
		},
	}), nil
}

func TestGitSourceVerifiesSatelliteReadinessOnceAndStreamsGenerations(t *testing.T) {
	t.Parallel()

	repoDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(repoDir, "main.go"), []byte("package main\n"), 0o600); err != nil {
		t.Fatalf("write main.go: %v", err)
	}

	sat := &fakeSatellite{}
	source := &GitSource{
		Component: "collector-git",
		Selector: staticSelector{
			batch: SelectionBatch{
				ObservedAt: time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC),
				Repositories: []SelectedRepository{
					{
						RepoPath:        repoDir,
						RemoteURL:       "https://github.com/acme/demo.git",
						DisplayName:     "demo",
						SourceCommitSHA: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
					},
				},
			},
		},
		Satellite: sat,
		SnapshotOptions: SatelliteOptions{
			EmitDataflow: true,
			ParseWorkers: 2,
			SCIP:         SnapshotSCIPConfig{Enabled: true, Languages: []string{"go"}},
		},
		SnapshotWorkers: 1,
	}

	gen, ok, err := source.Next(context.Background())
	if err != nil || !ok {
		t.Fatalf("Next(1) = (ok=%v, err=%v), want (true, nil)", ok, err)
	}
	var count int
	for range gen.Facts {
		count++
	}
	if count != 1 {
		t.Fatalf("fact count = %d, want 1", count)
	}
	if _, ok, err := source.Next(context.Background()); err != nil || ok {
		t.Fatalf("Next(2) = (ok=%v, err=%v), want (false, nil)", ok, err)
	}
	if sat.readyCalls.Load() != 1 {
		t.Fatalf("VerifyReadiness calls = %d, want 1", sat.readyCalls.Load())
	}
	if len(sat.streamReqs) != 1 || !sat.streamReqs[0].EmitDataflow || !sat.streamReqs[0].SCIPEnabled {
		t.Fatalf("satellite request did not forward snapshot options: %+v", sat.streamReqs)
	}
}

func TestGitSourceFailsClosedOnSatelliteReadinessFailure(t *testing.T) {
	t.Parallel()

	repoDir := t.TempDir()
	sat := &fakeSatellite{readyErr: errors.New("protocol mismatch")}
	source := &GitSource{
		Component: "collector-git",
		Selector: staticSelector{
			batch: SelectionBatch{
				ObservedAt:   time.Now().UTC(),
				Repositories: []SelectedRepository{{RepoPath: repoDir}},
			},
		},
		Satellite: sat,
	}

	_, ok, err := source.Next(context.Background())
	if err == nil || ok {
		t.Fatalf("Next() = (ok=%v, err=%v), want readiness failure", ok, err)
	}
}

func TestDiscoverFilesystemRepositoryIDsFindsRepos(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	repoA := filepath.Join(root, "acme", "service-a")
	if err := os.MkdirAll(filepath.Join(repoA, ".git"), 0o750); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	ids, err := DiscoverFilesystemRepositoryIDs(root)
	if err != nil {
		t.Fatalf("DiscoverFilesystemRepositoryIDs error = %v", err)
	}
	if len(ids) != 1 || ids[0] != "acme/service-a" {
		t.Fatalf("DiscoverFilesystemRepositoryIDs = %v, want [acme/service-a]", ids)
	}
}
