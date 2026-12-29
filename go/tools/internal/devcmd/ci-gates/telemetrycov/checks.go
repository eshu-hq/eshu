// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package telemetrycov

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

var (
	otelMetricCtorRE    = regexp.MustCompile(`\.(?:Int64|Float64)(?:Counter|Histogram|UpDownCounter|Gauge|ObservableGauge|ObservableCounter|ObservableUpDownCounter)\(\s*"(eshu_dp_[a-zA-Z0-9_]*)"`)
	syncFieldCtorRE     = regexp.MustCompile(`inst\.(\w+), err = meter\.(?:Int64|Float64)(?:Counter|Histogram|UpDownCounter|Gauge)\(`)
	bucketSepRowRE      = regexp.MustCompile(`^\|[-:|\s]+\|`)
	bucketNumRowRE      = regexp.MustCompile(`^\|.*\|.*[0-9].*\|`)
	bucketCol2RE        = regexp.MustCompile(`^\|[^|]*\|([^|]*)\|$`)
	float64SliceBlockRE = regexp.MustCompile(`\[\]float64\{[^}]+\}`)
	explicitBucketsRE   = regexp.MustCompile(`WithExplicitBucketBoundaries\([^)]+\)`)
	assignFloat64RE     = regexp.MustCompile(`=\s*\[\]float64\{([^}]+)\}`)
	explicitCallArgRE   = regexp.MustCompile(`WithExplicitBucketBoundaries\(([^)]+)\)`)
	identCharRE         = regexp.MustCompile(`[a-zA-Z_]`)
	whitespaceRE        = regexp.MustCompile(`\s+`)
)

// collectRegisteredMetricsAnywhere walks go/, sdk/, and examples/ for non-test
// Go files (excluding testdata/, fixtures/, hidden dirs, and vendor/) and
// returns sorted unique eshu_dp_* names passed to OTEL constructors (#5548).
func collectRegisteredMetricsAnywhere(repoRoot string) ([]string, error) {
	seen := make(map[string]struct{})
	for _, root := range []string{"go", "sdk", "examples"} {
		dir := filepath.Join(repoRoot, root)
		info, err := os.Stat(dir)
		if err != nil || !info.IsDir() {
			continue
		}
		if err := walkMetricsDir(dir, seen); err != nil {
			return nil, fmt.Errorf("walk %s for metrics: %w", root, err)
		}
	}
	return sortedKeys(seen), nil
}

func walkMetricsDir(dir string, seen map[string]struct{}) error {
	rootFS, err := os.OpenRoot(dir)
	if err != nil {
		return nil
	}
	defer func() { _ = rootFS.Close() }()

	return filepath.WalkDir(dir, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		name := d.Name()
		if d.IsDir() {
			if name == "testdata" || name == "fixtures" || name == "vendor" || (strings.HasPrefix(name, ".") && p != dir) {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Type()&fs.ModeSymlink != 0 || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			return nil
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return nil
		}
		raw, err := rootFS.ReadFile(rel)
		if err != nil {
			return nil
		}
		for _, m := range otelMetricCtorRE.FindAllSubmatch(raw, -1) {
			seen[string(m[1])] = struct{}{}
		}
		return nil
	})
}

// collectInstrumentsMetrics extracts sorted unique eshu_dp_* names registered
// in go/internal/telemetry/instruments.go.
func collectInstrumentsMetrics(instrumentsBytes []byte) []string {
	seen := make(map[string]struct{})
	for _, m := range otelMetricCtorRE.FindAllSubmatch(instrumentsBytes, -1) {
		seen[string(m[1])] = struct{}{}
	}
	return sortedKeys(seen)
}

type docRowSignal struct {
	token     string
	hasSignal bool
}

func buildDocRowSignals(allRows []string) []docRowSignal {
	var signals []docRowSignal
	for _, row := range allRows {
		cols := splitPipeRow(row)
		col2 := strings.TrimSpace(cellAt(cols, 2))
		if isDocTableHeaderOrSeparator(col2) || len(cols) < 5 {
			continue
		}
		metricCol := strings.TrimSpace(cellAt(cols, 3))
		hasSig := cellHasSignal(metricCol)
		for _, tok := range resolveRowCellPaths(col2) {
			if tok == "" {
				continue
			}
			signals = append(signals, docRowSignal{token: tok, hasSignal: hasSig})
		}
	}
	return signals
}

