// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package git

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/parser"
)

// TestFileGraphIDStableThroughSymlinkedCheckoutRoot snapshots one repository
// twice: once through its direct path and once through a symlink that points
// at the same directory (the macOS /var -> /private/var shape from #7998).
// The file fact graph_id values must be identical either way: they key on
// the repository id and the path inside the repository, never on how the
// checkout directory was spelled.
func TestFileGraphIDStableThroughSymlinkedCheckoutRoot(t *testing.T) {
	t.Parallel()
	realDir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatalf("resolve temp root: %v", err)
	}
	body := "def handler():\n    pass\n"
	if err := os.WriteFile(filepath.Join(realDir, "app.py"), []byte(body), 0o600); err != nil {
		t.Fatalf("write app.py: %v", err)
	}
	// Accept-leg pin (#8046 review): a substring ".." check trips on this
	// legitimate name, while the segment check below must let it through.
	if err := os.WriteFile(filepath.Join(realDir, "a..b.py"), []byte(body), 0o600); err != nil {
		t.Fatalf("write a..b.py: %v", err)
	}
	linkedDir := filepath.Join(filepath.Dir(realDir), "linked-checkout")
	if err := os.Symlink(realDir, linkedDir); err != nil {
		t.Fatalf("symlink checkout: %v", err)
	}

	engine, err := parser.DefaultEngine()
	if err != nil {
		t.Fatalf("DefaultEngine: %v", err)
	}
	snapshotter := NativeRepositorySnapshotter{Engine: engine}
	observedAt := time.Date(2026, time.October, 12, 0, 0, 0, 0, time.UTC)

	directSnapshot, err := snapshotter.SnapshotRepository(context.Background(), SelectedRepository{RepoPath: realDir})
	if err != nil {
		t.Fatalf("snapshot direct path: %v", err)
	}
	linkedSnapshot, err := snapshotter.SnapshotRepository(context.Background(), SelectedRepository{RepoPath: linkedDir})
	if err != nil {
		t.Fatalf("snapshot symlinked path: %v", err)
	}

	// buildStreamingGeneration takes the repository path the caller used to
	// reach the checkout, while the snapshot file paths come from discovery
	// (symlink-resolved). The symlinked spelling is the production shape:
	// source_processing passes repository.RepoPath through unresolved.
	directFacts := drainFactChannel(buildStreamingGeneration(
		realDir, testCollectorRepositoryMetadata(realDir), "run-direct",
		observedAt, directSnapshot, false, "").Facts)
	linkedFacts := drainFactChannel(buildStreamingGeneration(
		linkedDir, testCollectorRepositoryMetadata(linkedDir), "run-linked",
		observedAt, linkedSnapshot, false, "").Facts)

	directIDs := sortedFileGraphIDs(t, directFacts)
	linkedIDs := sortedFileGraphIDs(t, linkedFacts)
	if len(directIDs) == 0 {
		t.Fatalf("direct snapshot emitted no file facts")
	}
	for _, id := range linkedIDs {
		// The graph id is repoID + ":" + relativePath (#8077). A parent
		// escape is a ".." path segment in the relative portion. A bare
		// substring check also trips on legitimate names like "a..b.py",
		// while wrapping the whole id in slashes misses the leading
		// "repoID:../" shape from #7998 (the ".." follows a colon, not a
		// slash). Cut the known test repo prefix first so an unexpected id
		// shape fails loudly instead of passing silently.
		relative, ok := strings.CutPrefix(id, "repository:r_12345678:")
		if !ok {
			t.Fatalf("file graph_id has unexpected shape: %q (all: %q)", id, linkedIDs)
		}
		if slices.Contains(strings.Split(relative, "/"), "..") {
			t.Fatalf("symlinked checkout emitted file graph_id with ../ segment: %q (all: %q)", id, linkedIDs)
		}
	}
	if strings.Join(directIDs, "\n") != strings.Join(linkedIDs, "\n") {
		t.Fatalf("file graph_ids differ by checkout spelling:\ndirect %q\nlinked %q", directIDs, linkedIDs)
	}
}

