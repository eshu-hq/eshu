// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package orders

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// ensureRealDir requires path to be a real directory, not a symlink to one. A
// missing directory is created (mode 0700) only when create is set; otherwise
// the error wraps fs.ErrNotExist. Only the path it is given is checked, with
// Lstat; checkedOrderDir calls it for eshu-review, owner-orders and used in turn,
// so a link at any of those levels is refused instead of followed. Components
// above the git common dir are not checked: they are the repository's own
// location, which the caller already trusts.
func ensureRealDir(path string, create bool) error {
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) && create {
		// #nosec G301,G703 -- owner-only directory under the git common dir.
		if mkErr := os.Mkdir(path, 0o700); mkErr != nil && !errors.Is(mkErr, fs.ErrExist) {
			return fmt.Errorf("create %s: %w", path, mkErr)
		}
		info, err = os.Lstat(path)
	}
	if err != nil {
		return fmt.Errorf("inspect %s: %w", path, err)
	}
	if info.Mode()&fs.ModeSymlink != 0 {
		return fmt.Errorf("%s is a symlink; owner orders are never read or written through links", path)
	}
	if !info.IsDir() {
		return fmt.Errorf("%s is not a directory", path)
	}
	return nil
}

// checkedOrderDir returns the owner-order directory after confirming that
// <git-common-dir>/eshu-review and owner-orders are real directories.
func checkedOrderDir(repoRoot string, create bool) (string, error) {
	dir, err := Dir(repoRoot)
	if err != nil {
		return "", err
	}
	for _, path := range []string{filepath.Dir(dir), dir} {
		if err := ensureRealDir(path, create); err != nil {
			return "", err
		}
	}
	return dir, nil
}
