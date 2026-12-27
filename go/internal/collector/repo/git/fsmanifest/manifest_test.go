// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package fsmanifest

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestSaveAndLoadRepoManifestRoundTripAndCorruptionFallback(t *testing.T) {
	t.Parallel()

	reposDir := t.TempDir()
	want := RepoManifest{
		FilesystemRoot:   "/workspace/root",
		FilesystemDirect: false,
		RepoID:           "eshu-hq/service-a",
		SourceRoot:       "/workspace/root/eshu-hq/service-a",
		HeadCommitSHA:    "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		IgnoreDigest:     "digest-1",
		Files: map[string]FileEntry{
			"main.go": {Size: 42, MtimeUnixNano: 123456789, SHA256: "deadbeef"},
		},
	}

	if err := SaveRepoManifest(reposDir, want); err != nil {
		t.Fatalf("SaveRepoManifest() error = %v", err)
	}
	got, ok, err := LoadRepoManifest(reposDir, want.RepoID)
	if err != nil || !ok {
		t.Fatalf("LoadRepoManifest() = (%+v, %v, %v), want ok", got, ok, err)
	}
	if got.Version != SchemaVersion || got.HeadCommitSHA != want.HeadCommitSHA || got.Files["main.go"] != want.Files["main.go"] {
		t.Fatalf("loaded manifest = %+v, want %+v", got, want)
	}

	// Corrupt JSON falls back cleanly without error.
	if err := os.WriteFile(ManifestPath(reposDir, want.RepoID), []byte("{corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := LoadRepoManifest(reposDir, want.RepoID); err != nil || ok {
		t.Fatalf("corrupt LoadRepoManifest() = (ok=%v, err=%v), want (false, nil)", ok, err)
	}

	// Wrong schema version falls back cleanly without error.
	if err := os.WriteFile(ManifestPath(reposDir, want.RepoID), []byte(`{"version":99}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := LoadRepoManifest(reposDir, want.RepoID); err != nil || ok {
		t.Fatalf("wrong-version LoadRepoManifest() = (ok=%v, err=%v), want (false, nil)", ok, err)
	}
}

func TestDiffObservedFilesStatFirstMtimeRefreshAndHalfThreshold(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	write := func(rel, body string) ObservedFile {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		info, err := os.Stat(full)
		if err != nil {
			t.Fatal(err)
		}
		return ObservedFile{AbsPath: full, Size: info.Size(), MtimeUnixNano: info.ModTime().UnixNano()}
	}

	observed := map[string]ObservedFile{
		"a.go": write("a.go", "package p\nfunc a() {}\n"),
		"b.go": write("b.go", "package p\nfunc b() {}\n"),
		"c.go": write("c.go", "package p\nfunc c() {}\n"),
		"d.go": write("d.go", "package p\nfunc d() {}\n"),
	}
	opts := DiffOptions{
		FilesystemRoot: root,
		RepoID:         ".",
		SourceRoot:     root,
		IgnoreDigest:   "ign-1",
	}

	// Initial full sync (nil prior).
	first, err := DiffObservedFiles(nil, observed, opts)
	if err != nil {
		t.Fatalf("initial DiffObservedFiles() error = %v", err)
	}
	if !first.FallbackToFull || first.HashedCount != 4 {
		t.Fatalf("first diff = fallback=%v hashed=%d, want true, 4", first.FallbackToFull, first.HashedCount)
	}

	// Unchanged poll: zero files hashed.
	unchanged, err := DiffObservedFiles(&first.Manifest, observed, opts)
	if err != nil {
		t.Fatalf("unchanged DiffObservedFiles() error = %v", err)
	}
	if unchanged.FallbackToFull || unchanged.HashedCount != 0 || len(unchanged.ChangedRelPaths) != 0 || len(unchanged.DeletedRelPaths) != 0 {
		t.Fatalf("unchanged diff = %+v, want zero changes and zero hashes", unchanged)
	}

	// Touch mtime on a.go without changing bytes: 1 file hashed, mtime refreshed, NOT changed.
	later := time.Now().Add(2 * time.Second)
	if err := os.Chtimes(observed["a.go"].AbsPath, later, later); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(observed["a.go"].AbsPath)
	if err != nil {
		t.Fatal(err)
	}
	observed["a.go"] = ObservedFile{AbsPath: observed["a.go"].AbsPath, Size: info.Size(), MtimeUnixNano: info.ModTime().UnixNano()}

	touched, err := DiffObservedFiles(&first.Manifest, observed, opts)
	if err != nil {
		t.Fatalf("mtime-only DiffObservedFiles() error = %v", err)
	}
	if touched.FallbackToFull || !touched.MtimeRefreshed || touched.HashedCount != 1 || len(touched.ChangedRelPaths) != 0 {
		t.Fatalf("mtime-only diff = %+v, want MtimeRefreshed=true, HashedCount=1, Changed=0", touched)
	}

	// Modify 1 file (1/4 < 0.5): incremental delta with only 1 file hashed.
	observed["b.go"] = write("b.go", "package p\nfunc b2() {}\n")
	oneEdit, err := DiffObservedFiles(&touched.Manifest, observed, opts)
	if err != nil {
		t.Fatalf("one-edit DiffObservedFiles() error = %v", err)
	}
	if oneEdit.FallbackToFull || oneEdit.HashedCount != 1 || !slices.Equal(oneEdit.ChangedRelPaths, []string{"b.go"}) || len(oneEdit.DeletedRelPaths) != 0 {
		t.Fatalf("one-edit diff = %+v, want Changed=[b.go] HashedCount=1", oneEdit)
	}

	// Delete 1 file + modify 1 file (2/4 >= 0.5): 50% threshold triggers full fallback.
	delete(observed, "c.go")
	observed["d.go"] = write("d.go", "package p\nfunc d2() {}\n")
	halfChurn, err := DiffObservedFiles(&oneEdit.Manifest, observed, opts)
	if err != nil {
		t.Fatalf("half-churn DiffObservedFiles() error = %v", err)
	}
	if !halfChurn.FallbackToFull || halfChurn.FallbackReason != "delta_exceeds_base_half" {
		t.Fatalf("half-churn diff = fallback=%v reason=%q, want true, delta_exceeds_base_half", halfChurn.FallbackToFull, halfChurn.FallbackReason)
	}

	// Ignore digest change triggers full fallback.
	optsChangedIgnore := opts
	optsChangedIgnore.IgnoreDigest = "ign-2"
	ignDiff, err := DiffObservedFiles(&oneEdit.Manifest, observed, optsChangedIgnore)
	if err != nil {
		t.Fatalf("ignore-change DiffObservedFiles() error = %v", err)
	}
	if !ignDiff.FallbackToFull || ignDiff.FallbackReason != "ignore_rules_changed" {
		t.Fatalf("ignore-change diff = fallback=%v reason=%q, want true, ignore_rules_changed", ignDiff.FallbackToFull, ignDiff.FallbackReason)
	}
}

func TestUpdateDiscoveredReposDigestAndLegacyCleanup(t *testing.T) {
	t.Parallel()

	reposDir := t.TempDir()
	fsRoot := t.TempDir()

	changed, err := UpdateDiscoveredReposDigest(reposDir, fsRoot, []string{"b", "a"}, false)
	if err != nil || !changed {
		t.Fatalf("first UpdateDiscoveredReposDigest() = (%v, %v), want (true, nil)", changed, err)
	}
	// Order-independent and deduplicated -> unchanged.
	changed, err = UpdateDiscoveredReposDigest(reposDir, fsRoot, []string{"a", "b", "a"}, false)
	if err != nil || changed {
		t.Fatalf("second UpdateDiscoveredReposDigest() = (%v, %v), want (false, nil)", changed, err)
	}
	// Adding a repo flips changed=true.
	changed, err = UpdateDiscoveredReposDigest(reposDir, fsRoot, []string{"a", "b", "c"}, false)
	if err != nil || !changed {
		t.Fatalf("third UpdateDiscoveredReposDigest() = (%v, %v), want (true, nil)", changed, err)
	}

	// Legacy fixture manifest removal.
	legacyPath := filepath.Join(reposDir, LegacyFixtureManifestName)
	if err := os.WriteFile(legacyPath, []byte("legacy"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := RemoveLegacyFixtureManifest(reposDir); err != nil {
		t.Fatalf("RemoveLegacyFixtureManifest() error = %v", err)
	}
	if _, err := os.Stat(legacyPath); !os.IsNotExist(err) {
		t.Fatalf("legacy fixture manifest still exists: err=%v", err)
	}
}

func TestRemoveStaleRepoDirsAndPruneEmptyParentDirs(t *testing.T) {
	t.Parallel()

	reposDir := t.TempDir()
	mkfile := func(rel string) string {
		full := filepath.Join(reposDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		return full
	}

	keep := mkfile("org/keep/main.go")
	staleSibling := mkfile("org/stale/main.go")
	staleOrg := mkfile("old-org/repo/main.go")
	keepMeta := mkfile(".eshu-fs-manifest.v2/abc.json")
	keepIgnore := mkfile(".eshuignore")

	removed, err := RemoveStaleRepoDirs(reposDir, []string{"org/keep"})
	if err != nil || !removed {
		t.Fatalf("RemoveStaleRepoDirs() = (%v, %v), want (true, nil)", removed, err)
	}
	for _, wantPresent := range []string{keep, keepMeta, keepIgnore} {
		if _, err := os.Stat(wantPresent); err != nil {
			t.Fatalf("expected path %q to remain: %v", wantPresent, err)
		}
	}
	for _, wantGone := range []string{staleSibling, staleOrg} {
		if _, err := os.Stat(wantGone); !os.IsNotExist(err) {
			t.Fatalf("expected stale path %q removed, stat err = %v", wantGone, err)
		}
	}

	// PruneEmptyParentDirs stops at repo root.
	repoRoot := filepath.Join(reposDir, "org", "keep")
	deepFile := filepath.Join(repoRoot, "a", "b", "c.go")
	if err := os.MkdirAll(filepath.Dir(deepFile), 0o750); err != nil {
		t.Fatal(err)
	}
	PruneEmptyParentDirs(repoRoot, deepFile)
	if _, err := os.Stat(filepath.Join(repoRoot, "a")); !os.IsNotExist(err) {
		t.Fatalf("expected emptied dir a/ pruned, stat err = %v", err)
	}
	if _, err := os.Stat(repoRoot); err != nil {
		t.Fatalf("stopRoot %q should never be removed: %v", repoRoot, err)
	}
}

func TestDiffObservedFilesHashErrorFallsBackWithoutDeleting(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	write := func(rel, body string) ObservedFile {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		info, err := os.Stat(full)
		if err != nil {
			t.Fatal(err)
		}
		return ObservedFile{AbsPath: full, Size: info.Size(), MtimeUnixNano: info.ModTime().UnixNano()}
	}

	observed := map[string]ObservedFile{
		"a.go": write("a.go", "package p\nfunc a() {}\n"),
		"b.go": write("b.go", "package p\nfunc b() {}\n"),
		"c.go": write("c.go", "package p\nfunc c() {}\n"),
		"d.go": write("d.go", "package p\nfunc d() {}\n"),
	}
	opts := DiffOptions{
		FilesystemRoot: root,
		RepoID:         ".",
		SourceRoot:     root,
		IgnoreDigest:   "ign-1",
	}

	first, err := DiffObservedFiles(nil, observed, opts)
	if err != nil {
		t.Fatalf("initial DiffObservedFiles() error = %v", err)
	}

	// Touch a.go so stat-first diff must re-hash it, then inject a read error.
	later := time.Now().Add(2 * time.Second)
	if err := os.Chtimes(observed["a.go"].AbsPath, later, later); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(observed["a.go"].AbsPath)
	if err != nil {
		t.Fatal(err)
	}
	observed["a.go"] = ObservedFile{AbsPath: observed["a.go"].AbsPath, Size: info.Size(), MtimeUnixNano: info.ModTime().UnixNano()}

	failingOpts := opts
	failingOpts.HashFile = func(relPath, absPath string) (string, error) {
		if relPath == "a.go" {
			return "", errors.Join(os.ErrPermission, errors.New("injected read failure"))
		}
		return HashFileSHA256(absPath)
	}
	got, err := DiffObservedFiles(&first.Manifest, observed, failingOpts)
	if err != nil {
		t.Fatalf("DiffObservedFiles() error = %v", err)
	}
	if len(got.DeletedRelPaths) != 0 {
		t.Fatalf("DeletedRelPaths = %v, want empty on hash error", got.DeletedRelPaths)
	}
	if len(got.ChangedRelPaths) != 0 {
		t.Fatalf("ChangedRelPaths = %v, want empty on hash error fallback", got.ChangedRelPaths)
	}
	if !got.FallbackToFull || got.FallbackReason != "hash_read_error" {
		t.Fatalf("fallback = (%v, %q), want (true, %q)", got.FallbackToFull, got.FallbackReason, "hash_read_error")
	}

	// Positive pair: genuine deletion without hash errors produces DeletedRelPaths.
	delete(observed, "d.go")
	positive, err := DiffObservedFiles(&first.Manifest, observed, opts)
	if err != nil {
		t.Fatalf("positive DiffObservedFiles() error = %v", err)
	}
	if positive.FallbackToFull || !slices.Equal(positive.DeletedRelPaths, []string{"d.go"}) {
		t.Fatalf("positive diff = (fallback=%v, deleted=%v), want (false, [d.go])", positive.FallbackToFull, positive.DeletedRelPaths)
	}
}
