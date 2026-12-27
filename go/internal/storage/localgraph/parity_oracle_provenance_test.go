// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localgraph

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"
)

type oracleProvenanceManifest struct {
	SchemaVersion int                       `json:"schema_version"`
	ParserRepo    string                    `json:"parser_repo"`
	ParserCommit  string                    `json:"parser_commit"`
	Languages     []oracleProvenanceSummary `json:"languages"`
}

type oracleProvenanceSummary struct {
	Language     string `json:"language"`
	RawSHA256    string `json:"raw_sha256"`
	GoldenSHA256 string `json:"golden_sha256"`
}

type rawOracleDoc struct {
	Language     string             `json:"language"`
	ParserRepo   string             `json:"parser_repo"`
	ParserCommit string             `json:"parser_commit"`
	Fixtures     []rawOracleFixture `json:"fixtures"`
}

type rawOracleFixture struct {
	Fixture       string                      `json:"fixture"`
	FixtureSHA256 string                      `json:"fixture_sha256"`
	Buckets       map[string][]map[string]any `json:"buckets"`
}

type projectedDecl struct {
	File      string `json:"file"`
	Name      string `json:"name"`
	Kind      string `json:"kind"`
	Receiver  string `json:"receiver,omitempty"`
	StartLine int    `json:"start_line"`
	EndLine   int    `json:"end_line"`
}

