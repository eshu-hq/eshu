// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package parserkit

import (
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

const (
	parserBackingSpecPath   = "specs/parser-backing-ledger.v1.yaml"
	languageFeatureSpecPath = "specs/language-feature-parity-ledger.v1.yaml"
	fullCapabilityHeader    = "| Capability | ID | Status | Extracted Bucket/Key | Required Fields | Graph Surface | Unit Coverage | Integration Coverage | Rationale |"
	compactCapabilityHeader = "| Capability | ID | Status | Evidence | Current truth |"
)

func supportMaturityRel() string {
	return "docs/public/languages/support-maturity.md"
}

var (
	requiredBackingParsers = []string{"cloudformation", "dockerfile", "hcl", "yaml"}
	validParserBackings    = map[string]bool{
		"tree-sitter-backed":                 true,
		"structured-parser-backed-exception": true,
		"official-format-ast-exception":      true,
		"content-metadata-exception":         true,
	}
)

type parserBackingLedger struct {
	ParserBacking []parserBackingRow `yaml:"parser_backing"`
}

type parserBackingRow struct {
	Parser              string   `yaml:"parser"`
	ImplementationClass string   `yaml:"implementation_class"`
	NoProviderRequired  *bool    `yaml:"no_provider_required"`
	SourceFiles         []string `yaml:"source_files"`
	TestFiles           []string `yaml:"test_files"`
	Docs                []string `yaml:"docs"`
}

type languageFeatureLedger struct {
	LanguageFeatures []languageFeatureRow `yaml:"language_features"`
}

type languageFeatureRow struct {
	Language           string   `yaml:"language"`
	DocsClaim          string   `yaml:"docs_claim"`
	ParserBacking      string   `yaml:"parser_backing"`
	NoProviderRequired *bool    `yaml:"no_provider_required"`
	SupportedFeatures  []string `yaml:"supported_features"`
	PartialFeatures    []string `yaml:"partial_features"`
	DerivedFeatures    []string `yaml:"derived_features"`
	SourceFiles        []string `yaml:"source_files"`
	TestFiles          []string `yaml:"test_files"`
	Docs               []string `yaml:"docs"`
	ReadSurfaces       []string `yaml:"read_surfaces"`
}

func trimCell(value string) string {
	value = strings.TrimSpace(value)
	return strings.ReplaceAll(value, "`", "")
}

func lowerCell(value string) string {
	return strings.ToLower(trimCell(value))
}

func isBlankCell(value string) bool {
	v := lowerCell(value)
	return v == "" || v == "-"
}

func requireDocText(repoRoot, relPath, text, label string, stderr io.Writer) bool {
	full := filepath.Join(repoRoot, relPath)
	raw, err := os.ReadFile(full) // #nosec G304 -- repo-confined fixed doc path
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "verify-parser-relationship-kit: missing required doc %s\n", relPath)
		return false
	}
	if !strings.Contains(string(raw), text) {
		_, _ = fmt.Fprintf(stderr, "verify-parser-relationship-kit: %s missing %s\n", relPath, label)
		return false
	}
	return true
}

func requireDocRegex(repoRoot, relPath string, re *regexp.Regexp, label string, stderr io.Writer) bool {
	full := filepath.Join(repoRoot, relPath)
	raw, err := os.ReadFile(full) // #nosec G304 -- repo-confined fixed doc path
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "verify-parser-relationship-kit: missing required doc %s\n", relPath)
		return false
	}
	if !re.Match(raw) {
		_, _ = fmt.Fprintf(stderr, "verify-parser-relationship-kit: %s missing %s\n", relPath, label)
		return false
	}
	return true
}

func validateRequiredDocs(repoRoot string, stderr io.Writer) bool {
	checks := []struct {
		file, text, label string
	}{
		{"docs/public/contributing-language-support.md", "Parse-only behavior is not supported query behavior", "parse-only support boundary"},
		{"docs/public/contributing-language-support.md", "Support-Maturity Promotion Rules", "support-maturity promotion rules"},
		{"docs/public/contributing-language-support.md", "Query DSL And Language Page Updates", "query DSL update expectations"},
		{"docs/public/contributing-language-support.md", "Dynamic And Framework Guardrails", "dynamic import/plugin/reflection guardrails"},
		{"docs/public/reference/language-query-dsl.md", "Adding Or Promoting Language Query Support", "language query promotion rules"},
		{"docs/public/reference/relationship-mapping.md", "Relationship Extractor Contribution Kit", "relationship contribution kit"},
		{"docs/public/reference/relationship-mapping.md", "positive, negative, and ambiguous", "positive/negative/ambiguous fixture rule"},
	}
	ok := true
	for _, c := range checks {
		if !requireDocText(repoRoot, c.file, c.text, c.label, stderr) {
			ok = false
		}
	}
	return ok
}

