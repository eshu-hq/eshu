// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build linux

package localgraph

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

const (
	linuxNFSSuperMagic  = 0x6969
	linuxSMBSuperMagic  = 0x517b
	linuxCIFSSuperMagic = 0xff534d42
	linuxSMB2SuperMagic = 0xfe534d42
	linux9PMagic        = 0x01021997
	linuxFUSESuperMagic = 0x65735546
)

func statfsFilesystemType(dir string) (string, error) {
	var st unix.Statfs_t
	if err := unix.Statfs(dir, &st); err != nil {
		return "", fmt.Errorf("statfs %q: %w", dir, err)
	}

	switch int64(st.Type) & 0xffffffff {
	case linuxNFSSuperMagic:
		return "nfs", nil
	case linuxSMBSuperMagic:
		return "smbfs", nil
	case linuxCIFSSuperMagic, linuxSMB2SuperMagic:
		return "cifs", nil
	case linux9PMagic:
		return "9p", nil
	case linuxFUSESuperMagic:
		return linuxMountFSType(dir)
	default:
		return "", nil
	}
}

func linuxMountFSType(dir string) (string, error) {
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		resolved = filepath.Clean(dir)
	}

	f, err := os.Open("/proc/mounts")
	if err != nil {
		return "", fmt.Errorf("open /proc/mounts: %w", err)
	}
	defer func() {
		_ = f.Close()
	}()

	bestLen := -1
	bestType := ""
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) < 3 {
			continue
		}
		mountPoint := unescapeProcMountPath(fields[1])
		if resolved == mountPoint || strings.HasPrefix(resolved, strings.TrimRight(mountPoint, "/")+"/") {
			if len(mountPoint) > bestLen {
				bestLen = len(mountPoint)
				bestType = fields[2]
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return "", fmt.Errorf("scan /proc/mounts: %w", err)
	}
	return bestType, nil
}

func unescapeProcMountPath(raw string) string {
	replacer := strings.NewReplacer(
		`\040`, " ",
		`\011`, "\t",
		`\012`, "\n",
		`\134`, `\`,
	)
	return replacer.Replace(raw)
}