func sortedFileGraphIDs(t *testing.T, envelopes []facts.Envelope) []string {
	t.Helper()
	var ids []string
	for _, envelope := range envelopes {
		if envelope.FactKind != "file" {
			continue
		}
		id, _ := envelope.Payload["graph_id"].(string)
		if id == "" {
			t.Fatalf("file fact without graph_id: %+v", envelope)
		}
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// TestInRepoSymlinkPreservesFileFactsAndAvoidsStreamDrop proves that admitted
// in-repo symlinks (such as Terraform environment directories symlinking a
// shared .tf file) emit distinct file, content, and content_entity facts at
// each link's own relative path and match the runtime handoff map without
// marking the generation stream_dropped (#11829).
func TestInRepoSymlinkPreservesFileFactsAndAvoidsStreamDrop(t *testing.T) {
	t.Parallel()
	realDir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatalf("resolve temp root: %v", err)
	}

	tfBody := `terraform {
  required_version = ">= 1.6.0"
}

resource "aws_s3_bucket" "shared_logs" {
  bucket = "example-shared-logs"
}
`
	sharedFile := filepath.Join(realDir, "shared", "resources.tf")
	writeCollectorTestFile(t, sharedFile, tfBody)
	mustSymlink(t, filepath.Join("..", "..", "shared", "resources.tf"), filepath.Join(realDir, "environments", "env-a", "resources.tf"))
	mustSymlink(t, filepath.Join("..", "..", "shared", "resources.tf"), filepath.Join(realDir, "environments", "env-b", "resources.tf"))

	linkedDir := filepath.Join(filepath.Dir(realDir), "linked-iac-checkout")
	if err := os.Symlink(realDir, linkedDir); err != nil {
		t.Fatalf("symlink checkout: %v", err)
	}

	engine, err := parser.DefaultEngine()
	if err != nil {
		t.Fatalf("DefaultEngine: %v", err)
	}
	snapshotter := NativeRepositorySnapshotter{Engine: engine}
	observedAt := time.Date(2026, time.October, 12, 0, 0, 0, 0, time.UTC)
	wantPaths := []string{
		"environments/env-a/resources.tf",
		"environments/env-b/resources.tf",
		"shared/resources.tf",
	}

	for _, tc := range []struct {
		name     string
		repoRoot string
	}{
		{name: "direct checkout root", repoRoot: realDir},
		{name: "symlinked checkout root", repoRoot: linkedDir},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			snapshot, err := snapshotter.SnapshotRepository(context.Background(), SelectedRepository{RepoPath: tc.repoRoot})
			if err != nil {
				t.Fatalf("SnapshotRepository(%q): %v", tc.repoRoot, err)
			}

			collected := buildStreamingGeneration(
				tc.repoRoot,
				testCollectorRepositoryMetadata(tc.repoRoot),
				"run-symlink-iac",
				observedAt,
				snapshot,
				false,
				"",
			)
			envelopes := drainFactChannel(collected.Facts)

			var filePaths []string
			seenFileKeys := map[string]int{}
			var contentPaths []string
			entityPathSet := map[string]struct{}{}
			for _, env := range envelopes {
				switch env.FactKind {
				case "file":
					rel, _ := env.Payload["relative_path"].(string)
					filePaths = append(filePaths, rel)
					seenFileKeys[env.StableFactKey]++
				case "content":
					rel, _ := env.Payload["content_path"].(string)
					contentPaths = append(contentPaths, rel)
				case "content_entity":
					rel, _ := env.Payload["relative_path"].(string)
					if rel != "" {
						entityPathSet[rel] = struct{}{}
					}
				}
			}
			sort.Strings(filePaths)
			sort.Strings(contentPaths)
			entityPaths := make([]string, 0, len(entityPathSet))
			for rel := range entityPathSet {
				entityPaths = append(entityPaths, rel)
			}
			sort.Strings(entityPaths)

			if !slices.Equal(filePaths, wantPaths) {
				t.Errorf("file fact relative_paths = %q, want %q", filePaths, wantPaths)
			}
			for key, count := range seenFileKeys {
				if count != 1 {
					t.Errorf("duplicate file StableFactKey %q emitted %d times", key, count)
				}
			}
			if !slices.Equal(contentPaths, wantPaths) {
				t.Errorf("content fact content_paths = %q, want %q", contentPaths, wantPaths)
			}
			if !slices.Equal(entityPaths, wantPaths) {
				t.Errorf("content_entity fact relative_paths = %q, want %q", entityPaths, wantPaths)
			}
			if collected.Generation.PreparseIdentityDropped.Load() {
				t.Errorf("PreparseIdentityDropped = true, want false (dropped_paths=%q)", collected.Generation.PreparseIdentityDroppedPaths.Sorted())
			}
			if dropped := collected.Generation.PreparseIdentityDroppedPaths.Sorted(); len(dropped) > 0 {
				t.Errorf("PreparseIdentityDroppedPaths = %q, want empty", dropped)
			}
		})
	}
}
