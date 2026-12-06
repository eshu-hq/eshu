// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package invariants

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const (
	telemetryInstrumentsDir    = "go/internal/telemetry"
	telemetryMetricsDocPath    = "docs/public/reference/telemetry/metrics.md"
	telemetryReadmeDocPath     = "go/internal/telemetry/README.md"
	telemetryDocsAllowlistPath = "go/internal/invariants/testdata/telemetry_docs_parity_allowlist.tsv"

	// Shrink-only ceilings on pre-existing documentation gaps in
	// telemetryDocsAllowlistPath. Lower these whenever pre-existing metrics are
	// documented or retired; never raise them for new metrics.
	maxTelemetryMissingMetricsDoc = 703
	maxTelemetryMissingReadmeDoc  = 630
)

var telemetryMetricLiteralPattern = regexp.MustCompile(`^eshu_dp_[a-z0-9_]+$`)

// extractRegisteredTelemetryMetrics parses all non-test instruments*.go files
// under <root>/go/internal/telemetry and returns every unique "eshu_dp_*"
// string literal mapped to its first file:line occurrence.
func extractRegisteredTelemetryMetrics(root string) (map[string]string, error) {
	dir := filepath.Join(root, filepath.FromSlash(telemetryInstrumentsDir))
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", telemetryInstrumentsDir, err)
	}
	metrics := map[string]string{}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if !strings.HasPrefix(name, "instruments") || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		fullPath := filepath.Join(dir, name)
		repoRel := telemetryInstrumentsDir + "/" + name
		fset := token.NewFileSet()
		parsed, err := parser.ParseFile(fset, fullPath, nil, parser.SkipObjectResolution)
		if err != nil {
			return nil, fmt.Errorf("parse %s: %w", repoRel, err)
		}
		ast.Inspect(parsed, func(n ast.Node) bool {
			lit, ok := n.(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return true
			}
			val, err := strconv.Unquote(lit.Value)
			if err != nil || !telemetryMetricLiteralPattern.MatchString(val) {
				return true
			}
			if _, exists := metrics[val]; !exists {
				metrics[val] = fmt.Sprintf("%s:%d", repoRel, fset.Position(lit.Pos()).Line)
			}
			return true
		})
	}
	return metrics, nil
}

// parseTelemetryDocsAllowlist decodes telemetry_docs_parity_allowlist.tsv into
// separate per-doc allowlists.
func parseTelemetryDocsAllowlist(data []byte) (allowMetrics, allowReadme map[string]bool, err error) {
	allowMetrics = map[string]bool{}
	allowReadme = map[string]bool{}
	seen := map[string]bool{}
	for idx, rawLine := range strings.Split(string(data), "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		cols := strings.Split(line, "\t")
		if len(cols) != 2 {
			return nil, nil, fmt.Errorf("allowlist line %d: got %d columns, want 2", idx+1, len(cols))
		}
		metric, scope := cols[0], cols[1]
		if !telemetryMetricLiteralPattern.MatchString(metric) {
			return nil, nil, fmt.Errorf("allowlist line %d: invalid metric name %q", idx+1, metric)
		}
		if seen[metric] {
			return nil, nil, fmt.Errorf("allowlist line %d: duplicate metric %q", idx+1, metric)
		}
		seen[metric] = true
		switch scope {
		case "both":
			allowMetrics[metric] = true
			allowReadme[metric] = true
		case "metrics_md":
			allowMetrics[metric] = true
		case "readme_md":
			allowReadme[metric] = true
		default:
			return nil, nil, fmt.Errorf("allowlist line %d: unknown scope %q (want both, metrics_md, or readme_md)", idx+1, scope)
		}
	}
	return allowMetrics, allowReadme, nil
}

