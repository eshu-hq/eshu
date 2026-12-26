// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"encoding/hex"
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

func TestCopyFileVerifiedWrapsHexDecodeError(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	err := copyFileVerified(
		filepath.Join(dir, "source.bin"),
		filepath.Join(dir, "target.bin"),
		strings.Repeat("z", 64),
		0o444,
	)
	if err == nil {
		t.Fatal("copyFileVerified() error = nil, want non-hex error")
	}
	var invalidByte hex.InvalidByteError
	if !errors.As(err, &invalidByte) {
		t.Fatalf("copyFileVerified() error = %v, want wrapped hex.InvalidByteError", err)
	}
	if invalidByte != 'z' {
		t.Fatalf("hex.InvalidByteError = %q, want %q", invalidByte, 'z')
	}
}
