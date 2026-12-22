// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// rotationPayload builds a pinned engine payload whose single lib entry is
// the ELF fixture at libSrc/libReal declaring a DT_SONAME, over the
// production bin/ + lib/ + tessdata/ layout.
func rotationPayload(t *testing.T, src, libSrc, libReal, libSHA string) engineSeedPayload {
	t.Helper()
	binSrc, binSHA := fixtureEngineFile(t, src, "tesseract", []byte("fake-tesseract-binary"))
	modelSrc, modelSHA := fixtureEngineFile(t, src, "eng.traineddata", []byte("fake-model-bytes"))
	return engineSeedPayload{engine: "tesseract", version: "5.5.0", platform: "linux/test", files: []engineSeedFile{
		{source: binSrc, target: "bin/tesseract", sha256: binSHA, executable: true},
		{source: libSrc, target: "lib/" + libReal, sha256: libSHA},
		{source: modelSrc, target: "tessdata/eng.traineddata", sha256: modelSHA},
	}}
}

// TestSeedEnginePayloadSameSonameRotation proves a seed version that renames
// the shared library file while keeping the DT_SONAME re-seeds cleanly:
// the pre-existing soname link is swept before the collision guard runs, so
// the link ends up pointing at the new file instead of wiping the engine.
func TestSeedEnginePayloadSameSonameRotation(t *testing.T) {
	t.Parallel()
	src := t.TempDir()
	const soname = "libfoo.so.5"
	oldSrc, oldSHA := writeSonameFixture(t, src, "libfoo.so.5.5.0", soname)
	newSrc, newSHA := writeSonameFixture(t, src, "libfoo.so.5.6.0", soname)
	dest := filepath.Join(t.TempDir(), "dest")
	if err := seedEnginePayload(dest, rotationPayload(t, src, oldSrc, "libfoo.so.5.5.0", oldSHA)); err != nil {
		t.Fatalf("seedEnginePayload v5.5.0: %v", err)
	}
	if err := seedEnginePayload(dest, rotationPayload(t, src, newSrc, "libfoo.so.5.6.0", newSHA)); err != nil {
		t.Fatalf("seedEnginePayload v5.6.0 with the same SONAME: %v", err)
	}
	got, err := os.Readlink(filepath.Join(dest, "engine", "lib", soname))
	if err != nil {
		t.Fatalf("readlink %q after same-SONAME rotation: %v", soname, err)
	}
	if got != "libfoo.so.5.6.0" {
		t.Fatalf("soname link target = %q, want relative %q", got, "libfoo.so.5.6.0")
	}
}

// TestSeedEnginePayloadSweepsWrongTargetSymlink proves a pre-existing
// soname link that points at the wrong target is swept and replaced
// cleanly instead of tripping the collision guard.
func TestSeedEnginePayloadSweepsWrongTargetSymlink(t *testing.T) {
	t.Parallel()
	src := t.TempDir()
	const real, soname = "libfoo.so.5.5.0", "libfoo.so.5"
	libSrc, libSHA := writeSonameFixture(t, src, real, soname)
	dest := filepath.Join(t.TempDir(), "dest")
	if err := seedEnginePayload(dest, rotationPayload(t, src, libSrc, real, libSHA)); err != nil {
		t.Fatalf("seedEnginePayload: %v", err)
	}
	link := filepath.Join(dest, "engine", "lib", soname)
	if err := os.Remove(link); err != nil {
		t.Fatalf("remove seeded soname link: %v", err)
	}
	if err := os.Symlink("elsewhere.so", link); err != nil {
		t.Fatalf("plant wrong-target soname link: %v", err)
	}
	if err := seedEnginePayload(dest, rotationPayload(t, src, libSrc, real, libSHA)); err != nil {
		t.Fatalf("seedEnginePayload over a wrong-target soname link: %v", err)
	}
	got, err := os.Readlink(link)
	if err != nil {
		t.Fatalf("readlink %q after re-seed: %v", soname, err)
	}
	if got != real {
		t.Fatalf("soname link target = %q, want relative %q", got, real)
	}
}

