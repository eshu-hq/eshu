// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package swift_test

import (
	"path/filepath"
	"testing"

	fpcontract "github.com/eshu-hq/eshu-sdk/parsercontract/fingerprint"
	"github.com/eshu-hq/eshu/go/internal/parser"
	"github.com/eshu-hq/eshu/go/internal/parser/parsertest"
)

// TestDefaultEngineParsePathSwiftExtensionMethodsCarryClassContext proves that
// methods declared inside a Swift `extension` block are attributed to the
// extended type. The tree-sitter grammar parses `extension Foo { ... }` as a
// class_declaration whose name lives in a user_type node, so a name lookup that
// only accepts type_identifier names drops the context and leaves these methods
// orphaned. Issue #3486 calls out extensions as a required edge case.
func TestDefaultEngineParsePathSwiftExtensionMethodsCarryClassContext(t *testing.T) {
	t.Parallel()

	repoRoot := t.TempDir()
	filePath := filepath.Join(repoRoot, "logger.swift")
	writeSwiftTestFile(
		t,
		filePath,
		`import Foundation

protocol Logger {
    func log(_ level: String)
}

extension Logger {
    func info(_ message: String) { log("INFO") }
    func warn(_ message: String) { log("WARN") }
}

struct Point {
    var x: Double
}

extension Point: Equatable {
    func translated() -> Point { return self }
}
`,
	)

	engine, err := parser.DefaultEngine()
	if err != nil {
		t.Fatalf("DefaultEngine() error = %v, want nil", err)
	}

	payload, err := engine.ParsePath(repoRoot, filePath, false, parser.Options{})
	if err != nil {
		t.Fatalf("ParsePath(%q) error = %v, want nil", filePath, err)
	}

	// Methods inside `extension Logger { ... }` must carry class_context=Logger.
	parsertest.AssertFunctionByNameAndClass(t, payload, "info", "Logger")
	parsertest.AssertFunctionByNameAndClass(t, payload, "warn", "Logger")
	// Method inside `extension Point: Equatable { ... }` must carry context Point.
	parsertest.AssertFunctionByNameAndClass(t, payload, "translated", "Point")
	rawStats, ok := payload[fpcontract.StatsKey].(map[string]any)
	if !ok {
		t.Fatalf("payload[%q] = %T, want map[string]any", fpcontract.StatsKey, payload[fpcontract.StatsKey])
	}
	if stats := fpcontract.StatsFromMap(rawStats); stats.BelowFloor != 3 {
		t.Fatalf("StatsFromMap() = %+v, want BelowFloor=3", stats)
	}
}
