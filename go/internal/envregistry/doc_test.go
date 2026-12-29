// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package envregistry

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// envReferenceDirRelPath is the directory that holds the generated reference
// pages, relative to the repository root (the parent of the Go module root).
const envReferenceDirRelPath = "docs/public/reference"

// TestEnvRegistryReferenceDocUpToDate fails when any committed reference page
// (the index or a per-family page) drifts from the registry, when a generated
// page is missing, or when a stale file sits in the generated pages directory.
// Regenerate with:
//
//	bash scripts/generate-env-registry-doc.sh
func TestEnvRegistryReferenceDocUpToDate(t *testing.T) {
	refDir := filepath.Join(repositoryRoot(t), filepath.FromSlash(envReferenceDirRelPath))

	if os.Getenv("ESHU_UPDATE_ENV_DOC") != "" {
		if err := regenerateReference(refDir, Default().RenderPages); err != nil {
			t.Fatalf("regenerate reference: %v", err)
		}
		t.Logf("regenerated %s/%s and %s/%s/", envReferenceDirRelPath, IndexPagePath, envReferenceDirRelPath, PagesDir)
		return
	}

	pages, err := Default().RenderPages()
	if err != nil {
		t.Fatalf("render reference pages: %v", err)
	}
	for _, p := range pages {
		got, err := os.ReadFile(filepath.Join(refDir, filepath.FromSlash(p.Path)))
		if err != nil {
			t.Errorf("read %s/%s: %v (regenerate with bash scripts/generate-env-registry-doc.sh)", envReferenceDirRelPath, p.Path, err)
			continue
		}
		if string(got) != p.Content {
			t.Errorf("%s/%s is out of date; regenerate with bash scripts/generate-env-registry-doc.sh", envReferenceDirRelPath, p.Path)
		}
	}
	orphans, err := orphanedPages(refDir, pages)
	if err != nil {
		t.Fatalf("list generated pages dir: %v", err)
	}
	for _, orphan := range orphans {
		t.Errorf("%s/%s is not produced by the generator; regenerate with bash scripts/generate-env-registry-doc.sh to remove it", envReferenceDirRelPath, orphan)
	}
}

// TestReferenceRegenerationWritesNothingOnFailure pins the generator's
// all-or-nothing contract for every refusal class: when rendering fails, the
// reference directory (existing pages, stale pages, and the directory listing)
// is byte-for-byte what it was, so a failed regeneration never leaves a half
// updated reference behind.
func TestReferenceRegenerationWritesNothingOnFailure(t *testing.T) {
	t.Parallel()
	for _, tc := range renderFailureCases(t) {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			seed := map[string]string{
				IndexPagePath:                  "old index\n",
				PagesDir + "/api-and-auth.md":  "old page\n",
				PagesDir + "/leftover-page.md": "stale page\n",
			}
			for rel, body := range seed {
				path := filepath.Join(dir, filepath.FromSlash(rel))
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			before := snapshotDir(t, dir)

			err := regenerateReference(dir, func() ([]Page, error) { return tc.reg.renderPages(tc.layout, tc.lineCap) })
			if err == nil {
				t.Fatal("regenerateReference must fail")
			}
			if after := snapshotDir(t, dir); fmt.Sprint(after) != fmt.Sprint(before) {
				t.Fatalf("a failed regeneration changed the reference directory:\nbefore %v\nafter  %v", before, after)
			}
		})
	}
}

// TestReferenceRegenerationWritesAllPagesAndRemovesOrphans is the success half:
// a clean render writes the index and every page, and removes a leftover file.
func TestReferenceRegenerationWritesAllPagesAndRemovesOrphans(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, PagesDir), 0o755); err != nil {
		t.Fatal(err)
	}
	leftover := filepath.Join(dir, PagesDir, "leftover-page.md")
	if err := os.WriteFile(leftover, []byte("stale\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := regenerateReference(dir, Default().RenderPages); err != nil {
		t.Fatalf("regenerateReference: %v", err)
	}
	pages := mustRenderPages(t, Default())
	for _, p := range pages {
		got, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(p.Path)))
		if err != nil || string(got) != p.Content {
			t.Errorf("%s was not written with the rendered content (err %v)", p.Path, err)
		}
	}
	if _, err := os.Stat(leftover); !os.IsNotExist(err) {
		t.Errorf("leftover page still exists (stat err %v)", err)
	}
}

