// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package shared

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// TestReadSourceNormalizesBareCRFromDiskAndCache proves ReadSource applies
// the normalization on BOTH of its paths. The cached path is the one that
// matters in production: the git collector reads the file itself and calls
// PrimeSource, so a disk-only normalization would leave the real parse path
// broken (issue #6306).
func TestReadSourceNormalizesBareCRFromDiskAndCache(t *testing.T) {
	raw := []byte("alpha\rbeta\rgamma\r")
	want := "alpha\nbeta\ngamma\n"

	path := filepath.Join(t.TempDir(), "classic.txt")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatalf("WriteFile(%q) error = %v, want nil", path, err)
	}

	fromDisk, err := ReadSource(path)
	if err != nil {
		t.Fatalf("ReadSource(%q) error = %v, want nil", path, err)
	}
	if string(fromDisk) != want {
		t.Fatalf("ReadSource(%q) from disk = %q, want %q", path, fromDisk, want)
	}

	primed := append([]byte(nil), raw...)
	PrimeSource(path, primed)
	defer ClearSource(path)
	fromCache, err := ReadSource(path)
	if err != nil {
		t.Fatalf("ReadSource(%q) after PrimeSource error = %v, want nil", path, err)
	}
	if string(fromCache) != want {
		t.Fatalf("ReadSource(%q) from the primed cache = %q, want %q", path, fromCache, want)
	}
	if !bytes.Equal(primed, raw) {
		t.Fatalf("ReadSource mutated the primed bytes: got %q, want %q", primed, raw)
	}
}

func TestReadSourceWithOriginalKeepsRawBytesFromOneRead(t *testing.T) {
	const raw = "alpha\rbeta\rgamma\r"
	const normalized = "alpha\nbeta\ngamma\n"
	path := filepath.Join(t.TempDir(), "classic.txt")
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	reads := 0
	restore := SetReadSourceHookForTest(func(gotPath string) {
		if gotPath == path {
			reads++
		}
	})
	defer restore()
	parseView, original, err := ReadSourceWithOriginal(path)
	if err != nil || string(parseView) != normalized || string(original) != raw || reads != 1 {
		t.Fatalf("disk views = (%q, %q, %v), reads = %d", parseView, original, err, reads)
	}
	PrimeSource(path, []byte(raw))
	defer ClearSource(path)
	parseView, original, err = ReadSourceWithOriginal(path)
	if err != nil || string(parseView) != normalized || string(original) != raw || reads != 1 {
		t.Fatalf("cached views = (%q, %q, %v), reads = %d", parseView, original, err, reads)
	}
}
