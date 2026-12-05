// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"strconv"
	"strings"
)

// parseAddedLines reads unified diff output produced with -U0 and returns, per
// new-side file path, the set of line numbers the diff added or rewrote. A
// deleted file contributes nothing.
func parseAddedLines(diff string) map[string]map[int]bool {
	added := map[string]map[int]bool{}
	var file string
	inHeader := false
	for _, line := range strings.Split(diff, "\n") {
		switch {
		case strings.HasPrefix(line, "diff --git "):
			file, inHeader = "", true
		case inHeader && strings.HasPrefix(line, "+++ "):
			file = newSidePath(strings.TrimPrefix(line, "+++ "))
		case strings.HasPrefix(line, "@@ "):
			inHeader = false
			if file == "" {
				continue
			}
			start, count, ok := newRange(line)
			if !ok {
				continue
			}
			if added[file] == nil {
				added[file] = map[int]bool{}
			}
			for l := start; l < start+count; l++ {
				added[file][l] = true
			}
		}
	}
	return added
}

// newSidePath turns the name after "+++ " into a repository-relative path. The
// diff is produced with --dst-prefix=b/, so the name is "b/<path>", optionally
// quoted by git when it holds a tab, quote, backslash or control byte, and
// followed by a tab when it holds a space. "/dev/null" (a deletion) and any
// unparsable name map to "" so the file contributes nothing.
func newSidePath(name string) string {
	name = strings.TrimSuffix(name, "\t")
	if strings.HasPrefix(name, `"`) {
		unquoted, err := strconv.Unquote(name)
		if err != nil {
			return ""
		}
		name = unquoted
	}
	if !strings.HasPrefix(name, "b/") {
		return ""
	}
	return strings.TrimPrefix(name, "b/")
}

// newRange extracts the new-side "+start,count" of a hunk header; count
// defaults to 1 when the header omits it.
func newRange(header string) (start, count int, ok bool) {
	for _, field := range strings.Fields(header) {
		if !strings.HasPrefix(field, "+") {
			continue
		}
		parts := strings.SplitN(strings.TrimPrefix(field, "+"), ",", 2)
		s, err := strconv.Atoi(parts[0])
		if err != nil {
			return 0, 0, false
		}
		c := 1
		if len(parts) == 2 {
			if c, err = strconv.Atoi(parts[1]); err != nil {
				return 0, 0, false
			}
		}
		return s, c, true
	}
	return 0, 0, false
}
