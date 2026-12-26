// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build darwin || freebsd || openbsd || netbsd

package localgraph

import (
	"fmt"

	"golang.org/x/sys/unix"
)

func statfsFilesystemType(dir string) (string, error) {
	var st unix.Statfs_t
	if err := unix.Statfs(dir, &st); err != nil {
		return "", fmt.Errorf("statfs %q: %w", dir, err)
	}
	return unix.ByteSliceToString(st.Fstypename[:]), nil
}
