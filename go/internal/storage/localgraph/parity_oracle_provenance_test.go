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

func TestParityOracleRawPayloadsMatchGoldensAndProvenance(t *testing.T) {
	t.Parallel()

	provRaw, err := os.ReadFile(filepath.Join("testdata", "parity", "oracle_provenance.json"))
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

	var seenLangs []string
	for _, entry := range prov.Languages {
		seenLangs = append(seenLangs, entry.Language)
		rawBytes, err := os.ReadFile(filepath.Join("testdata", "parity", "oracle_raw", entry.Language+".parser.json"))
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

		goldenBytes, err := os.ReadFile(filepath.Join("testdata", "parity", entry.Language+".golden.json"))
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
			fxBytes, err := os.ReadFile(filepath.Join("testdata", "parity", "fixtures", fx.Fixture))
			if err != nil {
				t.Fatalf("%s read fixture %q: %v", entry.Language, fx.Fixture, err)
			}
			if got := sha256Hex(fxBytes); got != fx.FixtureSHA256 {
				t.Errorf("%s fixture %q sha256 = %q, raw oracle = %q", entry.Language, fx.Fixture, got, fx.FixtureSHA256)
			}
			decls, err := projectRawOracleBuckets(fx.Fixture, fx.Buckets)
			if err != nil {
				t.Fatalf("%s project %q: %v", entry.Language, fx.Fixture, err)
			}
			projected = append(projected, decls...)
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

func TestProjectRawOracleBucketsHandlesAllKindsAndCompanionObject(t *testing.T) {
	t.Parallel()

	buckets := map[string][]map[string]any{
		"classes": {
			{"name": "Engine", "declaration_kind": "struct", "line_number": int64(1), "end_line": int64(3)},
			{"name": "Mode", "declaration_kind": "enum", "line_number": 5, "end_line": 8},
			{"name": "Defaults", "declaration_kind": "object", "line_number": 10, "end_line": 12},
			{"name": "RawUnion", "declaration_kind": "union", "line_number": 14, "end_line": 16},
			{"name": "Companion", "declaration_kind": "companion_object", "line_number": 18, "end_line": 20},
			{"name": "FallbackClass", "declaration_kind": "unknown_future_kind", "line_number": float64(22), "end_line": float64(25)},
		},
		"records":      {{"name": "JobRecord", "line_number": 27, "end_line": 27}},
		"interfaces":   {{"name": "Runner", "line_number": 30, "end_line": 32}},
		"enums":        {{"name": "Stage", "line_number": 34, "end_line": 36}},
		"type_aliases": {{"name": "ScoreValue", "line_number": 38, "end_line": 38}},
		"functions": {
			{"name": "topFn", "line_number": 40, "end_line": 42},
			{"name": "run", "class_context": "Runner", "line_number": 44, "end_line": 46},
			{"name": "format", "context": "Helpers", "line_number": 48, "end_line": 50},
			{"name": "tick", "impl_context": "Engine", "line_number": 52, "end_line": 54},
			{"name": "traitMethod", "trait_context": "Runnable", "line_number": 56, "end_line": 58},
		},
	}

	got, err := projectRawOracleBuckets("synthetic.src", buckets)
	if err != nil {
		t.Fatalf("projectRawOracleBuckets unexpected error: %v", err)
	}
	sortProjectedDecls(got)
	want := []projectedDecl{
		{File: "synthetic.src", Name: "Engine", Kind: "struct", StartLine: 1, EndLine: 3},
		{File: "synthetic.src", Name: "Mode", Kind: "type", StartLine: 5, EndLine: 8},
		{File: "synthetic.src", Name: "Defaults", Kind: "type", StartLine: 10, EndLine: 12},
		{File: "synthetic.src", Name: "RawUnion", Kind: "type", StartLine: 14, EndLine: 16},
		{File: "synthetic.src", Name: "FallbackClass", Kind: "class", StartLine: 22, EndLine: 25},
		{File: "synthetic.src", Name: "JobRecord", Kind: "class", StartLine: 27, EndLine: 27},
		{File: "synthetic.src", Name: "Runner", Kind: "interface", StartLine: 30, EndLine: 32},
		{File: "synthetic.src", Name: "Stage", Kind: "type", StartLine: 34, EndLine: 36},
		{File: "synthetic.src", Name: "ScoreValue", Kind: "type", StartLine: 38, EndLine: 38},
		{File: "synthetic.src", Name: "topFn", Kind: "function", StartLine: 40, EndLine: 42},
		{File: "synthetic.src", Name: "run", Kind: "method", Receiver: "Runner", StartLine: 44, EndLine: 46},
		{File: "synthetic.src", Name: "format", Kind: "method", Receiver: "Helpers", StartLine: 48, EndLine: 50},
		{File: "synthetic.src", Name: "tick", Kind: "method", Receiver: "Engine", StartLine: 52, EndLine: 54},
		{File: "synthetic.src", Name: "traitMethod", Kind: "method", Receiver: "Runnable", StartLine: 56, EndLine: 58},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("projectRawOracleBuckets mismatch:\n  got:  %+v\n  want: %+v", got, want)
	}
}

func TestExtractAndProjectRawOracleBucketsRejectUnknownBucket(t *testing.T) {
	t.Parallel()

	payload := map[string]any{
		"lang":           "kotlin",
		"imports":        []map[string]any{{"name": "kotlin.io"}},
		"classes":        []map[string]any{{"name": "Svc", "line_number": 1, "end_line": 2}},
		"sealed_classes": []map[string]any{{"name": "Event", "line_number": 4, "end_line": 6}},
	}
	if _, err := extractDeclarationBuckets(payload); err == nil {
		t.Fatal("extractDeclarationBuckets accepted unknown bucket sealed_classes, want error")
	}

	rawBuckets := map[string][]map[string]any{
		"sealed_classes": {{"name": "Event", "line_number": 4, "end_line": 6}},
	}
	if _, err := projectRawOracleBuckets("synthetic.kt", rawBuckets); err == nil {
		t.Fatal("projectRawOracleBuckets accepted unknown bucket sealed_classes, want error")
	}
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
