#!/usr/bin/env bash
# SPDX-License-Identifier: MIT
# Copyright (c) 2025-2026 eshu-hq
#
# Reproducibly regenerates or verifies the canonical eshu-parser raw payloads,
# provenance digests, and projected parser_declarations under
# go/internal/storage/localgraph/testdata/parity/ against a pinned
# eshu-hq/eshu-parser commit.
#
# Usage:
#   bash scripts/resnapshot-localgraph-parity-oracle.sh [--verify]
#
# Environment overrides:
#   ESHU_PARSER_DIR     Existing local checkout of eshu-hq/eshu-parser (optional)
#   ESHU_PARSER_REPO    Git URL when cloning (default: https://github.com/eshu-hq/eshu-parser.git)
#   ESHU_PARSER_COMMIT  Pinned eshu-parser commit SHA (default below)

set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
PARITY_DIR="${REPO_ROOT}/go/internal/storage/localgraph/testdata/parity"
ESHU_PARSER_REPO="${ESHU_PARSER_REPO:-https://github.com/eshu-hq/eshu-parser.git}"
ESHU_PARSER_COMMIT="${ESHU_PARSER_COMMIT:-eb87d434142a41db46c6a222eef35eb1f380e5d8}"
VERIFY_ONLY=0

if [[ "${1:-}" == "--verify" ]]; then
  VERIFY_ONLY=1
elif [[ -n "${1:-}" ]]; then
  echo "usage: $0 [--verify]" >&2
  exit 2
fi

TMP_ROOT="$(mktemp -d)"
trap 'rm -rf "${TMP_ROOT}"' EXIT

if [[ -n "${ESHU_PARSER_DIR:-}" ]]; then
  PARSER_SRC="${ESHU_PARSER_DIR}"
else
  PARSER_SRC="${TMP_ROOT}/eshu-parser"
  git clone --quiet "${ESHU_PARSER_REPO}" "${PARSER_SRC}"
  git -C "${PARSER_SRC}" fetch --quiet origin "${ESHU_PARSER_COMMIT}"
  git -C "${PARSER_SRC}" checkout --quiet --detach "${ESHU_PARSER_COMMIT}"
fi

ACTUAL_SHA="$(git -C "${PARSER_SRC}" rev-parse HEAD)"
if [[ "${ACTUAL_SHA}" != "${ESHU_PARSER_COMMIT}" ]]; then
  echo "error: eshu-parser HEAD is ${ACTUAL_SHA}, want pinned ${ESHU_PARSER_COMMIT}" >&2
  exit 1
fi

HARNESS="${TMP_ROOT}/resnapshot.go"
cat > "${HARNESS}" <<'EOF'
package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	parser "github.com/eshu-hq/eshu-parser"
)

type canonicalDecl struct {
	File      string `json:"file"`
	Name      string `json:"name"`
	Kind      string `json:"kind"`
	Receiver  string `json:"receiver,omitempty"`
	StartLine int    `json:"start_line"`
	EndLine   int    `json:"end_line"`
}

type goldenDecl struct {
	File              string `json:"file"`
	Name              string `json:"name"`
	Kind              string `json:"kind"`
	Receiver          string `json:"receiver,omitempty"`
	Exported          bool   `json:"exported"`
	IsTest            bool   `json:"is_test"`
	StartLine         int    `json:"start_line"`
	EndLine           int    `json:"end_line"`
	DecoratorContains string `json:"decorator_contains,omitempty"`
}

type languageParityGolden struct {
	Language           string          `json:"language"`
	ParityProven       bool            `json:"parity_proven"`
	MismatchReason     string          `json:"mismatch_reason,omitempty"`
	Fixtures           []string        `json:"fixtures"`
	Forbidden          []string        `json:"forbidden_names"`
	Declarations       []goldenDecl    `json:"declarations"`
	ParserDeclarations []canonicalDecl `json:"parser_declarations"`
}

type rawOracleFixture struct {
	Fixture       string         `json:"fixture"`
	FixtureSHA256 string         `json:"fixture_sha256"`
	Buckets       map[string]any `json:"buckets"`
}

type rawOracleFile struct {
	Language          string             `json:"language"`
	ParserRepo        string             `json:"parser_repo"`
	ParserCommit      string             `json:"parser_commit"`
	Fixtures          []rawOracleFixture `json:"fixtures"`
}

type provenanceEntry struct {
	Language     string `json:"language"`
	RawSHA256    string `json:"raw_sha256"`
	GoldenSHA256 string `json:"golden_sha256"`
}

type provenanceManifest struct {
	SchemaVersion int               `json:"schema_version"`
	ParserRepo    string            `json:"parser_repo"`
	ParserCommit  string            `json:"parser_commit"`
	Languages     []provenanceEntry `json:"languages"`
}

var relevantBuckets = []string{
	"classes", "structs", "records", "interfaces", "traits", "protocols",
	"enums", "unions", "typedefs", "type_aliases", "modules", "functions",
}