func validateParserBackingLedger(repoRoot string, stderr io.Writer) bool {
	ok := true
	maturityDoc := supportMaturityRel()
	if !requireDocText(repoRoot, maturityDoc, "Parser Backing Ledger", "parser backing ledger section", stderr) {
		ok = false
	}
	if !requireDocText(repoRoot, maturityDoc, "structured-parser-backed-exception", "structured-parser exception status", stderr) {
		ok = false
	}

	specRaw, specErr := os.ReadFile(filepath.Join(repoRoot, parserBackingSpecPath)) // #nosec G304 -- repo-confined fixed spec path
	var ledger parserBackingLedger
	rowsByParser := make(map[string]parserBackingRow)
	if specErr == nil {
		if yamlErr := yaml.Unmarshal(specRaw, &ledger); yamlErr == nil {
			for _, row := range ledger.ParserBacking {
				if _, exists := rowsByParser[row.Parser]; !exists {
					rowsByParser[row.Parser] = row
				}
			}
		}
	}

	for _, parserName := range requiredBackingParsers {
		rowRe := regexp.MustCompile(`(?m)^[ \t]*-[ \t]*parser:[ \t]*` + regexp.QuoteMeta(parserName) + `[ \t]*$`)
		if !requireDocRegex(repoRoot, parserBackingSpecPath, rowRe, "parser backing row for "+parserName, stderr) {
			ok = false
		}
		matRe := regexp.MustCompile(`(?m)^\|[ \t]*[^|]*` + regexp.QuoteMeta(parserName) + `[^|]*\|[ \t]*` + "`structured-parser-backed-exception`" + `.*specs/parser-backing-ledger\.v1\.yaml`)
		if !requireDocRegex(repoRoot, maturityDoc, matRe, "support-maturity backing row for "+parserName, stderr) {
			ok = false
		}
	}

	for _, parserName := range requiredBackingParsers {
		row, exists := rowsByParser[parserName]
		if !exists || row.ImplementationClass != "structured-parser-backed-exception" {
			_, _ = fmt.Fprintf(stderr, "verify-parser-relationship-kit: %s row must be structured-parser-backed-exception\n", parserName)
			ok = false
		}
		if !exists || row.NoProviderRequired == nil || !*row.NoProviderRequired {
			_, _ = fmt.Fprintf(stderr, "verify-parser-relationship-kit: %s row must declare no_provider_required: true\n", parserName)
			ok = false
		}
		if !validateBackingPathList(repoRoot, parserName, "source_files", row.SourceFiles, stderr) {
			ok = false
		}
		if !validateBackingPathList(repoRoot, parserName, "test_files", row.TestFiles, stderr) {
			ok = false
		}
		if !validateBackingPathList(repoRoot, parserName, "docs", row.Docs, stderr) {
			ok = false
		}
	}

	return ok
}

func validateLedgerPath(repoRoot, p string) error {
	if rel, isExternal := strings.CutPrefix(p, "eshu-parser:"); isExternal {
		rel = strings.TrimSpace(rel)
		if rel == "" || strings.HasPrefix(rel, "go/internal/parser") || strings.HasPrefix(rel, "internal/parser") {
			return fmt.Errorf("invalid external eshu-parser path %q", p)
		}
		return nil
	}
	_, err := os.Stat(filepath.Join(repoRoot, p))
	return err
}

func validateBackingPathList(repoRoot, parserName, key string, paths []string, stderr io.Writer) bool {
	found := false
	ok := true
	for _, p := range paths {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		found = true
		if err := validateLedgerPath(repoRoot, p); err != nil {
			_, _ = fmt.Fprintf(stderr, "verify-parser-relationship-kit: %s %s path does not exist: %s\n", parserName, key, p)
			ok = false
		}
	}
	if !found {
		_, _ = fmt.Fprintf(stderr, "verify-parser-relationship-kit: %s row missing non-empty %s\n", parserName, key)
		ok = false
	}
	return ok
}

func validateLanguageFeatureLedger(repoRoot string, stderr io.Writer) bool {
	ok := true
	maturityDoc := supportMaturityRel()
	if !requireDocText(repoRoot, maturityDoc, "Language Feature Parity Ledger", "language feature parity ledger section", stderr) {
		ok = false
	}
	if !requireDocText(repoRoot, maturityDoc, languageFeatureSpecPath, "language feature parity ledger link", stderr) {
		ok = false
	}
	specFull := filepath.Join(repoRoot, languageFeatureSpecPath)
	raw, err := os.ReadFile(specFull) // #nosec G304 -- repo-confined fixed spec path
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "verify-parser-relationship-kit: missing %s\n", languageFeatureSpecPath)
		return false
	}

	var ledger languageFeatureLedger
	if err := yaml.Unmarshal(raw, &ledger); err != nil {
		_, _ = fmt.Fprintf(stderr, "verify-parser-relationship-kit: parse %s: %v\n", languageFeatureSpecPath, err)
		return false
	}

	byDoc := make(map[string]languageFeatureRow, len(ledger.LanguageFeatures))
	for _, row := range ledger.LanguageFeatures {
		if !validateLanguageFeatureRow(repoRoot, row, stderr) {
			ok = false
		}
		if row.DocsClaim != "" {
			if _, exists := byDoc[row.DocsClaim]; !exists {
				byDoc[row.DocsClaim] = row
			}
		}
	}

	for _, fullPath := range listLanguageMarkdownFiles(repoRoot) {
		content, readErr := os.ReadFile(fullPath) // #nosec G304 -- walked under repo docs/public/languages
		if readErr != nil {
			_, _ = fmt.Fprintf(stderr, "verify-parser-relationship-kit: read %s: %v\n", fullPath, readErr)
			ok = false
			continue
		}
		if !strings.Contains(string(content), "| Capability | ID | Status |") {
			continue
		}
		if !validateLanguageFeatureTable(repoRoot, fullPath, string(content), byDoc, stderr) {
			ok = false
		}
	}
	return ok
}

