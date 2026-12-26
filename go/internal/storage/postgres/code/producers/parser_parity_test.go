// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package producerstore_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	producerstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/code/producers"
)

type recordedParityCase struct {
	SourceSHA256   string         `json:"source_sha256"`
	ParsedFileData map[string]any `json:"parsed_file_data"`
}

type recordedGoModuleParityFixture struct {
	SourceGoSHA256 string                        `json:"source_go_sha256"`
	Cases          map[string]recordedParityCase `json:"cases"`
}

type recordedComposerParityFixture struct {
	SourcePHPSHA256 string                        `json:"source_php_sha256"`
	Cases           map[string]recordedParityCase `json:"cases"`
}

func sha256Hex(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// TestGoModuleNameMatchesTheImportPathTheParserStamps pins the contract the Go
// symbol anchor depends on. The definition loader reads a stored go.mod with
// GoModuleName; the eshu-collector-git satellite stamped every definition's
// package_import_path from its own reading of the same file. If the two ever
// read a go.mod differently, the anchor scans the wrong repositories and a key
// silently stays unresolved (#7623). Each input is verified by sha256 against
// the satellite-recorded output for a one-file Go package beside go.mod, and
// the module path implied by the stamped package_import_path must equal
// GoModuleName's answer. An empty module means the parser stamps no import
// path at all.
func TestGoModuleNameMatchesTheImportPathTheParserStamps(t *testing.T) {
	t.Parallel()

	raw, err := os.ReadFile(filepath.Join("testdata", "go_module_parity.recorded.json"))
	if err != nil {
		t.Fatalf("read recorded fixture: %v", err)
	}
	var fixture recordedGoModuleParityFixture
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatalf("unmarshal recorded fixture: %v", err)
	}
	const goSource = "package pkg\n\nfunc F() {}\n"
	if got := sha256Hex([]byte(goSource)); got != fixture.SourceGoSHA256 {
		t.Fatalf("go source sha256 = %s, recorded = %s; re-record with eshu-collector-git-satellite", got, fixture.SourceGoSHA256)
	}

	for _, tc := range []struct {
		name    string
		content string
	}{
		{"plain", "module github.com/acme/lib\n\ngo 1.24\n"},
		{"leading comments", "// header\n\nmodule github.com/acme/lib\n"},
		{"crlf", "module github.com/acme/lib\r\ngo 1.24\r\n"},
		{"classic mac line endings", "module github.com/acme/lib\rgo 1.24\r"},
		{"classic mac comment then module", "// header\rmodule github.com/acme/lib\r"},
		{"stray cr beside lf", "// c\rmodule a\nmodule b\n"},
		{"stray cr then module line", "x\rmodule a\n"},
		{"byte order mark", "\xef\xbb\xbfmodule github.com/acme/lib\n"},
		{"tabs", "\tmodule\tgithub.com/acme/lib\t\n"},
		{"trailing comment", "module github.com/acme/lib // old\n"},
		{"trailing comment then a plain module line", "module a // c\nmodule b\n"},
		{"quoted path", "module \"github.com/acme/lib\"\n"},
		{"module block", "module (\n\tgithub.com/acme/lib\n)\n"},
		{"two module lines", "module github.com/acme/one\nmodule github.com/acme/two\n"},
		{"module with no path", "module\n"},
		{"no module directive", "go 1.24\nrequire github.com/x/y v1.0.0\n"},
		{"empty", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			recorded, ok := fixture.Cases[tc.name]
			if !ok {
				t.Fatalf("recorded fixture missing case %q", tc.name)
			}
			if got := sha256Hex([]byte(tc.content)); got != recorded.SourceSHA256 {
				t.Fatalf("go.mod sha256 for %q = %s, recorded = %s; re-record with eshu-collector-git-satellite", tc.name, got, recorded.SourceSHA256)
			}
			functions, _ := recorded.ParsedFileData["functions"].([]any)
			if len(functions) != 1 {
				t.Fatalf("functions = %#v, want one F", recorded.ParsedFileData["functions"])
			}
			fn, ok := functions[0].(map[string]any)
			if !ok {
				t.Fatalf("functions[0] = %T, want map[string]any", functions[0])
			}
			stamped, _ := fn["package_import_path"].(string)
			wantModule := ""
			if stamped != "" {
				var ok bool
				wantModule, ok = strings.CutSuffix(stamped, "/pkg")
				if !ok {
					t.Fatalf("parser stamped import path %q, want a module path plus /pkg", stamped)
				}
			}
			if got := producerstore.GoModuleName(tc.content); got != wantModule {
				t.Fatalf("GoModuleName(%q) = %q, but the parser stamps import path %q (module %q)", tc.content, got, stamped, wantModule)
			}
		})
	}
}

// TestComposerManifestNameMatchesThePackageIDTheParserStamps pins the #7601 PHP
// anchor contract: the loader keeps a scope only when ComposerManifestName of
// its stored composer.json equals a key's package name, and the key's package
// name is the package_id the PHP adapter stamped from the same file. If the two
// read a name differently, the anchor drops the producer and the key silently
// stays unresolved. Each manifest is verified by sha256 against the
// eshu-collector-git-satellite recorded output for a psr-4 class beside
// composer.json, and its stamped package_id (absent meaning "") must equal
// ComposerManifestName's answer.
func TestComposerManifestNameMatchesThePackageIDTheParserStamps(t *testing.T) {
	t.Parallel()

	raw, err := os.ReadFile(filepath.Join("testdata", "composer_manifest_parity.recorded.json"))
	if err != nil {
		t.Fatalf("read recorded fixture: %v", err)
	}
	var fixture recordedComposerParityFixture
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatalf("unmarshal recorded fixture: %v", err)
	}
	const phpSource = "<?php\nnamespace Acme\\Logging;\n\nclass Logger {}\n"
	if got := sha256Hex([]byte(phpSource)); got != fixture.SourcePHPSHA256 {
		t.Fatalf("php source sha256 = %s, recorded = %s; re-record with eshu-collector-git-satellite", got, fixture.SourcePHPSHA256)
	}

	for _, name := range []string{
		`"acme/logging"`, `"acme-corp/log.ging_x"`, `"a/b--c"`, `"Acme/Logging"`, `"@acme/logging"`,
		`"logging"`, `"acme/logging/extra"`, `" acme/logging"`, `"acme/logging "`, `42`, `null`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			manifest := `{"name": ` + name + `, "autoload": {"psr-4": {"Acme\\Logging\\": "src/"}}}`
			recorded, ok := fixture.Cases[name]
			if !ok {
				t.Fatalf("recorded fixture missing case %q", name)
			}
			if got := sha256Hex([]byte(manifest)); got != recorded.SourceSHA256 {
				t.Fatalf("composer.json sha256 for %q = %s, recorded = %s; re-record with eshu-collector-git-satellite", name, got, recorded.SourceSHA256)
			}
			classes, _ := recorded.ParsedFileData["classes"].([]any)
			if len(classes) != 1 {
				t.Fatalf("classes = %#v, want one Logger", recorded.ParsedFileData["classes"])
			}
			cls, ok := classes[0].(map[string]any)
			if !ok {
				t.Fatalf("classes[0] = %T, want map[string]any", classes[0])
			}
			stamped, _ := cls["package_id"].(string)
			if got := producerstore.ComposerManifestName(manifest); got != stamped {
				t.Fatalf("ComposerManifestName(%s) = %q, but the parser stamps package_id %q", manifest, got, stamped)
			}
		})
	}
}
