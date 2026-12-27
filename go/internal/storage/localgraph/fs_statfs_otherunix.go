// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build unix && !darwin && !freebsd && !openbsd && !netbsd && !linux

package localgraph

func statfsFilesystemType(string) (string, error) {
	return "", nil
}