// TestSeedEnginePayloadFailsClosedOnRegularFileAtSonamePath proves a
// pre-existing regular file at the SONAME path fails closed with no engine
// dir left behind.
func TestSeedEnginePayloadFailsClosedOnRegularFileAtSonamePath(t *testing.T) {
	t.Parallel()
	src := t.TempDir()
	const real, soname = "libfoo.so.5.5.0", "libfoo.so.5"
	libSrc, libSHA := writeSonameFixture(t, src, real, soname)
	dest := filepath.Join(t.TempDir(), "dest")
	if err := seedEnginePayload(dest, rotationPayload(t, src, libSrc, real, libSHA)); err != nil {
		t.Fatalf("seedEnginePayload: %v", err)
	}
	link := filepath.Join(dest, "engine", "lib", soname)
	if err := os.Remove(link); err != nil {
		t.Fatalf("remove seeded soname link: %v", err)
	}
	if err := os.WriteFile(link, []byte("blocker"), 0o600); err != nil {
		t.Fatalf("plant regular file at soname path: %v", err)
	}
	if err := seedEnginePayload(dest, rotationPayload(t, src, libSrc, real, libSHA)); err == nil {
		t.Fatal("seedEnginePayload over a regular file at the soname path: got nil error, want a collision failure")
	}
	if _, statErr := os.Stat(filepath.Join(dest, "engine")); !os.IsNotExist(statErr) {
		t.Fatal("failed seed left an engine dir behind, want no partial payload")
	}
}

// TestSeedEnginePayloadFailsClosedOnDuplicateSoname proves two payload lib
// files declaring the same SONAME fail closed with no engine dir left.
func TestSeedEnginePayloadFailsClosedOnDuplicateSoname(t *testing.T) {
	t.Parallel()
	src := t.TempDir()
	const soname = "libfoo.so.5"
	firstSrc, firstSHA := writeSonameFixture(t, src, "libfoo.so.5.5.0", soname)
	secondSrc, secondSHA := writeSonameFixture(t, src, "libfoo.so.5.6.0", soname)
	binSrc, binSHA := fixtureEngineFile(t, src, "tesseract", []byte("fake-tesseract-binary"))
	modelSrc, modelSHA := fixtureEngineFile(t, src, "eng.traineddata", []byte("fake-model-bytes"))
	payload := engineSeedPayload{engine: "tesseract", version: "5.5.0", platform: "linux/test", files: []engineSeedFile{
		{source: binSrc, target: "bin/tesseract", sha256: binSHA, executable: true},
		{source: firstSrc, target: "lib/libfoo.so.5.5.0", sha256: firstSHA},
		{source: secondSrc, target: "lib/libfoo.so.5.6.0", sha256: secondSHA},
		{source: modelSrc, target: "tessdata/eng.traineddata", sha256: modelSHA},
	}}
	dest := filepath.Join(t.TempDir(), "dest")
	err := seedEnginePayload(dest, payload)
	if err == nil {
		t.Fatal("seedEnginePayload with a duplicate SONAME: got nil error, want a fail-closed error")
	}
	if !strings.Contains(err.Error(), "is declared by both") {
		t.Fatalf("duplicate-SONAME error = %q, want substring %q", err, "is declared by both")
	}
	if _, statErr := os.Stat(filepath.Join(dest, "engine")); !os.IsNotExist(statErr) {
		t.Fatal("duplicate-SONAME seed left an engine dir behind, want no partial payload")
	}
}

// TestSeedEnginePayloadFailsClosedOnSonameCollidingWithLibTarget proves a
// SONAME equal to another payload lib/ target basename fails closed with no
// engine dir left.
func TestSeedEnginePayloadFailsClosedOnSonameCollidingWithLibTarget(t *testing.T) {
	t.Parallel()
	src := t.TempDir()
	const soname = "libfoo.so.5"
	plainSrc, plainSHA := fixtureEngineFile(t, src, "libfoo.so.5", []byte("not-an-elf-object"))
	elfSrc, elfSHA := writeSonameFixture(t, src, "libfoo.so.5.6.0", soname)
	binSrc, binSHA := fixtureEngineFile(t, src, "tesseract", []byte("fake-tesseract-binary"))
	modelSrc, modelSHA := fixtureEngineFile(t, src, "eng.traineddata", []byte("fake-model-bytes"))
	payload := engineSeedPayload{engine: "tesseract", version: "5.5.0", platform: "linux/test", files: []engineSeedFile{
		{source: binSrc, target: "bin/tesseract", sha256: binSHA, executable: true},
		{source: plainSrc, target: "lib/libfoo.so.5", sha256: plainSHA},
		{source: elfSrc, target: "lib/libfoo.so.5.6.0", sha256: elfSHA},
		{source: modelSrc, target: "tessdata/eng.traineddata", sha256: modelSHA},
	}}
	dest := filepath.Join(t.TempDir(), "dest")
	err := seedEnginePayload(dest, payload)
	if err == nil {
		t.Fatal("seedEnginePayload with a SONAME colliding with a lib target: got nil error, want a fail-closed error")
	}
	if !strings.Contains(err.Error(), "collides with a pinned lib target") {
		t.Fatalf("colliding-SONAME error = %q, want substring %q", err, "collides with a pinned lib target")
	}
	if _, statErr := os.Stat(filepath.Join(dest, "engine")); !os.IsNotExist(statErr) {
		t.Fatal("colliding-SONAME seed left an engine dir behind, want no partial payload")
	}
}