func TestParityOracleRawPayloadsMatchGoldensAndProvenance(t *testing.T) {
	t.Parallel()

	parityDir := filepath.Join("testdata", "parity")
	provRaw, err := os.ReadFile(filepath.Join(parityDir, "oracle_provenance.json"))
	if err != nil {
		t.Fatalf("read oracle_provenance.json: %v", err)
	}
	var prov oracleProvenanceManifest
	if err := json.Unmarshal(provRaw, &prov); err != nil {
		t.Fatalf("unmarshal oracle_provenance.json: %v", err)
	}
	if prov.SchemaVersion != 1 || len(prov.ParserCommit) != 40 || prov.ParserRepo == "" {
		t.Fatalf("invalid provenance header: %+v", prov)
	}

	scriptPath := filepath.Join("..", "..", "..", "..", "scripts", "resnapshot-localgraph-parity-oracle.sh")
	scriptBytes, err := os.ReadFile(scriptPath)
	if err != nil {
		t.Fatalf("read resnapshot script %q: %v", scriptPath, err)
	}
	if !strings.Contains(string(scriptBytes), prov.ParserCommit) {
		t.Fatalf("resnapshot script %q does not pin parser_commit %q", scriptPath, prov.ParserCommit)
	}

	var seenLangs []string
	for _, entry := range prov.Languages {
		seenLangs = append(seenLangs, entry.Language)
		rawPath := filepath.Join(parityDir, "oracle_raw", entry.Language+".parser.json")
		rawBytes, err := os.ReadFile(rawPath)
		if err != nil {
			t.Fatalf("%s read raw oracle: %v", entry.Language, err)
		}
		if got := sha256Hex(rawBytes); got != entry.RawSHA256 {
			t.Errorf("%s raw_sha256 = %q, provenance = %q", entry.Language, got, entry.RawSHA256)
		}
		var rawDoc rawOracleDoc
		if err := json.Unmarshal(rawBytes, &rawDoc); err != nil {
			t.Fatalf("%s unmarshal raw oracle: %v", entry.Language, err)
		}
		if rawDoc.Language != entry.Language || rawDoc.ParserCommit != prov.ParserCommit {
			t.Errorf("%s raw oracle header mismatch: got (%q,%q) want (%q,%q)",
				entry.Language, rawDoc.Language, rawDoc.ParserCommit, entry.Language, prov.ParserCommit)
		}

		goldenPath := filepath.Join(parityDir, entry.Language+".golden.json")
		goldenBytes, err := os.ReadFile(goldenPath)
		if err != nil {
			t.Fatalf("%s read golden: %v", entry.Language, err)
		}
		if got := sha256Hex(goldenBytes); got != entry.GoldenSHA256 {
			t.Errorf("%s golden_sha256 = %q, provenance = %q", entry.Language, got, entry.GoldenSHA256)
		}
		var golden struct {
			Language           string          `json:"language"`
			ParityProven       bool            `json:"parity_proven"`
			Fixtures           []string        `json:"fixtures"`
			ParserDeclarations []projectedDecl `json:"parser_declarations"`
		}
		if err := json.Unmarshal(goldenBytes, &golden); err != nil {
			t.Fatalf("%s unmarshal golden: %v", entry.Language, err)
		}
		if !golden.ParityProven {
			t.Errorf("%s golden parity_proven = false, want true", entry.Language)
		}

		var projected []projectedDecl
		var rawFixtures []string
		for _, fx := range rawDoc.Fixtures {
			rawFixtures = append(rawFixtures, fx.Fixture)
			fxBytes, err := os.ReadFile(filepath.Join(parityDir, "fixtures", fx.Fixture))
			if err != nil {
				t.Fatalf("%s read fixture %q: %v", entry.Language, fx.Fixture, err)
			}
			if got := sha256Hex(fxBytes); got != fx.FixtureSHA256 {
				t.Errorf("%s fixture %q sha256 = %q, raw oracle = %q", entry.Language, fx.Fixture, got, fx.FixtureSHA256)
			}
			projected = append(projected, projectRawOracleBuckets(fx.Fixture, fx.Buckets)...)
		}
		if !slices.Equal(rawFixtures, golden.Fixtures) {
			t.Errorf("%s fixtures mismatch: raw=%v golden=%v", entry.Language, rawFixtures, golden.Fixtures)
		}
		sortProjectedDecls(projected)
		want := append([]projectedDecl(nil), golden.ParserDeclarations...)
		sortProjectedDecls(want)
		if !slices.Equal(projected, want) {
			t.Errorf("%s projected raw oracle != golden parser_declarations:\n  got:  %+v\n  want: %+v",
				entry.Language, projected, want)
		}
	}

	slices.Sort(seenLangs)
	if got := ParityProvenTreeSitterLanguages(); !slices.Equal(got, seenLangs) {
		t.Fatalf("ParityProvenTreeSitterLanguages() = %v, provenance languages = %v", got, seenLangs)
	}
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func projectRawOracleBuckets(file string, buckets map[string][]map[string]any) []projectedDecl {
	var out []projectedDecl
	appendRow := func(name, kind, receiver string, start, end int) {
		name = strings.TrimSpace(name)
		if name == "" {
			return
		}
		if end < start {
			end = start
		}
		out = append(out, projectedDecl{
			File:      file,
			Name:      name,
			Kind:      kind,
			Receiver:  strings.TrimSpace(receiver),
			StartLine: start,
			EndLine:   end,
		})
	}
	strField := func(m map[string]any, key string) string {
		s, _ := m[key].(string)
		return strings.TrimSpace(s)
	}
	intField := func(m map[string]any, key string) int {
		switch v := m[key].(type) {
		case float64:
			return int(v)
		case int:
			return v
		default:
			return 0
		}
	}
	for _, r := range buckets["classes"] {
		switch strField(r, "declaration_kind") {
		case "struct":
			appendRow(strField(r, "name"), "struct", "", intField(r, "line_number"), intField(r, "end_line"))
		case "enum", "object", "union":
			appendRow(strField(r, "name"), "type", "", intField(r, "line_number"), intField(r, "end_line"))
		case "companion_object":
			continue
		default:
			appendRow(strField(r, "name"), "class", "", intField(r, "line_number"), intField(r, "end_line"))
		}
	}
	for _, r := range buckets["structs"] {
		appendRow(strField(r, "name"), "struct", "", intField(r, "line_number"), intField(r, "end_line"))
	}
	for _, r := range buckets["records"] {
		appendRow(strField(r, "name"), "class", "", intField(r, "line_number"), intField(r, "end_line"))
	}
	for _, b := range []string{"interfaces", "traits", "protocols"} {
		for _, r := range buckets[b] {
			appendRow(strField(r, "name"), "interface", "", intField(r, "line_number"), intField(r, "end_line"))
		}
	}
	for _, b := range []string{"enums", "unions", "typedefs", "type_aliases"} {
		for _, r := range buckets[b] {
			appendRow(strField(r, "name"), "type", "", intField(r, "line_number"), intField(r, "end_line"))
		}
	}
	for _, r := range buckets["modules"] {
		appendRow(strField(r, "name"), "module", "", intField(r, "line_number"), intField(r, "end_line"))
	}
	for _, r := range buckets["functions"] {
		receiver := strField(r, "class_context")
		if receiver == "" {
			receiver = strField(r, "context")
		}
		if receiver == "" {
			receiver = strField(r, "impl_context")
		}
		if receiver == "" {
			receiver = strField(r, "trait_context")
		}
		kind := "function"
		if receiver != "" {
			kind = "method"
		}
		appendRow(strField(r, "name"), kind, receiver, intField(r, "line_number"), intField(r, "end_line"))
	}
	return out
}

func sortProjectedDecls(decls []projectedDecl) {
	sort.Slice(decls, func(i, j int) bool {
		if decls[i].File != decls[j].File {
			return decls[i].File < decls[j].File
		}
		if decls[i].StartLine != decls[j].StartLine {
			return decls[i].StartLine < decls[j].StartLine
		}
		if decls[i].Kind != decls[j].Kind {
			return decls[i].Kind < decls[j].Kind
		}
		if decls[i].Receiver != decls[j].Receiver {
			return decls[i].Receiver < decls[j].Receiver
		}
		return decls[i].Name < decls[j].Name
	})
}