func validateLanguageFeatureRow(repoRoot string, row languageFeatureRow, stderr io.Writer) bool {
	ok := true
	label := row.Language
	if label == "" {
		label = "unknown"
	}
	if !validParserBackings[row.ParserBacking] {
		_, _ = fmt.Fprintf(stderr, "verify-parser-relationship-kit: language feature %s has invalid parser_backing %s\n", label, row.ParserBacking)
		ok = false
	}
	if row.NoProviderRequired == nil || !*row.NoProviderRequired {
		_, _ = fmt.Fprintf(stderr, "verify-parser-relationship-kit: language feature %s must declare no_provider_required: true\n", label)
		ok = false
	}
	if !validateLanguageFeaturePaths(repoRoot, label, "source_files", row.SourceFiles, stderr) {
		ok = false
	}
	if !validateLanguageFeaturePaths(repoRoot, label, "test_files", row.TestFiles, stderr) {
		ok = false
	}
	if !validateLanguageFeaturePaths(repoRoot, label, "docs", row.Docs, stderr) {
		ok = false
	}
	hasReadSurface := false
	for _, rs := range row.ReadSurfaces {
		if strings.TrimSpace(rs) != "" {
			hasReadSurface = true
			break
		}
	}
	if !hasReadSurface {
		_, _ = fmt.Fprintf(stderr, "verify-parser-relationship-kit: language feature %s missing read_surfaces\n", label)
		ok = false
	}
	return ok
}

func validateLanguageFeaturePaths(repoRoot, label, key string, paths []string, stderr io.Writer) bool {
	found := false
	ok := true
	for _, p := range paths {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		found = true
		if err := validateLedgerPath(repoRoot, p); err != nil {
			_, _ = fmt.Fprintf(stderr, "verify-parser-relationship-kit: language feature %s %s path does not exist: %s\n", label, key, p)
			ok = false
		}
	}
	if !found {
		_, _ = fmt.Fprintf(stderr, "verify-parser-relationship-kit: language feature %s missing non-empty %s\n", label, key)
		ok = false
	}
	return ok
}

func validateLanguageFeatureTable(repoRoot, fullPath, content string, byDoc map[string]languageFeatureRow, stderr io.Writer) bool {
	ok := true
	relPath := filepath.ToSlash(strings.TrimPrefix(fullPath, repoRoot+string(filepath.Separator)))
	for _, line := range strings.Split(content, "\n") {
		line = strings.TrimRight(line, "\r")
		if !strings.HasPrefix(line, "|") || strings.HasPrefix(line, "| Capability ") || strings.HasPrefix(line, "| ---") {
			continue
		}
		cols := strings.Split(line, "|")
		if len(cols) < 4 {
			continue
		}
		feature := trimCell(cols[2])
		status := lowerCell(cols[3])
		if feature == "" {
			continue
		}
		switch status {
		case "supported", "partial", "derived":
			row, exists := byDoc[relPath]
			if !exists {
				_, _ = fmt.Fprintf(stderr, "verify-parser-relationship-kit: %s has supported language claims but no language feature ledger row\n", fullPath)
				ok = false
				continue
			}
			var list []string
			switch status {
			case "supported":
				list = row.SupportedFeatures
			case "partial":
				list = row.PartialFeatures
			case "derived":
				list = row.DerivedFeatures
			}
			if !featureListContains(list, feature) {
				_, _ = fmt.Fprintf(stderr, "verify-parser-relationship-kit: %s claims %s as %s without matching language feature ledger row\n", fullPath, feature, status)
				ok = false
			}
		}
	}
	return ok
}

func featureListContains(list []string, target string) bool {
	for _, item := range list {
		if trimCell(item) == target {
			return true
		}
	}
	return false
}

func listLanguageMarkdownFiles(repoRoot string) []string {
	root := filepath.Join(repoRoot, "docs", "public", "languages")
	var files []string
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".md") {
			return nil
		}
		base := filepath.Base(p)
		if base == "feature-matrix.md" || base == "support-maturity.md" {
			return nil
		}
		files = append(files, p)
		return nil
	})
	sort.Strings(files)
	return files
}
