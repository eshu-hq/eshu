// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localgraphquery

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/storage/localgraph"
)

var errInvalidBaseRef = errors.New("invalid base_ref")

func stripAmbientGitEnv(env []string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		key, _, _ := strings.Cut(kv, "=")
		switch key {
		case "GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_COMMON_DIR", "GIT_OBJECT_DIRECTORY", "GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_NAMESPACE":
			continue
		default:
			out = append(out, kv)
		}
	}
	return out
}

func defaultGitRunner(ctx context.Context, worktreeRoot string, args ...string) ([]byte, error) {
	fullArgs := make([]string, 0, len(args)+2)
	fullArgs = append(fullArgs, "-C", worktreeRoot)
	fullArgs = append(fullArgs, args...)

	// #nosec G204 -- invokes fixed git binary with -C worktreeRoot and validated diff/status flags.
	cmd := exec.CommandContext(ctx, "git", fullArgs...)
	cmd.Env = stripAmbientGitEnv(os.Environ())
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg != "" {
			return nil, fmt.Errorf("git %s: %s: %w", strings.Join(args, " "), msg, err)
		}
		return nil, fmt.Errorf("git %s: %w", strings.Join(args, " "), err)
	}
	return stdout.Bytes(), nil
}

func validateBaseRef(baseRef string) error {
	trimmed := strings.TrimSpace(baseRef)
	if trimmed == "" {
		return nil
	}
	if strings.HasPrefix(trimmed, "-") {
		return fmt.Errorf("%w: base_ref must not start with '-'", errInvalidBaseRef)
	}
	for _, r := range trimmed {
		if r <= 0x20 || r == 0x7f {
			return fmt.Errorf("%w: base_ref contains control or whitespace character", errInvalidBaseRef)
		}
	}
	return nil
}

func collectChangedFiles(
	ctx context.Context,
	runner GitCommandRunner,
	worktreeRoot string,
	baseRef string,
	staged bool,
	includeUntracked bool,
) ([]ChangedFile, error) {
	diffArgs := []string{"diff", "--unified=0", "--no-color", "--no-ext-diff"}
	if staged {
		diffArgs = append(diffArgs, "--cached")
	}
	if trimmed := strings.TrimSpace(baseRef); trimmed != "" {
		diffArgs = append(diffArgs, trimmed)
	}
	diffArgs = append(diffArgs, "--")

	rawDiff, err := runner(ctx, worktreeRoot, diffArgs...)
	if err != nil {
		return nil, fmt.Errorf("run git diff: %w", err)
	}
	files := ParseUnifiedDiff(rawDiff)

	if includeUntracked {
		rawStatus, err := runner(ctx, worktreeRoot, "status", "--porcelain", "--untracked-files=all")
		if err != nil {
			return nil, fmt.Errorf("run git status: %w", err)
		}
		untracked := ParsePorcelainUntracked(rawStatus)
		files = mergeChangedFiles(files, untracked)
	}

	return files, nil
}

