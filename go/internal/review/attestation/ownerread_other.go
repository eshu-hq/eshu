// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build !unix

package attestation

import "os"

// openToken opens a token file. Without O_NOFOLLOW the caller's Lstat and
// SameFile check is what refuses a link.
func openToken(path string) (*os.File, error) {
	// #nosec G304 -- path is the owner-order directory plus a listed file name.
	return os.Open(path)
}
