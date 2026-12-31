// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package corpus

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func repoRootForTest(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("failed to locate test source path")
	}
	// go/tools/internal/e2e/corpus/corpus_test.go -> repo root is 5 levels up.
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", "..", "..", "..", ".."))
}

func TestVerifyAndBuildUpdateAndVerifyRoundTrip(t *testing.T) {
	repoRoot := repoRootForTest(t)
	tmpDir := t.TempDir()
	manifestPath := filepath.Join(tmpDir, "fixture-manifest.json")
	stageDirA := filepath.Join(tmpDir, "stage-a")
	stageDirB := filepath.Join(tmpDir, "stage-b")

	// Controlled update writes the manifest.
	first, err := VerifyAndBuild(BuildOptions{
		RepoRoot:       repoRoot,
		ManifestPath:   manifestPath,
		StageDir:       stageDirA,
		UpdateManifest: true,
	})
	if err != nil {
		t.Fatalf("VerifyAndBuild(update) failed: %v", err)
	}
	if len(first.Manifest.GitRepositories) != len(defaultRepoFixtures) {
		t.Fatalf("got %d git repos, want %d", len(first.Manifest.GitRepositories), len(defaultRepoFixtures))
	}
	if len(first.Manifest.FixturePackGroups) != len(defaultFixturePackGroups) {
		t.Fatalf("got %d fixturepack groups, want %d", len(first.Manifest.FixturePackGroups), len(defaultFixturePackGroups))
	}
	if first.Manifest.SyntheticGCP.FactCount == 0 {
		t.Fatal("expected non-zero synthetic GCP fact count")
	}
	if len(first.Generations) == 0 {
		t.Fatal("expected non-empty combined generations")
	}

	// Normal verification succeeds and produces identical Git HEAD SHAs.
	second, err := VerifyAndBuild(BuildOptions{
		RepoRoot:     repoRoot,
		ManifestPath: manifestPath,
		StageDir:     stageDirB,
	})
	if err != nil {
		t.Fatalf("VerifyAndBuild(verify) failed: %v", err)
	}
	for name, shaA := range first.RepoHeadSHAs {
		shaB := second.RepoHeadSHAs[name]
		if shaA == "" || shaA != shaB {
			t.Errorf("repo %q HEAD SHA not deterministic: %q vs %q", name, shaA, shaB)
		}
	}
}

func TestVerifyAndBuildFailsClosedOnTamperedDigest(t *testing.T) {
	repoRoot := repoRootForTest(t)
	tmpDir := t.TempDir()
	manifestPath := filepath.Join(tmpDir, "fixture-manifest.json")

	built, err := VerifyAndBuild(BuildOptions{
		RepoRoot:       repoRoot,
		ManifestPath:   manifestPath,
		UpdateManifest: true,
	})
	if err != nil {
		t.Fatalf("initial manifest build failed: %v", err)
	}

	cases := []struct {
		name   string
		mutate func(*Manifest)
	}{
		{
			name: "tampered_git_repo_digest",
			mutate: func(m *Manifest) {
				m.GitRepositories[0].TreeSHA256 = "0000000000000000000000000000000000000000000000000000000000000000"
			},
		},
		{
			name: "tampered_fixturepack_digest",
			mutate: func(m *Manifest) {
				m.FixturePackGroups[0].SHA256 = "1111111111111111111111111111111111111111111111111111111111111111"
			},
		},
		{
			name: "tampered_synthetic_gcp_digest",
			mutate: func(m *Manifest) {
				m.SyntheticGCP.SHA256 = "2222222222222222222222222222222222222222222222222222222222222222"
			},
		},
		{
			name: "tampered_synthetic_gcp_seed",
			mutate: func(m *Manifest) {
				m.SyntheticGCP.Seed = 999999
			},
		},
		{
			name: "tampered_sdk_version",
			mutate: func(m *Manifest) {
				m.SDKFactschemaVersion = "v0.0.1-tampered"
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tampered := built.Manifest
			tampered.GitRepositories = append([]GitRepoPin(nil), built.Manifest.GitRepositories...)
			tampered.FixturePackGroups = append([]FixturePackGroupPin(nil), built.Manifest.FixturePackGroups...)
			tc.mutate(&tampered)

			path := filepath.Join(tmpDir, tc.name+".json")
			if err := WriteManifest(path, tampered); err != nil {
				t.Fatalf("write tampered manifest: %v", err)
			}

			_, err := VerifyAndBuild(BuildOptions{
				RepoRoot:     repoRoot,
				ManifestPath: path,
			})
			if !errors.Is(err, ErrDigestMismatch) {
				t.Fatalf("expected ErrDigestMismatch, got: %v", err)
			}
		})
	}
}

func TestVerifyAndBuildFailsClosedOnMissingManifest(t *testing.T) {
	repoRoot := repoRootForTest(t)
	_, err := VerifyAndBuild(BuildOptions{
		RepoRoot:     repoRoot,
		ManifestPath: filepath.Join(t.TempDir(), "does-not-exist.json"),
	})
	if err == nil || !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected os.ErrNotExist for missing manifest, got: %v", err)
	}
}

func TestSliceSourceSingleShotExhaustion(t *testing.T) {
	gens, _, err := buildFixturePackGenerations(defaultFixturePackGroups[:2])
	if err != nil {
		t.Fatalf("buildFixturePackGenerations failed: %v", err)
	}
	src := NewSliceSource(gens)
	ctx := context.Background()

	for i := 0; i < 2; i++ {
		_, ok, err := src.Next(ctx)
		if err != nil || !ok {
			t.Fatalf("call %d: got ok=%v err=%v, want ok=true err=nil", i, ok, err)
		}
	}
	for i := 0; i < 2; i++ {
		_, ok, err := src.Next(ctx)
		if err != nil || ok {
			t.Fatalf("post-drain call %d: got ok=%v err=%v, want ok=false err=nil", i, ok, err)
		}
	}
}