// TestReferenceRegenerationLeavesSubdirectoriesAlone: the generator owns the
// page files in the pages directory, not directories someone placed there. A
// non-empty subdirectory must not fail regeneration with "directory not
// empty", an empty one must not be deleted, and a stray page FILE is still
// removed. The drift check likewise reports only files.
func TestReferenceRegenerationLeavesSubdirectoriesAlone(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	pagesDir := filepath.Join(dir, PagesDir)
	full := filepath.Join(pagesDir, "notes")
	empty := filepath.Join(pagesDir, "scratch")
	for _, d := range []string{full, empty} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	keep := filepath.Join(full, "keep.md")
	stray := filepath.Join(pagesDir, "leftover-page.md")
	for path, body := range map[string]string{keep: "keep\n", stray: "stale\n"} {
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	orphans, err := orphanedPages(dir, mustRenderPages(t, Default()))
	if err != nil {
		t.Fatalf("orphanedPages: %v", err)
	}
	if want := PagesDir + "/leftover-page.md"; len(orphans) != 1 || orphans[0] != want {
		t.Fatalf("orphanedPages = %v, want only the stray file [%s]", orphans, want)
	}
	if err := regenerateReference(dir, Default().RenderPages); err != nil {
		t.Fatalf("regenerateReference must tolerate subdirectories: %v", err)
	}
	if _, err := os.Stat(stray); !os.IsNotExist(err) {
		t.Errorf("stray page file still exists (stat err %v)", err)
	}
	if body, err := os.ReadFile(keep); err != nil || string(body) != "keep\n" {
		t.Errorf("file inside the non-empty subdirectory changed (read err %v)", err)
	}
	if info, err := os.Stat(empty); err != nil || !info.IsDir() {
		t.Errorf("empty subdirectory was removed (stat err %v)", err)
	}
}

// TestReferenceRegenerationRemovesHiddenFilesAndSymlinksNotTargets pins what
// orphanedPages documents: every non-directory entry is an orphan, hidden files
// and symlinks included, and removing a symlink leaves its target alone.
func TestReferenceRegenerationRemovesHiddenFilesAndSymlinksNotTargets(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	pagesDir := filepath.Join(dir, PagesDir)
	target := filepath.Join(dir, "elsewhere")
	if err := os.MkdirAll(target, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(pagesDir, 0o755); err != nil {
		t.Fatal(err)
	}
	targetFile := filepath.Join(target, "keep.md")
	if err := os.WriteFile(targetFile, []byte("keep\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pagesDir, ".draft.md"), []byte("hidden\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(pagesDir, "link-to-dir")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if err := os.Symlink(targetFile, filepath.Join(pagesDir, "link-to-file.md")); err != nil {
		t.Fatal(err)
	}

	if err := regenerateReference(dir, Default().RenderPages); err != nil {
		t.Fatalf("regenerateReference: %v", err)
	}
	for _, name := range []string{".draft.md", "link-to-dir", "link-to-file.md"} {
		if _, err := os.Lstat(filepath.Join(pagesDir, name)); !os.IsNotExist(err) {
			t.Errorf("%s was not removed (lstat err %v)", name, err)
		}
	}
	if body, err := os.ReadFile(targetFile); err != nil || string(body) != "keep\n" {
		t.Errorf("a symlink target was touched (read err %v)", err)
	}
}

// regenerateReference renders the reference and, only when rendering succeeds,
// writes every page under refDir and removes files in the generated pages
// directory that the render no longer produces. A failed render touches
// nothing.
func regenerateReference(refDir string, render func() ([]Page, error)) error {
	pages, err := render()
	if err != nil {
		return err
	}
	orphans, err := orphanedPages(refDir, pages)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Join(refDir, PagesDir), 0o755); err != nil {
		return err
	}
	for _, orphan := range orphans {
		if err := os.Remove(filepath.Join(refDir, filepath.FromSlash(orphan))); err != nil {
			return err
		}
	}
	for _, p := range pages {
		if err := os.WriteFile(filepath.Join(refDir, filepath.FromSlash(p.Path)), []byte(p.Content), 0o644); err != nil {
			return err
		}
	}
	return nil
}

// orphanedPages lists every entry under the generated pages directory that is
// not a directory and that pages no longer includes (files, hidden files, and
// symlinks), as paths relative to refDir. Removing a symlink never touches its
// target. Real subdirectories are not the generator's to remove and are
// skipped, so a directory someone placed there neither fails regeneration nor
// is deleted by it.
func orphanedPages(refDir string, pages []Page) ([]string, error) {
	want := map[string]struct{}{}
	for _, p := range pages {
		want[p.Path] = struct{}{}
	}
	entries, err := os.ReadDir(filepath.Join(refDir, PagesDir))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var orphans []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		rel := PagesDir + "/" + e.Name()
		if _, ok := want[rel]; !ok {
			orphans = append(orphans, rel)
		}
	}
	sort.Strings(orphans)
	return orphans, nil
}

// snapshotDir returns "relative path=content" for every file under dir, sorted.
func snapshotDir(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		body, readErr := os.ReadFile(path)
		if readErr != nil {
			return readErr
		}
		rel, _ := filepath.Rel(dir, path)
		out = append(out, rel+"="+string(body))
		return nil
	})
	if err != nil {
		t.Fatalf("snapshot %s: %v", dir, err)
	}
	sort.Strings(out)
	return out
}

// repositoryRoot returns the parent of the Go module root, i.e. the repository
// root that contains the docs/ tree.
func repositoryRoot(t *testing.T) string {
	t.Helper()
	return filepath.Dir(goModuleRoot(t))
}