// checkNewStages implements check (3): every newly added pipeline-stage file
// must be covered by a doc row with a real signal.
func checkNewStages(repoRoot string, allRows, newStages []string) []string {
	if len(newStages) == 0 {
		return nil
	}
	signals := buildDocRowSignals(allRows)
	var findings []string
	for _, file := range newStages {
		covered := false
		hasSignal := false
		for _, s := range signals {
			if pathCoversFile(repoRoot, s.token, file) {
				covered = true
				if s.hasSignal {
					hasSignal = true
					break
				}
			}
		}
		if !covered {
			findings = append(findings, fmt.Sprintf("  - new stage file %s is not covered by any row in %s", file, coverageIndexTarget))
			continue
		}
		if !hasSignal {
			findings = append(findings, fmt.Sprintf("  - new stage file %s is mentioned in %s but the matching row has no eshu_dp_* metric or No-Observability-Change: marker", file, coverageIndexTarget))
		}
	}
	return findings
}

// checkStageTableRows implements check (3b): validates every stage-table row's
// structure, stage name, metric signal, category column, and path/glob targets.
func checkStageTableRows(repoRoot string, allRows []string) []string {
	var findings []string
	for _, row := range allRows {
		cols := splitPipeRow(row)
		n := len(cols)
		col2 := strings.TrimSpace(cellAt(cols, 2))
		if isDocTableHeaderOrSeparator(col2) {
			continue
		}
		if n < 5 {
			if numericBucketRowCell.MatchString(col2) {
				continue
			}
			stageName := strings.TrimSpace(cellAt(cols, 1))
			findings = append(findings, fmt.Sprintf("  - doc row %q in %s is malformed: expected 4 columns (stage, file/glob, metric, category), found %d", stageName, coverageIndexTarget, n-1))
			continue
		}

		stageName := strings.TrimSpace(cellAt(cols, 1))
		pathCell := col2
		if stageName == "" {
			findings = append(findings, fmt.Sprintf("  - doc row in %s is malformed: stage name (column 1) is blank", coverageIndexTarget))
		}

		metricCell := strings.TrimSpace(cellAt(cols, 3))
		if !cellHasSignal(metricCell) {
			findings = append(findings, fmt.Sprintf("  - doc row %q in %s is malformed: metric column is blank (expected an eshu_dp_* metric or a No-Observability-Change: marker)", stageName, coverageIndexTarget))
		}

		categoryCell := strings.TrimSpace(cellAt(cols, n-1))
		if categoryCell == "" {
			findings = append(findings, fmt.Sprintf("  - doc row %q in %s is malformed: category column (last column) is blank", stageName, coverageIndexTarget))
		}

		checkedAny := false
		for _, token := range resolveRowCellPaths(pathCell) {
			if token == "" {
				continue
			}
			checkedAny = true
			if !pathTargetExists(repoRoot, token) {
				findings = append(findings, fmt.Sprintf("  - doc row %q in %s names %s, which does not exist", stageName, coverageIndexTarget, token))
			}
		}
		if !checkedAny {
			findings = append(findings, fmt.Sprintf("  - doc row %q in %s is malformed: file/glob column is blank or names no real target", stageName, coverageIndexTarget))
		}
	}
	return findings
}

// checkSyncInstrumentEmission implements check (5): every synchronous
// instrument registered on inst.<Field> in instruments.go must be referenced as
// a whole-word identifier in at least one tracked non-test file under go/,
// sdk/, or examples/ outside instruments.go (#5548).
func checkSyncInstrumentEmission(repoRoot string, instrumentsBytes []byte) ([]string, error) {
	syncSet := make(map[string]struct{})
	for _, m := range syncFieldCtorRE.FindAllSubmatch(instrumentsBytes, -1) {
		syncSet[string(m[1])] = struct{}{}
	}
	if len(syncSet) == 0 {
		return nil, nil
	}
	syncFields := sortedKeys(syncSet)
	trackedFiles, err := trackedFilesForEmission(repoRoot)
	if err != nil {
		return nil, err
	}

	remaining := make(map[string]struct{}, len(syncFields))
	for _, f := range syncFields {
		remaining[f] = struct{}{}
	}

	for _, rel := range trackedFiles {
		if len(remaining) == 0 {
			break
		}
		raw, err := os.ReadFile(filepath.Join(repoRoot, filepath.FromSlash(rel))) // #nosec G304 -- git ls-files repo-confined path
		if err != nil {
			continue
		}
		scanWordTokens(raw, remaining)
	}

	if len(remaining) == len(syncFields) {
		return []string{fmt.Sprintf(
			"  - the instrument reference scan matched nothing at all across %d registered instruments. That is a search failure, not a repository full of dead metrics: check that git ls-files and token scan ran over %s/{go,sdk,examples}.",
			len(syncFields), repoRoot,
		)}, nil
	}

	if len(remaining) == 0 {
		return nil, nil
	}
	missing := sortedKeys(remaining)
	findings := make([]string, 0, len(missing))
	for _, field := range missing {
		findings = append(findings, fmt.Sprintf("  - instruments.go registers `%s` but nothing outside instruments.go references it: registered and documented, never emitted", field))
	}
	return findings, nil
}