func main() {
	parityDir := os.Args[1]
	parserRepo := os.Args[2]
	parserCommit := os.Args[3]
	verifyOnly := os.Args[4] == "1"

	engine, err := parser.DefaultEngine()
	if err != nil {
		panic(err)
	}
	rawDir := filepath.Join(parityDir, "oracle_raw")
	if !verifyOnly {
		if err := os.MkdirAll(rawDir, 0o755); err != nil {
			panic(err)
		}
	}

	langs := []string{"c", "cpp", "csharp", "java", "javascript", "kotlin", "php", "python", "ruby", "rust", "swift", "typescript"}
	var prov provenanceManifest
	prov.SchemaVersion = 1
	prov.ParserRepo = parserRepo
	prov.ParserCommit = parserCommit

	for _, lang := range langs {
		goldenPath := filepath.Join(parityDir, lang+".golden.json")
		rawGolden, err := os.ReadFile(goldenPath)
		if err != nil {
			panic(err)
		}
		var g languageParityGolden
		if err := json.Unmarshal(rawGolden, &g); err != nil {
			panic(err)
		}

		fixtureDir := filepath.Join(parityDir, "fixtures")
		rawDoc := rawOracleFile{
			Language:     lang,
			ParserRepo:   parserRepo,
			ParserCommit: parserCommit,
		}
		var decls []canonicalDecl
		for _, fixture := range g.Fixtures {
			fp := filepath.Join(fixtureDir, fixture)
			srcBytes, err := os.ReadFile(fp)
			if err != nil {
				panic(err)
			}
			fsum := sha256.Sum256(srcBytes)
			payload, err := engine.ParsePath(fixtureDir, fp, false, parser.Options{})
			if err != nil {
				panic(fmt.Errorf("%s/%s: %w", lang, fixture, err))
			}
			buckets := make(map[string]any, len(relevantBuckets))
			for _, b := range relevantBuckets {
				if rows, ok := payload[b].([]map[string]any); ok && len(rows) > 0 {
					buckets[b] = rows
				}
			}
			rawDoc.Fixtures = append(rawDoc.Fixtures, rawOracleFixture{
				Fixture:       fixture,
				FixtureSHA256: hex.EncodeToString(fsum[:]),
				Buckets:       buckets,
			})
			decls = append(decls, projectPayload(fixture, payload)...)
		}
		sortCanonicalDecls(decls)
		g.ParserDeclarations = decls

		rawBytes, err := json.MarshalIndent(rawDoc, "", "  ")
		if err != nil {
			panic(err)
		}
		rawBytes = append(rawBytes, '\n')
		rawPath := filepath.Join(rawDir, lang+".parser.json")

		goldenBytes, err := json.MarshalIndent(g, "", "  ")
		if err != nil {
			panic(err)
		}
		goldenBytes = append(goldenBytes, '\n')

		if verifyOnly {
			checkEqual(rawPath, rawBytes)
			checkEqual(goldenPath, goldenBytes)
		} else {
			if err := os.WriteFile(rawPath, rawBytes, 0o644); err != nil {
				panic(err)
			}
			if err := os.WriteFile(goldenPath, goldenBytes, 0o644); err != nil {
				panic(err)
			}
		}

		rsum := sha256.Sum256(rawBytes)
		gsum := sha256.Sum256(goldenBytes)
		prov.Languages = append(prov.Languages, provenanceEntry{
			Language:     lang,
			RawSHA256:    hex.EncodeToString(rsum[:]),
			GoldenSHA256: hex.EncodeToString(gsum[:]),
		})
	}

	provBytes, err := json.MarshalIndent(prov, "", "  ")
	if err != nil {
		panic(err)
	}
	provBytes = append(provBytes, '\n')
	provPath := filepath.Join(parityDir, "oracle_provenance.json")
	if verifyOnly {
		checkEqual(provPath, provBytes)
	} else {
		if err := os.WriteFile(provPath, provBytes, 0o644); err != nil {
			panic(err)
		}
	}
}

func checkEqual(path string, want []byte) {
	got, err := os.ReadFile(path)
	if err != nil {
		panic(fmt.Errorf("read %s: %w", path, err))
	}
	if string(got) != string(want) {
		panic(fmt.Errorf("drift detected in %s: re-run scripts/resnapshot-localgraph-parity-oracle.sh", path))
	}
}

func projectPayload(file string, payload map[string]any) []canonicalDecl {
	var out []canonicalDecl
	appendRow := func(name, kind, receiver string, start, end int) {
		name = strings.TrimSpace(name)
		if name == "" {
			return
		}
		if end < start {
			end = start
		}
		out = append(out, canonicalDecl{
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
		case int:
			return v
		case int64:
			return int(v)
		case float64:
			return int(v)
		default:
			return 0
		}
	}
	rows := func(bucket string) []map[string]any {
		r, _ := payload[bucket].([]map[string]any)
		return r
	}
	for _, r := range rows("classes") {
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
	for _, r := range rows("structs") {
		appendRow(strField(r, "name"), "struct", "", intField(r, "line_number"), intField(r, "end_line"))
	}
	for _, r := range rows("records") {
		appendRow(strField(r, "name"), "class", "", intField(r, "line_number"), intField(r, "end_line"))
	}
	for _, b := range []string{"interfaces", "traits", "protocols"} {
		for _, r := range rows(b) {
			appendRow(strField(r, "name"), "interface", "", intField(r, "line_number"), intField(r, "end_line"))
		}
	}
	for _, b := range []string{"enums", "unions", "typedefs", "type_aliases"} {
		for _, r := range rows(b) {
			appendRow(strField(r, "name"), "type", "", intField(r, "line_number"), intField(r, "end_line"))
		}
	}
	for _, r := range rows("modules") {
		appendRow(strField(r, "name"), "module", "", intField(r, "line_number"), intField(r, "end_line"))
	}
	for _, r := range rows("functions") {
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

func sortCanonicalDecls(decls []canonicalDecl) {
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
EOF

(
  cd "${PARSER_SRC}"
  CGO_ENABLED=1 CGO_CFLAGS="-O2 -g -std=gnu17" \
    go run "${HARNESS}" "${PARITY_DIR}" "${ESHU_PARSER_REPO}" "${ESHU_PARSER_COMMIT}" "${VERIFY_ONLY}"
)
