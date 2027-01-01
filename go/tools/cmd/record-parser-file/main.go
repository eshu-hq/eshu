// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

const (
	repoRootPlaceholder            = "{{REPO_ROOT}}"
	defaultContentPolicyDigest     = "2c34bb0246f9a5885c163c3d049e55939e6ba684ba66a7417f7bda8348aef009"
	recordedFixtureSchemaVersion   = "1"
	recordedParserLanguageFallback = "unknown"
)

type recordedParserFixture struct {
	SchemaVersion       string         `json:"schema_version"`
	Language            string         `json:"language"`
	SourceFile          string         `json:"source_file"`
	SourceSHA256        string         `json:"source_sha256"`
	ParserVersion       string         `json:"parser_version"`
	ParserCommit        string         `json:"parser_commit"`
	ContentPolicyDigest string         `json:"content_policy_digest"`
	PayloadSHA256       string         `json:"payload_sha256"`
	Payload             map[string]any `json:"payload"`
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr *os.File) int {
	fs := flag.NewFlagSet("record-parser-file", flag.ContinueOnError)
	fs.SetOutput(stderr)
	parserBin := fs.String("parser-bin", "", "path to eshu-parse-one")
	relPath := fs.String("path", "", "repository-relative source path")
	sourcePath := fs.String("source", "", "source file on disk")
	outPath := fs.String("out", "", "fixture output path")
	parserVersion := fs.String("parser-version", "0.5.0", "eshu-parser version")
	parserCommit := fs.String("parser-commit", "", "eshu-parser commit")
	sourceSHAMode := fs.String("source-sha", "content", "content hashes source bytes; path-content hashes path + newline + source")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if strings.TrimSpace(*parserBin) == "" || strings.TrimSpace(*relPath) == "" ||
		strings.TrimSpace(*sourcePath) == "" || strings.TrimSpace(*outPath) == "" ||
		strings.TrimSpace(*parserCommit) == "" {
		_, _ = fmt.Fprintln(stderr, "record-parser-file: -parser-bin, -path, -source, -out, and -parser-commit are required")
		return 2
	}

	source, err := os.ReadFile(*sourcePath)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "record-parser-file: read source: %v\n", err)
		return 1
	}
	payload, repoRoot, err := parseWithHelper(*parserBin, *relPath, *sourcePath)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "record-parser-file: %v\n", err)
		return 1
	}
	tokenizeRepoRoot(payload, repoRoot)

	sumInput := source
	if *sourceSHAMode == "path-content" {
		sumInput = []byte(*relPath + "\n" + string(source))
	}
	sourceSum := sha256.Sum256(sumInput)
	payloadSHA, err := canonicalSHA256(payload)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "record-parser-file: hash payload: %v\n", err)
		return 1
	}
	language, _ := payload["lang"].(string)
	if strings.TrimSpace(language) == "" {
		language = recordedParserLanguageFallback
	}
	fixture := recordedParserFixture{
		SchemaVersion:       recordedFixtureSchemaVersion,
		Language:            language,
		SourceFile:          filepath.ToSlash(*relPath),
		SourceSHA256:        hex.EncodeToString(sourceSum[:]),
		ParserVersion:       *parserVersion,
		ParserCommit:        *parserCommit,
		ContentPolicyDigest: defaultContentPolicyDigest,
		PayloadSHA256:       payloadSHA,
		Payload:             payload,
	}
	encoded, err := json.MarshalIndent(fixture, "", "  ")
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "record-parser-file: encode fixture: %v\n", err)
		return 1
	}
	encoded = append(encoded, '\n')
	if err := os.MkdirAll(filepath.Dir(*outPath), 0o750); err != nil {
		_, _ = fmt.Fprintf(stderr, "record-parser-file: mkdir: %v\n", err)
		return 1
	}
	if err := os.WriteFile(*outPath, encoded, 0o600); err != nil {
		_, _ = fmt.Fprintf(stderr, "record-parser-file: write fixture: %v\n", err)
		return 1
	}
	_, _ = fmt.Fprintf(stdout, "wrote %s\n", *outPath)
	return 0
}

func parseWithHelper(parserBin, relPath, sourcePath string) (map[string]any, string, error) {
	// #nosec G204 -- developer fixture recorder executes the caller-supplied local parser binary directly without a shell
	cmd := exec.Command(parserBin, relPath, sourcePath)
	out, err := cmd.Output()
	if err != nil {
		stderr := ""
		if ee, ok := err.(*exec.ExitError); ok {
			stderr = strings.TrimSpace(string(ee.Stderr))
		}
		return nil, "", fmt.Errorf("parse %s: %w (%s)", relPath, err, stderr)
	}
	var payload map[string]any
	if err := json.Unmarshal(out, &payload); err != nil {
		return nil, "", fmt.Errorf("decode parser payload for %s: %w", relPath, err)
	}
	repoRoot, _ := payload["repo_path"].(string)
	return payload, repoRoot, nil
}

func tokenizeRepoRoot(value any, repoRoot string) {
	repoRoot = strings.TrimRight(strings.TrimSpace(repoRoot), "/")
	if repoRoot == "" {
		return
	}
	switch typed := value.(type) {
	case map[string]any:
		for key, child := range typed {
			if text, ok := child.(string); ok {
				typed[key] = replaceRoot(text, repoRoot)
				continue
			}
			tokenizeRepoRoot(child, repoRoot)
		}
	case []any:
		for i, child := range typed {
			if text, ok := child.(string); ok {
				typed[i] = replaceRoot(text, repoRoot)
				continue
			}
			tokenizeRepoRoot(child, repoRoot)
		}
	}
}

func replaceRoot(text, repoRoot string) string {
	if text == repoRoot {
		return repoRootPlaceholder
	}
	prefix := repoRoot + "/"
	if strings.HasPrefix(text, prefix) {
		return repoRootPlaceholder + strings.TrimPrefix(text, repoRoot)
	}
	return text
}

func canonicalSHA256(v any) (string, error) {
	encoded, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:]), nil
}
