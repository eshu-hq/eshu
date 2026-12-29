// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package correlation

import (
	"path/filepath"
	"strings"
)

// dockerfileVariantWrapperDirs are conventional wrapper or asset directories
// that typically hold a Dockerfile on behalf of the owning module or service
// above them (for example modules/billing/files/Dockerfile). Walking up past
// these segments avoids minting generic workload names like "files" (#12571).
var dockerfileVariantWrapperDirs = map[string]struct{}{
	"assets":     {},
	"build":      {},
	"config":     {},
	"container":  {},
	"containers": {},
	"deploy":     {},
	"docker":     {},
	"files":      {},
	"scripts":    {},
	"templates":  {},
}

// dockerfilePackagingVariantDirs name environment or build variants. A
// variant directory is skipped only when it sits directly inside a wrapper
// directory (docker/prod/Dockerfile); on its own it stays a distinct key.
var dockerfilePackagingVariantDirs = map[string]struct{}{
	"debug":      {},
	"dev":        {},
	"local":      {},
	"preview":    {},
	"prod":       {},
	"production": {},
	"qa":         {},
	"remote":     {},
	"sandbox":    {},
	"stage":      {},
	"staging":    {},
	"test":       {},
}

// dockerfileExactPathKey returns the deployable unit key for a file named
// Dockerfile. It walks up from the Dockerfile's directory past trailing
// generic wrapper directories (and a packaging variant nested in one) and
// returns the first remaining segment with its original casing. When no
// segment remains, the Dockerfile belongs to the repository itself and the
// key is repoName.
func dockerfileExactPathKey(repoName, relativePath string) string {
	cleanPath := filepath.ToSlash(filepath.Clean(strings.TrimSpace(relativePath)))
	if cleanPath == "" || cleanPath == "." {
		return repoName
	}
	dirPath := strings.Trim(filepath.ToSlash(filepath.Dir(cleanPath)), "/")
	if dirPath == "" || dirPath == "." {
		return repoName
	}
	segments := strings.Split(dirPath, "/")
	end := len(segments)
	for end > 0 {
		last := normalizedDockerfileDirSegment(segments[end-1])
		if _, ok := dockerfileVariantWrapperDirs[last]; ok {
			end--
			continue
		}
		if end >= 2 {
			if _, ok := dockerfilePackagingVariantDirs[last]; ok {
				previous := normalizedDockerfileDirSegment(segments[end-2])
				if _, wrapped := dockerfileVariantWrapperDirs[previous]; wrapped {
					end -= 2
					continue
				}
			}
		}
		break
	}
	if end == 0 {
		return repoName
	}
	if dir := strings.TrimSpace(segments[end-1]); dir != "" {
		return dir
	}
	return repoName
}

func normalizedDockerfileDirSegment(segment string) string {
	return strings.ToLower(strings.TrimSpace(segment))
}