// TestDefaultRegistryIncludesRelationshipSweepResolvedTable pins that both
// relationship retention sweep env vars stay registered with their default
// values (deletes on by default) and document the four-table sweep scope
// including resolved_relationships (#10823 Slice S4).
func TestDefaultRegistryIncludesRelationshipSweepResolvedTable(t *testing.T) {
	t.Parallel()
	r := Default()
	for _, tc := range []struct {
		name     string
		typeOf   VarType
		defValue string
		wantText string
	}{
		{
			name:     "ESHU_GENERATION_RETENTION_RELATIONSHIP_SWEEP_ENABLED",
			typeOf:   VarBool,
			defValue: "true",
			wantText: "evidence, candidate, resolved and generation rows",
		},
		{
			name:     "ESHU_GENERATION_RETENTION_RELATIONSHIP_SWEEP_ROW_CAP",
			typeOf:   VarInt,
			defValue: "100000",
			wantText: "evidence, candidate, resolved and generation tables",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			entry, ok := r.Lookup(tc.name)
			if !ok {
				t.Fatalf("%s missing from default registry", tc.name)
			}
			if entry.Type != tc.typeOf || entry.Subsystem != "reducer" || entry.Default != tc.defValue {
				t.Fatalf("%s = (%q, %q, %q), want (%q, reducer, %q)", tc.name, entry.Type, entry.Subsystem, entry.Default, tc.typeOf, tc.defValue)
			}
			if !strings.Contains(entry.Description, tc.wantText) {
				t.Fatalf("%s description missing %q: %q", tc.name, tc.wantText, entry.Description)
			}
		})
	}
}

// TestDefaultRegistryIncludesRepositoryRetirementRunnerEnabled pins that the
// S5 repository retirement runner flag is default-true after cutover.
func TestDefaultRegistryIncludesRepositoryRetirementRunnerEnabled(t *testing.T) {
	t.Parallel()
	entry, ok := Default().Lookup("ESHU_REPOSITORY_RETIREMENT_RUNNER_ENABLED")
	if !ok {
		t.Fatal("ESHU_REPOSITORY_RETIREMENT_RUNNER_ENABLED missing from default registry")
	}
	if entry.Type != VarBool || entry.Subsystem != "reducer" || entry.Default != "true" {
		t.Fatalf("entry = (%q, %q, %q), want (bool, reducer, true)", entry.Type, entry.Subsystem, entry.Default)
	}
	if !strings.Contains(entry.Description, "Enabled by default") {
		t.Fatalf("description %q missing default-on note", entry.Description)
	}
	if !strings.Contains(entry.Description, "eshu_dp_repository_retirement_runner_stages_total") {
		t.Fatalf("description %q missing S2 stages counter", entry.Description)
	}
	if !strings.Contains(entry.Description, "lease-guarded single-transaction purge/finalize (2e)") {
		t.Fatalf("description %q missing S4 purge/finalize stage note", entry.Description)
	}
	if !strings.Contains(entry.Description, "takeover safety window") {
		t.Fatalf("description %q missing S4 takeover safety window note", entry.Description)
	}
}

// TestDefaultRegistryExcludesRetiredNornicDBReducerKnobs pins that retired
// NornicDB claim-gating env vars stay absent from the default registry.
func TestDefaultRegistryExcludesRetiredNornicDBReducerKnobs(t *testing.T) {
	t.Parallel()
	for _, name := range []string{
		"ESHU_REDUCER_EXPECTED_SOURCE_LOCAL_PROJECTORS",
		"ESHU_REDUCER_SEMANTIC_ENTITY_CLAIM_LIMIT",
	} {
		if _, ok := Default().Lookup(name); ok {
			t.Fatalf("%s must not remain in default registry", name)
		}
	}
}

// TestDefaultRegistrySplitImageDescriptions pins that env-registry descriptions
// no longer reference the deleted docker-entrypoint.sh wrapper or claim the
// git collector satellite is bundled inside the core image.
func TestDefaultRegistrySplitImageDescriptions(t *testing.T) {
	t.Parallel()
	coreBase, ok := Default().Lookup("ESHU_CORE_BASE_URL")
	if !ok {
		t.Fatal("ESHU_CORE_BASE_URL missing from default registry")
	}
	if strings.Contains(coreBase.Description, "docker-entrypoint.sh") {
		t.Fatalf("ESHU_CORE_BASE_URL still references deleted docker-entrypoint.sh: %q", coreBase.Description)
	}
	satBin, ok := Default().Lookup("ESHU_COLLECTOR_GIT_SATELLITE_BINARY")
	if !ok {
		t.Fatal("ESHU_COLLECTOR_GIT_SATELLITE_BINARY missing from default registry")
	}
	if !strings.Contains(satBin.Description, "not bundled in the core image") {
		t.Fatalf("ESHU_COLLECTOR_GIT_SATELLITE_BINARY must document external satellite mount: %q", satBin.Description)
	}
}
