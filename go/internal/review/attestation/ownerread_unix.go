// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build unix

package attestation

import (
	"fmt"
	"os"
	"syscall"
)

// openToken opens a token file without following a final symlink. The owner
// order directory holds nothing else an agent should be able to redirect.
func openToken(path string) (*os.File, error) {
	// #nosec G304 -- path is the owner-order directory plus a listed file name.
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, fmt.Errorf("open without following links: %w", err)
	}
	return file, nil
}
