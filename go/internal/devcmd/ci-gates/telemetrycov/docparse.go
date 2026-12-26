// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package telemetrycov

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

const (
	coverageIndexTarget = "docs/internal/observability/telemetry-coverage.md"
	instrumentsRelPath  = "go/internal/telemetry/instruments.go"
	notesBasename       = "telemetry-coverage-notes.md"
)

var (
	metricNameRE         = regexp.MustCompile(`eshu_dp_[a-zA-Z0-9_]+`)
	metricSignalRE       = regexp.MustCompile(`eshu_dp_[a-zA-Z0-9_]+|No-Observability-Change:|^\(no metric`)
	markerFirstRowRE     = regexp.MustCompile("^\\|[^|]*\\|[^|]*\\|[ \t]*`?No-Observability-Change:")
	gfmSeparatorCellRE   = regexp.MustCompile(`^[-:]+$`)
	lineRangeSuffixRE    = regexp.MustCompile(`^(.*):[0-9]+(-[0-9]+)?$`)
	numericBucketRowCell = regexp.MustCompile(`^[0-9]+(\.[0-9]+)?([[:space:]]*,[[:space:]]*[0-9]+(\.[0-9]+)?)*$`)
)

// docFileSet holds the X1 index file followed by every sibling part file
// (excluding telemetry-coverage-notes.md), all as absolute paths in byte order.
type docFileSet struct {
	indexPath string
	allFiles  []string
	partFiles []string
}

func collectDocFiles(repoRoot string) (docFileSet, error) {
	indexPath := filepath.Join(repoRoot, filepath.FromSlash(coverageIndexTarget))
	dir := filepath.Dir(indexPath)
	matches, err := filepath.Glob(filepath.Join(dir, "telemetry-coverage-*.md"))
	if err != nil {
		return docFileSet{}, fmt.Errorf("glob telemetry-coverage parts in %s: %w", dir, err)
	}
	sort.Strings(matches)
	set := docFileSet{
		indexPath: indexPath,
		allFiles:  []string{indexPath},
	}
	for _, m := range matches {
		if filepath.Base(m) == notesBasename {
			continue
		}
		set.allFiles = append(set.allFiles, m)
		set.partFiles = append(set.partFiles, m)
	}
	return set, nil
}

// checkPartsLinked reports any sibling part file that the index does not link.
func checkPartsLinked(set docFileSet) ([]string, error) {
	if len(set.partFiles) == 0 {
		return nil, nil
	}
	raw, err := os.ReadFile(set.indexPath) // #nosec G304 -- repo-confined index path
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", coverageIndexTarget, err)
	}
	content := string(raw)
	var findings []string
	for _, part := range set.partFiles {
		name := filepath.Base(part)
		if !strings.Contains(content, "]("+name+")") {
			findings = append(findings, fmt.Sprintf("  - part %s is not linked from %s; add it to the index's part list", name, coverageIndexTarget))
		}
	}
	return findings, nil
}

// readTableRows returns every line starting with '|' across all doc files.
func readTableRows(files []string) ([]string, error) {
	var rows []string
	for _, p := range files {
		raw, err := os.ReadFile(p) // #nosec G304 -- repo-confined doc path
		if err != nil {
			return nil, fmt.Errorf("read doc file %s: %w", p, err)
		}
		for _, line := range strings.Split(string(raw), "\n") {
			line = strings.TrimSuffix(line, "\r")
			if strings.HasPrefix(line, "|") {
				rows = append(rows, line)
			}
		}
	}
	return rows, nil
}

// extractMetricNames returns sorted unique eshu_dp_* names across lines.
func extractMetricNames(lines []string) []string {
	seen := make(map[string]struct{})
	for _, line := range lines {
		for _, m := range metricNameRE.FindAllString(line, -1) {
			seen[m] = struct{}{}
		}
	}
	return sortedKeys(seen)
}

