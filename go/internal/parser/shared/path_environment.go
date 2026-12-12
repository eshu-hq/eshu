// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package shared

import (
	"path/filepath"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/environment"
)

// ApplyPathEnvironment sets "environment" on every row of the named payload
// buckets when the repository layout declares one for path, such as
// overlays/<env>/ or environments/<env>/ (see environment.FromPath). A path
// that declares nothing leaves the rows untouched, so the key stays absent
// and downstream readers bucket the entity as unknown.
//
// repoRoot bounds the declaration to the repository: only the part of path
// below it is read, so the directory an operator cloned into never names an
// environment. A path outside repoRoot declares nothing. An empty repoRoot
// reads path as given, for callers that parse one file with no repository.
func ApplyPathEnvironment(payload map[string]any, repoRoot string, path string, buckets ...string) {
	declared := pathEnvironment(repoRoot, path)
	if declared == "" {
		return
	}
	for _, bucket := range buckets {
		rows, _ := payload[bucket].([]map[string]any)
		for _, row := range rows {
			if existing, ok := row["environment"].(string); ok && strings.TrimSpace(existing) != "" {
				continue
			}
			row["environment"] = declared
		}
	}
}

func pathEnvironment(repoRoot string, path string) string {
	if strings.TrimSpace(repoRoot) == "" {
		return environment.FromPath(path)
	}
	relative, err := filepath.Rel(repoRoot, path)
	if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return ""
	}
	return environment.FromPath(relative)
}
