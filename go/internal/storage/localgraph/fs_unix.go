// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build unix

package localgraph

import (
	"fmt"
	"strings"
)

// detectFilesystemType is a package-internal seam overridden in tests to
// simulate network filesystems without requiring an actual remote mount.
var detectFilesystemType = statfsFilesystemType

var unsupportedNetworkFS = map[string]struct{}{
	"nfs":        {},
	"nfs4":       {},
	"smbfs":      {},
	"cifs":       {},
	"afpfs":      {},
	"sshfs":      {},
	"fuse.sshfs": {},
	"9p":         {},
	"webdav":     {},
}

func checkSupportedFilesystem(dir string) error {
	probeDir, err := nearestExistingDir(dir)
	if err != nil {
		return err
	}

	fsType, err := detectFilesystemType(probeDir)
	if err != nil {
		return fmt.Errorf("detect filesystem type for %q: %w", probeDir, err)
	}

	normalized := strings.ToLower(strings.TrimSpace(fsType))
	if _, unsupported := unsupportedNetworkFS[normalized]; unsupported {
		return fmt.Errorf("%w: filesystem %q at %q", ErrUnsupportedFilesystem, normalized, probeDir)
	}
	return nil
}