// telemetryRequiredRows selects the row text whose eshu_dp_* names must be
// registered (#9790): marker-first rows exempt only their metric cell, while
// retaining their category (last) cell and splitting glued `||` rows first.
func telemetryRequiredRows(allRows []string) []string {
	var out []string
	for _, line := range allRows {
		expanded := strings.ReplaceAll(line, "||", "|\n|")
		for _, row := range strings.Split(expanded, "\n") {
			if !markerFirstRowRE.MatchString(row) {
				out = append(out, row)
				continue
			}
			fields := strings.Split(row, "|")
			cells := len(fields)
			if cells > 0 && strings.Trim(fields[cells-1], " \t") == "" {
				cells--
			}
			if cells >= 5 {
				out = append(out, fields[cells-1])
			}
		}
	}
	return out
}

// splitPipeRow splits a Markdown table line identically to bash
// `IFS='|' read -ra cols`: a single trailing '|' does not create an extra empty
// trailing field.
func splitPipeRow(row string) []string {
	row = strings.TrimSuffix(row, "\r")
	if strings.HasSuffix(row, "|") {
		row = row[:len(row)-1]
	}
	return strings.Split(row, "|")
}

func cellAt(cols []string, idx int) string {
	if idx < 0 || idx >= len(cols) {
		return ""
	}
	return cols[idx]
}

func isDocTableHeaderOrSeparator(col2 string) bool {
	if col2 == "file:line" || col2 == "boundary_values" {
		return true
	}
	return gfmSeparatorCellRE.MatchString(col2)
}

func cellHasSignal(cell string) bool {
	return metricSignalRE.MatchString(cell)
}

// resolveRowCellPaths parses comma-separated file/glob targets from column 2,
// stripping trailing ":N" / ":N-M" line references and inheriting the prior
// token's directory for bare filenames (#6681).
func resolveRowCellPaths(pathCell string) []string {
	var parts []string
	if strings.Contains(pathCell, ",") {
		parts = strings.Split(pathCell, ",")
	} else {
		parts = []string{pathCell}
	}
	var resolved []string
	prevDir := ""
	for _, rawPart := range parts {
		part := strings.TrimSpace(rawPart)
		if part == "" {
			continue
		}
		token := part
		if sp := strings.IndexByte(part, ' '); sp >= 0 {
			token = part[:sp]
		}
		if m := lineRangeSuffixRE.FindStringSubmatch(token); m != nil {
			token = m[1]
		}
		if token == "" {
			continue
		}
		if slash := strings.LastIndexByte(token, '/'); slash >= 0 {
			prevDir = token[:slash]
		} else if prevDir != "" {
			token = prevDir + "/" + token
		}
		resolved = append(resolved, token)
	}
	return resolved
}

// pathTargetExists reports whether token names an existing regular file under
// repoRoot, or (for tokens containing '*') matches at least one filesystem path.
func pathTargetExists(repoRoot, token string) bool {
	full := filepath.Join(repoRoot, filepath.FromSlash(token))
	if strings.Contains(token, "*") {
		matches, err := filepath.Glob(full)
		return err == nil && len(matches) > 0
	}
	return fileExists(full)
}

// pathCoversFile reports whether a single resolved doc token covers a new-stage
// repo-relative file, keeping '*' confined to one path segment (matching
// filepath.Glob / bash compgen -G, #6681).
func pathCoversFile(repoRoot, rowPath, file string) bool {
	if !strings.Contains(rowPath, "*") {
		return file == rowPath
	}
	matches, err := filepath.Glob(filepath.Join(repoRoot, filepath.FromSlash(rowPath)))
	if err != nil {
		return false
	}
	for _, match := range matches {
		rel, err := filepath.Rel(repoRoot, match)
		if err != nil {
			continue
		}
		if filepath.ToSlash(rel) == file {
			return true
		}
	}
	return false
}

func sortedKeys(m map[string]struct{}) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// diffSorted returns items present in left that are absent from right.
func diffSorted(left, right []string) []string {
	rightSet := make(map[string]struct{}, len(right))
	for _, r := range right {
		rightSet[r] = struct{}{}
	}
	var onlyLeft []string
	for _, l := range left {
		if _, ok := rightSet[l]; !ok {
			onlyLeft = append(onlyLeft, l)
		}
	}
	return onlyLeft
}