// telemetryDocsParityProblems checks that every eshu_dp_* metric registered in
// go/internal/telemetry/instruments*.go appears in both
// docs/public/reference/telemetry/metrics.md and
// go/internal/telemetry/README.md (outside the shrink-only allowlists).
func telemetryDocsParityProblems(
	root string,
	allowMetrics, allowReadme map[string]bool,
	maxMissingMetrics, maxMissingReadme int,
) (int, []string, error) {
	metrics, err := extractRegisteredTelemetryMetrics(root)
	if err != nil {
		return 0, nil, err
	}
	if len(metrics) == 0 {
		return 0, []string{"no eshu_dp_* metrics found in " + telemetryInstrumentsDir + "/instruments*.go"}, nil
	}
	metricsDoc, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(telemetryMetricsDocPath)))
	if err != nil {
		return 0, nil, fmt.Errorf("read %s: %w", telemetryMetricsDocPath, err)
	}
	readmeDoc, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(telemetryReadmeDocPath)))
	if err != nil {
		return 0, nil, fmt.Errorf("read %s: %w", telemetryReadmeDocPath, err)
	}

	var found []string
	if len(allowMetrics) > maxMissingMetrics {
		found = append(found, fmt.Sprintf("%s allows %d metrics.md gaps, exceeds ratchet ceiling %d",
			telemetryDocsAllowlistPath, len(allowMetrics), maxMissingMetrics))
	}
	if len(allowReadme) > maxMissingReadme {
		found = append(found, fmt.Sprintf("%s allows %d telemetry/README.md gaps, exceeds ratchet ceiling %d",
			telemetryDocsAllowlistPath, len(allowReadme), maxMissingReadme))
	}

	for metric, loc := range metrics {
		inMetrics := containsWord(metricsDoc, metric)
		inReadme := containsWord(readmeDoc, metric)
		if !inMetrics && !allowMetrics[metric] {
			found = append(found, fmt.Sprintf("metric %q (%s) is missing from %s; document it there (do not add to allowlist)",
				metric, loc, telemetryMetricsDocPath))
		}
		if inMetrics && allowMetrics[metric] {
			found = append(found, fmt.Sprintf("allowlisted metric %q is now documented in %s; update %s to ratchet down",
				metric, telemetryMetricsDocPath, telemetryDocsAllowlistPath))
		}
		if !inReadme && !allowReadme[metric] {
			found = append(found, fmt.Sprintf("metric %q (%s) is missing from %s; document it there (do not add to allowlist)",
				metric, loc, telemetryReadmeDocPath))
		}
		if inReadme && allowReadme[metric] {
			found = append(found, fmt.Sprintf("allowlisted metric %q is now documented in %s; update %s to ratchet down",
				metric, telemetryReadmeDocPath, telemetryDocsAllowlistPath))
		}
	}

	seenRetired := map[string]bool{}
	for _, list := range []map[string]bool{allowMetrics, allowReadme} {
		for metric := range list {
			if _, exists := metrics[metric]; !exists && !seenRetired[metric] {
				seenRetired[metric] = true
				found = append(found, fmt.Sprintf("allowlisted metric %q is no longer registered in %s/instruments*.go; remove it from %s to ratchet down",
					metric, telemetryInstrumentsDir, telemetryDocsAllowlistPath))
			}
		}
	}

	slices.Sort(found)
	return len(metrics), found, nil
}