// ParseUnifiedDiff parses `git diff --unified=0` output into sorted ChangedFile entries.
func ParseUnifiedDiff(diff []byte) []ChangedFile {
	if len(diff) == 0 {
		return nil
	}

	type diffBuilder struct {
		oldPath string
		newPath string
		status  string
		ranges  []localgraph.LineRange
	}

	var builders []*diffBuilder
	var cur *diffBuilder

	flush := func() []ChangedFile {
		out := make([]ChangedFile, 0, len(builders))
		for _, b := range builders {
			path := b.newPath
			if path == "" || path == "/dev/null" {
				path = b.oldPath
			}
			if path == "" || path == "/dev/null" {
				continue
			}
			status := b.status
			if status == "" {
				status = "modified"
			}
			out = append(out, ChangedFile{
				Path:   path,
				Status: status,
				Ranges: mergeLineRanges(b.ranges),
			})
		}
		sort.Slice(out, func(i, j int) bool {
			return out[i].Path < out[j].Path
		})
		return out
	}

	scanner := bufio.NewScanner(bytes.NewReader(diff))
	// Allow long lines in diff output without failing.
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)

	for scanner.Scan() {
		line := scanner.Text()
		switch {
		case strings.HasPrefix(line, "diff --git "):
			cur = &diffBuilder{}
			builders = append(builders, cur)
			oldP, newP := parseDiffGitHeader(line)
			cur.oldPath = oldP
			cur.newPath = newP
		case cur == nil:
			continue
		case strings.HasPrefix(line, "new file mode "):
			cur.status = "added"
		case strings.HasPrefix(line, "deleted file mode "):
			cur.status = "deleted"
		case strings.HasPrefix(line, "rename from "):
			cur.status = "renamed"
			cur.oldPath = cleanGitPath(strings.TrimPrefix(line, "rename from "))
		case strings.HasPrefix(line, "rename to "):
			cur.status = "renamed"
			cur.newPath = cleanGitPath(strings.TrimPrefix(line, "rename to "))
		case strings.HasPrefix(line, "--- "):
			p := parseDiffFileHeader(strings.TrimPrefix(line, "--- "), "a/")
			if p != "" {
				cur.oldPath = p
			}
		case strings.HasPrefix(line, "+++ "):
			p := parseDiffFileHeader(strings.TrimPrefix(line, "+++ "), "b/")
			if p == "/dev/null" {
				cur.status = "deleted"
				cur.newPath = "/dev/null"
			} else if p != "" {
				cur.newPath = p
			}
		case strings.HasPrefix(line, "@@ "):
			if lr, ok := parseHunkHeader(line, cur.status == "deleted"); ok {
				cur.ranges = append(cur.ranges, lr)
			}
		}
	}

	return flush()
}

// ParsePorcelainUntracked extracts untracked file paths from `git status --porcelain`.
func ParsePorcelainUntracked(statusOut []byte) []ChangedFile {
	if len(statusOut) == 0 {
		return nil
	}
	var files []ChangedFile
	scanner := bufio.NewScanner(bytes.NewReader(statusOut))
	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "?? ") {
			continue
		}
		path := cleanGitPath(strings.TrimPrefix(line, "?? "))
		if path == "" || strings.HasSuffix(path, "/") {
			continue
		}
		files = append(files, ChangedFile{
			Path:   path,
			Status: "untracked",
			Ranges: []localgraph.LineRange{{Start: 1, End: untrackedFileMaxLineRangeEnd}},
		})
	}
	sort.Slice(files, func(i, j int) bool {
		return files[i].Path < files[j].Path
	})
	return files
}

func parseDiffGitHeader(line string) (string, string) {
	rest := strings.TrimPrefix(line, "diff --git ")
	parts := splitTwoGitPaths(rest)
	if len(parts) != 2 {
		return "", ""
	}
	return stripGitPrefix(cleanGitPath(parts[0]), "a/"), stripGitPrefix(cleanGitPath(parts[1]), "b/")
}

func splitTwoGitPaths(rest string) []string {
	rest = strings.TrimSpace(rest)
	if rest == "" {
		return nil
	}
	var out []string
	for len(rest) > 0 && len(out) < 2 {
		if rest[0] == '"' {
			end := findClosingQuote(rest)
			if end < 0 {
				return nil
			}
			out = append(out, rest[:end+1])
			rest = strings.TrimSpace(rest[end+1:])
			continue
		}
		idx := strings.IndexByte(rest, ' ')
		if idx < 0 {
			out = append(out, rest)
			break
		}
		out = append(out, rest[:idx])
		rest = strings.TrimSpace(rest[idx+1:])
	}
	return out
}

func findClosingQuote(s string) int {
	escaped := false
	for i := 1; i < len(s); i++ {
		if escaped {
			escaped = false
			continue
		}
		if s[i] == '\\' {
			escaped = true
			continue
		}
		if s[i] == '"' {
			return i
		}
	}
	return -1
}