// scanWordTokens removes from remaining every identifier matching a maximal
// ASCII word run ([A-Za-z0-9_]+) in buf, matching `rg -w -F` whole-word rules.
func scanWordTokens(buf []byte, remaining map[string]struct{}) {
	n := len(buf)
	i := 0
	for i < n && len(remaining) > 0 {
		for i < n && !isWordByte(buf[i]) {
			i++
		}
		start := i
		for i < n && isWordByte(buf[i]) {
			i++
		}
		if i > start {
			delete(remaining, string(buf[start:i]))
		}
	}
}

func isWordByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_'
}

// checkHistogramBuckets implements check (4): bidirectional agreement between
// documented histogram-buckets sections across docFiles and bucket definitions
// in instruments.go.
func checkHistogramBuckets(docFiles []string, instrumentsBytes []byte) ([]string, error) {
	docSet := make(map[string]struct{})
	for _, p := range docFiles {
		raw, err := os.ReadFile(p) // #nosec G304 -- repo-confined doc path
		if err != nil {
			return nil, fmt.Errorf("read doc file %s for buckets: %w", p, err)
		}
		lines := strings.Split(string(raw), "\n")
		start := -1
		for i, line := range lines {
			if strings.Contains(line, "<!-- eshu:metric:section=histogram-buckets -->") {
				start = i
				break
			}
		}
		if start < 0 {
			continue
		}
		end := len(lines)
		for i := start + 1; i < len(lines); i++ {
			if strings.Contains(lines[i], "<!-- eshu:metric:section=") {
				end = i
				break
			}
		}
		for _, line := range lines[start+1 : end] {
			line = strings.TrimSuffix(line, "\r")
			if bucketSepRowRE.MatchString(line) {
				continue
			}
			if bucketNumRowRE.MatchString(line) {
				if m := bucketCol2RE.FindStringSubmatch(line); m != nil {
					boundaries := strings.TrimSpace(m[1])
					if boundaries != "" {
						docSet[canonicalizeBuckets(boundaries)] = struct{}{}
					}
				}
			}
		}
	}

	text := string(instrumentsBytes)
	text = float64SliceBlockRE.ReplaceAllStringFunc(text, func(s string) string {
		return strings.ReplaceAll(s, "\n", " ")
	})
	text = explicitBucketsRE.ReplaceAllStringFunc(text, func(s string) string {
		return strings.ReplaceAll(s, "\n", " ")
	})

	codeSet := make(map[string]struct{})
	for _, m := range assignFloat64RE.FindAllStringSubmatch(text, -1) {
		raw := strings.TrimSpace(m[1])
		if raw != "" {
			codeSet[canonicalizeBuckets(raw)] = struct{}{}
		}
	}
	for _, m := range explicitCallArgRE.FindAllStringSubmatch(text, -1) {
		raw := strings.TrimSpace(m[1])
		if raw != "" && !identCharRE.MatchString(raw) {
			codeSet[canonicalizeBuckets(raw)] = struct{}{}
		}
	}

	docSorted := sortedKeys(docSet)
	codeSorted := sortedKeys(codeSet)

	var findings []string
	for _, c := range diffSorted(codeSorted, docSorted) {
		findings = append(findings, fmt.Sprintf("  - bucket set [%s] is in %s but not documented in %s", c, instrumentsRelPath, coverageIndexTarget))
	}
	for _, d := range diffSorted(docSorted, codeSorted) {
		findings = append(findings, fmt.Sprintf("  - bucket set [%s] is documented in %s but not defined in %s", d, coverageIndexTarget, instrumentsRelPath))
	}
	return findings, nil
}

func canonicalizeBuckets(raw string) string {
	cleaned := whitespaceRE.ReplaceAllString(raw, "")
	cleaned = strings.TrimSuffix(cleaned, ",")
	parts := make([]string, 0)
	for _, p := range strings.Split(cleaned, ",") {
		if p != "" {
			parts = append(parts, p)
		}
	}
	type sortItem struct {
		isNaN bool
		num   float64
		tok   string
	}
	items := make([]sortItem, len(parts))
	for i, p := range parts {
		if v, err := strconv.ParseFloat(p, 64); err == nil {
			items[i] = sortItem{num: v, tok: p}
		} else {
			items[i] = sortItem{isNaN: true, tok: p}
		}
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].isNaN != items[j].isNaN {
			return !items[i].isNaN
		}
		if !items[i].isNaN && items[i].num != items[j].num {
			return items[i].num < items[j].num
		}
		return items[i].tok < items[j].tok
	})
	for i, it := range items {
		parts[i] = it.tok
	}
	return strings.Join(parts, ",")
}