// TestSeedEnginePayloadRotatesSymlinkToRealFileAtSonamePath proves rotating
// from a versioned filename (libfoo.so.5.5.0 -> symlink libfoo.so.5) to a
// pinned file whose basename equals the SONAME (libfoo.so.5) replaces the
// stale symlink with a real file instead of writing through the symlink.
func TestSeedEnginePayloadRotatesSymlinkToRealFileAtSonamePath(t *testing.T) {
	t.Parallel()
	src := t.TempDir()
	const soname = "libfoo.so.5"
	oldSrc, oldSHA := writeSonameFixture(t, src, "libfoo.so.5.5.0", soname)
	newSrc, newSHA := writeSonameFixture(t, src, soname, soname)
	dest := filepath.Join(t.TempDir(), "dest")
	if err := seedEnginePayload(dest, rotationPayload(t, src, oldSrc, "libfoo.so.5.5.0", oldSHA)); err != nil {
		t.Fatalf("seedEnginePayload v1: %v", err)
	}
	if err := seedEnginePayload(dest, rotationPayload(t, src, newSrc, soname, newSHA)); err != nil {
		t.Fatalf("seedEnginePayload v2 (soname-named real file): %v", err)
	}
	fi, err := os.Lstat(filepath.Join(dest, "engine", "lib", soname))
	if err != nil {
		t.Fatalf("lstat %q after rotation: %v", soname, err)
	}
	if !fi.Mode().IsRegular() {
		t.Fatalf("%q mode = %v, want regular file (not symlink)", soname, fi.Mode())
	}
}

// TestStaleSonameLinksReportsOnlyMismatchedSymlinks proves the re-seed
// sweep candidate set is exactly the symlinks the fresh payload did not
// plant with a matching target: a link whose name is desired and whose
// target matches stays, while an unlisted, wrong-target, or dangling link
// is reported. Regular files and directories are never candidates.
func TestStaleSonameLinksReportsOnlyMismatchedSymlinks(t *testing.T) {
	t.Parallel()
	libDir := t.TempDir()
	// #nosec G306 -- test fixture dir under t.TempDir.
	if err := os.WriteFile(filepath.Join(libDir, "libreal.so.6.0.0"), []byte("fake-lib"), 0o444); err != nil {
		t.Fatalf("write real fixture: %v", err)
	}
	// #nosec G306 -- test fixture dir under t.TempDir.
	if err := os.WriteFile(filepath.Join(libDir, "keep.dat"), []byte("not-a-link"), 0o444); err != nil {
		t.Fatalf("write real fixture: %v", err)
	}
	if err := os.Mkdir(filepath.Join(libDir, "engines-3"), 0o755); err != nil {
		t.Fatalf("create fixture dir: %v", err)
	}
	if err := os.Symlink("libreal.so.6.0.0", filepath.Join(libDir, "libreal.so.6")); err != nil {
		t.Fatalf("plant keeper link: %v", err)
	}
	if err := os.Symlink("libgone.so.5.0.5", filepath.Join(libDir, "libgone.so.5")); err != nil {
		t.Fatalf("plant stale link: %v", err)
	}
	if err := os.Symlink("elsewhere.so", filepath.Join(libDir, "libwrong.so.6")); err != nil {
		t.Fatalf("plant wrong-target link: %v", err)
	}
	if err := os.Symlink("libmissing.so.0.0.0", filepath.Join(libDir, "libdangling.so.0")); err != nil {
		t.Fatalf("plant dangling link: %v", err)
	}
	desired := map[string]string{"libreal.so.6": "libreal.so.6.0.0", "libwrong.so.6": "libfixed.so.6.0.0"}
	stale := staleSonameLinks(libDir, desired)
	seen := map[string]bool{}
	for _, name := range stale {
		seen[name] = true
	}
	for _, want := range []string{"libgone.so.5", "libwrong.so.6", "libdangling.so.0"} {
		if !seen[want] {
			t.Fatalf("staleSonameLinks = %v, want %q reported", stale, want)
		}
	}
	for _, keep := range []string{"libreal.so.6", "libreal.so.6.0.0", "keep.dat", "engines-3"} {
		if seen[keep] {
			t.Fatalf("staleSonameLinks = %v, want %q kept", stale, keep)
		}
	}
}