func parseDiffFileHeader(raw string, prefix string) string {
	// Strip optional tab timestamp suffix.
	if tab := strings.IndexByte(raw, '\t'); tab >= 0 {
		raw = raw[:tab]
	}
	cleaned := cleanGitPath(raw)
	if cleaned == "/dev/null" {
		return "/dev/null"
	}
	return stripGitPrefix(cleaned, prefix)
}

func cleanGitPath(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) >= 2 && trimmed[0] == '"' && trimmed[len(trimmed)-1] == '"' {
		if unquoted, err := strconv.Unquote(trimmed); err == nil {
			trimmed = unquoted
		}
	}
	return trimmed
}

func stripGitPrefix(path string, prefix string) string {
	return strings.TrimPrefix(path, prefix)
}

func parseHunkHeader(line string, deletedFile bool) (localgraph.LineRange, bool) {
	// Format: @@ -oldStart[,oldCount] +newStart[,newCount] @@ ...
	if !strings.HasPrefix(line, "@@ ") {
		return localgraph.LineRange{}, false
	}
	endMarker := strings.Index(line[3:], " @@")
	if endMarker < 0 {
		return localgraph.LineRange{}, false
	}
	body := strings.TrimSpace(line[3 : 3+endMarker])
	fields := strings.Fields(body)
	if len(fields) < 2 {
		return localgraph.LineRange{}, false
	}
	oldStart, oldCount, okOld := parseRangeSpec(strings.TrimPrefix(fields[0], "-"))
	newStart, newCount, okNew := parseRangeSpec(strings.TrimPrefix(fields[1], "+"))
	if !okOld || !okNew {
		return localgraph.LineRange{}, false
	}

	if deletedFile {
		if oldCount == 0 {
			anchor := oldStart
			if anchor < 1 {
				anchor = 1
			}
			return localgraph.LineRange{Start: anchor, End: anchor}, true
		}
		return localgraph.LineRange{Start: oldStart, End: oldStart + oldCount - 1}, true
	}

	if newCount == 0 {
		anchor := newStart
		if anchor < 1 {
			anchor = 1
		}
		return localgraph.LineRange{Start: anchor, End: anchor}, true
	}
	return localgraph.LineRange{Start: newStart, End: newStart + newCount - 1}, true
}

func parseRangeSpec(spec string) (int, int, bool) {
	if spec == "" {
		return 0, 0, false
	}
	parts := strings.SplitN(spec, ",", 2)
	start, err := strconv.Atoi(parts[0])
	if err != nil || start < 0 {
		return 0, 0, false
	}
	if len(parts) == 1 {
		return start, 1, true
	}
	count, err := strconv.Atoi(parts[1])
	if err != nil || count < 0 {
		return 0, 0, false
	}
	return start, count, true
}

func mergeLineRanges(ranges []localgraph.LineRange) []localgraph.LineRange {
	if len(ranges) <= 1 {
		if len(ranges) == 0 {
			return []localgraph.LineRange{}
		}
		return append([]localgraph.LineRange(nil), ranges...)
	}
	sorted := append([]localgraph.LineRange(nil), ranges...)
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].Start != sorted[j].Start {
			return sorted[i].Start < sorted[j].Start
		}
		return sorted[i].End < sorted[j].End
	})
	merged := make([]localgraph.LineRange, 0, len(sorted))
	cur := sorted[0]
	for _, r := range sorted[1:] {
		if r.Start <= cur.End+1 {
			if r.End > cur.End {
				cur.End = r.End
			}
			continue
		}
		merged = append(merged, cur)
		cur = r
	}
	merged = append(merged, cur)
	return merged
}

func mergeChangedFiles(diffFiles, untrackedFiles []ChangedFile) []ChangedFile {
	if len(untrackedFiles) == 0 {
		return diffFiles
	}
	seen := make(map[string]struct{}, len(diffFiles))
	out := make([]ChangedFile, 0, len(diffFiles)+len(untrackedFiles))
	for _, f := range diffFiles {
		seen[f.Path] = struct{}{}
		out = append(out, f)
	}
	for _, f := range untrackedFiles {
		if _, dup := seen[f.Path]; dup {
			continue
		}
		out = append(out, f)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Path < out[j].Path
	})
	return out
}
