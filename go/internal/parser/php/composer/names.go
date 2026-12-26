// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package composer

import (
	"strings"
)

// coversClass reports whether a psr-4 or psr-0 namespace prefix covers the
// fully qualified class name fqcn. A psr-4 prefix always ends in '\', so plain
// string-prefix matching stays on a namespace boundary.
func coversClass(prefix string, fqcn string) bool {
	return prefix != "" && strings.HasPrefix(fqcn, prefix) && len(fqcn) > len(prefix)
}

// normalizePrefix trims a leading '\' composer tolerates in autoload keys.
func normalizePrefix(prefix string) string {
	return strings.TrimPrefix(strings.TrimSpace(prefix), `\`)
}

// autoloadDirs returns the directories of one autoload entry, whose value is
// a string or an array of strings. Anything else maps to no directory.
func autoloadDirs(value any) []string {
	switch typed := value.(type) {
	case string:
		return []string{typed}
	case []any:
		dirs := make([]string, 0, len(typed))
		for _, item := range typed {
			if dir, ok := item.(string); ok {
				dirs = append(dirs, dir)
			}
		}
		return dirs
	default:
		return nil
	}
}