func TestTelemetryDocsParity(t *testing.T) {
	t.Parallel()
	allowMetrics, allowReadme, err := parseTelemetryDocsAllowlist(readRepoFile(t, telemetryDocsAllowlistPath))
	if err != nil {
		t.Fatal(err)
	}
	total, found, err := telemetryDocsParityProblems(
		repoRoot,
		allowMetrics,
		allowReadme,
		maxTelemetryMissingMetricsDoc,
		maxTelemetryMissingReadmeDoc,
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("checked %d registered eshu_dp_* metrics (allowlisted gaps: %d metrics.md, %d telemetry/README.md)",
		total, len(allowMetrics), len(allowReadme))
	report(t, found)
}

func TestTelemetryDocsParitySeeded(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name              string
		files             map[string]string
		allowMetrics      map[string]bool
		allowReadme       map[string]bool
		maxMissingMetrics int
		maxMissingReadme  int
		want              string
	}{
		{
			name: "documented in both metrics.md and README.md passes",
			files: map[string]string{
				"go/internal/telemetry/instruments.go":       "package telemetry\nconst m = \"eshu_dp_example_total\"\n",
				"go/internal/telemetry/instruments_test.go":  "package telemetry\nconst ignored = \"eshu_dp_test_only_total\"\n",
				"docs/public/reference/telemetry/metrics.md": "| `eshu_dp_example_total` | counter |\n",
				"go/internal/telemetry/README.md":            "- `eshu_dp_example_total`\n",
			},
		},
		{
			name: "missing from telemetry README.md fails",
			files: map[string]string{
				"go/internal/telemetry/instruments_new.go":   "package telemetry\nconst m = \"eshu_dp_new_signal_total\"\n",
				"docs/public/reference/telemetry/metrics.md": "| `eshu_dp_new_signal_total` | counter |\n",
				"go/internal/telemetry/README.md":            "# Telemetry\n",
			},
			want: `metric "eshu_dp_new_signal_total" (go/internal/telemetry/instruments_new.go:2) is missing from go/internal/telemetry/README.md`,
		},
		{
			name: "missing from public metrics.md fails",
			files: map[string]string{
				"go/internal/telemetry/instruments.go":       "package telemetry\nconst m = \"eshu_dp_new_signal_total\"\n",
				"docs/public/reference/telemetry/metrics.md": "# Metrics\n",
				"go/internal/telemetry/README.md":            "- `eshu_dp_new_signal_total`\n",
			},
			want: `metric "eshu_dp_new_signal_total" (go/internal/telemetry/instruments.go:2) is missing from docs/public/reference/telemetry/metrics.md`,
		},
		{
			name: "prefix-only substring does not satisfy whole-word doc check",
			files: map[string]string{
				"go/internal/telemetry/instruments.go":       "package telemetry\nconst m = \"eshu_dp_foo\"\n",
				"docs/public/reference/telemetry/metrics.md": "`eshu_dp_foo_total`\n",
				"go/internal/telemetry/README.md":            "`eshu_dp_foo`\n",
			},
			want: `metric "eshu_dp_foo" (go/internal/telemetry/instruments.go:2) is missing from docs/public/reference/telemetry/metrics.md`,
		},
		{
			name: "allowlisted pre-existing gap passes",
			files: map[string]string{
				"go/internal/telemetry/instruments.go":       "package telemetry\nconst m = \"eshu_dp_legacy_total\"\n",
				"docs/public/reference/telemetry/metrics.md": "# Metrics\n",
				"go/internal/telemetry/README.md":            "# Telemetry\n",
			},
			allowMetrics:      map[string]bool{"eshu_dp_legacy_total": true},
			allowReadme:       map[string]bool{"eshu_dp_legacy_total": true},
			maxMissingMetrics: 1,
			maxMissingReadme:  1,
		},
		{
			name: "allowlisted metric documented later prompts shrink",
			files: map[string]string{
				"go/internal/telemetry/instruments.go":       "package telemetry\nconst m = \"eshu_dp_legacy_total\"\n",
				"docs/public/reference/telemetry/metrics.md": "`eshu_dp_legacy_total`\n",
				"go/internal/telemetry/README.md":            "`eshu_dp_legacy_total`\n",
			},
			allowMetrics:      map[string]bool{},
			allowReadme:       map[string]bool{"eshu_dp_legacy_total": true},
			maxMissingMetrics: 1,
			maxMissingReadme:  1,
			want:              `allowlisted metric "eshu_dp_legacy_total" is now documented in go/internal/telemetry/README.md`,
		},
		{
			name: "retired allowlisted metric prompts shrink",
			files: map[string]string{
				"go/internal/telemetry/instruments.go":       "package telemetry\nconst m = \"eshu_dp_live_total\"\n",
				"docs/public/reference/telemetry/metrics.md": "`eshu_dp_live_total`\n",
				"go/internal/telemetry/README.md":            "`eshu_dp_live_total`\n",
			},
			allowMetrics:      map[string]bool{"eshu_dp_deleted_total": true},
			allowReadme:       map[string]bool{},
			maxMissingMetrics: 1,
			maxMissingReadme:  1,
			want:              `allowlisted metric "eshu_dp_deleted_total" is no longer registered`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			_, got, err := telemetryDocsParityProblems(
				writeTree(t, tt.files),
				tt.allowMetrics,
				tt.allowReadme,
				tt.maxMissingMetrics,
				tt.maxMissingReadme,
			)
			expect(t, got, err, tt.want)
		})
	}
}
