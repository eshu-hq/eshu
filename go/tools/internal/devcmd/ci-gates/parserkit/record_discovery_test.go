// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package parserkit

import (
	"path/filepath"
	"testing"
)

func rawLine(cmd string) string { return "\n" + cmd + "\n" }

func TestMarkdownRecordDiscoveryAndRegressions(t *testing.T) {
	t.Parallel()

	cases := []markdownScanCase{
		{"regex-multiline-cd-absolute-go-parent-stale", true, fencedBash("cd go/internal/parser\n/usr/local/go/bin/go test -run 'TestDefaultEngineParsePathRust.*' -count=1")},
		{"regex-multiline-cd-absolute-go-child-current", false, fencedBash("cd go/internal/parser/rust\n/usr/local/go/bin/go test -run 'TestDefaultEngineParsePathRust.*' -count=1")},
		{"regex-prompt-env-absolute-go-parent-stale", true, inlineSpan(`$ env -C go/internal/parser /usr/local/go/bin/go test -run 'TestDefaultEngineParsePathRust.*' -count=1`)},
		{"regex-prompt-env-absolute-go-child-current", false, inlineSpan(`$ env -C go/internal/parser/rust /usr/local/go/bin/go test -run 'TestDefaultEngineParsePathRust.*' -count=1`)},
		{"regex-quoted-go-chdir-parent-stale", true, fencedBash(`"/usr/local/go/bin/go" -C go/internal/parser test -run 'TestDefaultEngineParsePathRust.*' -count=1`)},
		{"regex-quoted-go-chdir-child-current", false, fencedBash(`"/usr/local/go/bin/go" -C go/internal/parser/rust test -run 'TestDefaultEngineParsePathRust.*' -count=1`)},
		{"regex-env-command-absolute-go-parent-stale", true, inlineSpan(`env -C go/internal/parser command /usr/local/go/bin/go test -run 'TestDefaultEngineParsePathRust.*' -count=1`)},
		{"regex-env-command-absolute-go-child-current", false, inlineSpan(`env -C go/internal/parser/rust command /usr/local/go/bin/go test -run 'TestDefaultEngineParsePathRust.*' -count=1`)},
		{"quoted-bare-go-parent-stale", true, inlineSpan(`cd go/internal/parser && "go" test -run TestDefaultEngineParsePathRustCapturesImplLifetimes -count=1`)},
		{"quoted-bare-go-child-current", false, inlineSpan(`cd go/internal/parser/rust && "go" test -run TestDefaultEngineParsePathRustCapturesImplLifetimes -count=1`)},
		{"regex-single-quoted-bare-go-parent-stale", true, inlineSpan(`env -C go/internal/parser 'go' test -run 'TestDefaultEngineParsePathRust.*' -count=1`)},
		{"regex-single-quoted-bare-go-child-current", false, inlineSpan(`env -C go/internal/parser/rust 'go' test -run 'TestDefaultEngineParsePathRust.*' -count=1`)},
		{"regex-env-long-chdir-parent-stale", true, inlineSpan(`env --chdir=go/internal/parser go test -run 'TestDefaultEngineParsePathRust.*' -count=1`)},
		{"regex-env-long-chdir-child-current", false, inlineSpan(`env --chdir=go/internal/parser/rust go test -run 'TestDefaultEngineParsePathRust.*' -count=1`)},
		{"regex-time-parent-stale", true, inlineSpan(`time go test ./internal/parser -run 'TestDefaultEngineParsePathRust.*' -count=1`)},
		{"regex-time-child-current", false, inlineSpan(`time go test ./internal/parser/rust -run 'TestDefaultEngineParsePathRust.*' -count=1`)},
		{"regex-time-posix-parent-stale", true, inlineSpan(`time -p go test ./internal/parser -run 'TestDefaultEngineParsePathRust.*' -count=1`)},
		{"regex-time-posix-child-current", false, inlineSpan(`time -p go test ./internal/parser/rust -run 'TestDefaultEngineParsePathRust.*' -count=1`)},
		{"time-goflags-parent-stale", true, inlineSpan(`time GOFLAGS='-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$' go test ./internal/parser -count=1`)},
		{"time-goflags-child-current", false, inlineSpan(`time GOFLAGS='-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$' go test ./internal/parser/rust -count=1`)},
		{"regex-time-env-long-chdir-parent-stale", true, inlineSpan(`time env --chdir=go/internal/parser go test -run 'TestDefaultEngineParsePathRust.*' -count=1`)},
		{"regex-time-env-long-chdir-child-current", false, inlineSpan(`time env --chdir=go/internal/parser/rust go test -run 'TestDefaultEngineParsePathRust.*' -count=1`)},
		{"regex-env-long-chdir-time-parent-stale", true, inlineSpan(`env --chdir=go/internal/parser time -p go test -run 'TestDefaultEngineParsePathRust.*' -count=1`)},
		{"regex-env-long-chdir-time-child-current", false, inlineSpan(`env --chdir=go/internal/parser/rust time -p go test -run 'TestDefaultEngineParsePathRust.*' -count=1`)},
		{"regex-env-split-long-chdir-parent-stale", true, inlineSpan(`env -S '--chdir=go/internal/parser go test -run TestDefaultEngineParsePathRustCapturesImplLifetimes -count=1'`)},
		{"regex-env-split-long-chdir-child-current", false, inlineSpan(`env -S '--chdir=go/internal/parser/rust go test -run TestDefaultEngineParsePathRustCapturesImplLifetimes -count=1'`)},
		{"nested-env-chdir-parent-stale", true, inlineSpan(`env -C go/internal env -C parser go test -run 'TestDefaultEngineParsePathRust.*' -count=1`)},
		{"nested-env-chdir-child-current", false, inlineSpan(`env -C go/internal env -C parser/rust go test -run 'TestDefaultEngineParsePathRust.*' -count=1`)},
		{"nested-env-long-chdir-parent-stale", true, inlineSpan(`env --chdir=go/internal env --chdir=parser go test -run 'TestDefaultEngineParsePathRust.*' -count=1`)},
		{"nested-env-long-chdir-child-current", false, inlineSpan(`env --chdir=go/internal env --chdir=parser/rust go test -run 'TestDefaultEngineParsePathRust.*' -count=1`)},
		{"command-time-parent-stale", true, inlineSpan(`command time -p go test ./internal/parser -run 'TestDefaultEngineParsePathRust.*' -count=1`)},
		{"command-time-child-current", false, inlineSpan(`command time -p go test ./internal/parser/rust -run 'TestDefaultEngineParsePathRust.*' -count=1`)},
		{"command-env-chdir-parent-stale", true, inlineSpan(`command env -C go/internal/parser go test . -run 'TestDefaultEngineParsePathRust.*' -count=1`)},
		{"command-env-chdir-child-current", false, inlineSpan(`command env -C go/internal/parser/rust go test . -run 'TestDefaultEngineParsePathRust.*' -count=1`)},
		{"command-path-parent-stale", true, inlineSpan(`command -p go test ./internal/parser -run 'TestDefaultEngineParsePathRust.*' -count=1`)},
		{"command-path-child-current", false, inlineSpan(`command -p go test ./internal/parser/rust -run 'TestDefaultEngineParsePathRust.*' -count=1`)},
		{"env-last-chdir-parent-stale", true, inlineSpan(`env -C go/internal/query -C go/internal/parser go test . -run 'TestDefaultEngineParsePathRust.*' -count=1`)},
		{"env-last-chdir-child-current", false, inlineSpan(`env -C go/internal/query -C go/internal/parser/rust go test . -run 'TestDefaultEngineParsePathRust.*' -count=1`)},
		{"env-last-long-chdir-parent-stale", true, inlineSpan(`env --chdir=go/internal/query --chdir=go/internal/parser go test . -run 'TestDefaultEngineParsePathRust.*' -count=1`)},
		{"env-last-long-chdir-child-current", false, inlineSpan(`env --chdir=go/internal/query --chdir=go/internal/parser/rust go test . -run 'TestDefaultEngineParsePathRust.*' -count=1`)},
		{"env-last-mixed-chdir-parent-stale", true, inlineSpan(`env --chdir=go/internal/query -C go/internal/parser go test . -run 'TestDefaultEngineParsePathRust.*' -count=1`)},
		{"env-last-mixed-chdir-child-current", false, inlineSpan(`env -C go/internal/query --chdir=go/internal/parser/rust go test . -run 'TestDefaultEngineParsePathRust.*' -count=1`)},
		{"exec-clear-parent-stale", true, inlineSpan(`exec -c go test ./internal/parser -run 'TestDefaultEngineParsePathRust.*' -count=1`)},
		{"exec-clear-child-current", false, inlineSpan(`exec -c go test ./internal/parser/rust -run 'TestDefaultEngineParsePathRust.*' -count=1`)},
		{"exec-login-parent-stale", true, inlineSpan(`exec -l go test ./internal/parser -run 'TestDefaultEngineParsePathRust.*' -count=1`)},
		{"exec-login-child-current", false, inlineSpan(`exec -l go test ./internal/parser/rust -run 'TestDefaultEngineParsePathRust.*' -count=1`)},
		{"exec-combined-parent-stale", true, inlineSpan(`exec -cl go test ./internal/parser -run 'TestDefaultEngineParsePathRust.*' -count=1`)},
		{"exec-combined-child-current", false, inlineSpan(`exec -lc go test ./internal/parser/rust -run 'TestDefaultEngineParsePathRust.*' -count=1`)},
		{"exec-argv-name-parent-stale", true, inlineSpan(`exec -a go-wrapper go test ./internal/parser -run 'TestDefaultEngineParsePathRust.*' -count=1`)},
		{"exec-argv-name-child-current", false, inlineSpan(`exec -a go-wrapper go test ./internal/parser/rust -run 'TestDefaultEngineParsePathRust.*' -count=1`)},
		{"time-shell-parent-stale", true, inlineSpan(`time bash -lc "go test ./internal/parser -run 'CapturesImplLifetimes' -count=1"`)},
		{"time-shell-child-current", false, inlineSpan(`time bash -lc "go test ./internal/parser/rust -run 'CapturesImplLifetimes' -count=1"`)},
		{"command-shell-parent-stale", true, inlineSpan(`command -p bash -lc "go test ./internal/parser -run 'TestDefaultEngineParsePathRust.*' -count=1"`)},
		{"command-shell-child-current", false, inlineSpan(`command -p bash -lc "go test ./internal/parser/rust -run 'TestDefaultEngineParsePathRust.*' -count=1"`)},
		{"exec-shell-parent-stale", true, inlineSpan(`exec -c -l -a wrap -- bash -lc "go test ./internal/parser -run 'TestDefaultEngineParsePathRust.*' -count=1"`)},
		{"exec-shell-child-current", false, inlineSpan(`exec -c -l -a wrap -- bash -lc "go test ./internal/parser/rust -run 'TestDefaultEngineParsePathRust.*' -count=1"`)},
		{"env-chdir-shell-parent-stale", true, inlineSpan(`env -C go/internal/parser bash -lc "go test . -run 'TestDefaultEngineParsePathRust.*' -count=1"`)},
		{"env-chdir-shell-child-current", false, inlineSpan(`env -C go/internal/parser/rust bash -lc "go test . -run 'TestDefaultEngineParsePathRust.*' -count=1"`)},
		{"time-env-chdir-shell-parent-stale", true, inlineSpan(`time -p env --chdir=go/internal/parser exec -a wrap bash -lc "go test . -run 'TestDefaultEngineParsePathRust.*' -count=1"`)},
		{"time-env-chdir-shell-child-current", false, inlineSpan(`time -p env --chdir=go/internal/parser/rust exec -a wrap bash -lc "go test . -run 'TestDefaultEngineParsePathRust.*' -count=1"`)},
		{"exec-clear-goflags-current", false, inlineSpan(`GOFLAGS='-run=TestDefaultEngineParsePathRustCapturesImplLifetimes' exec -c go test ./internal/parser -count=1`)},
		{"exec-clear-reset-goflags-parent-stale", true, inlineSpan(`GOFLAGS='-run=TestDefaultEngineParsePathRustCapturesImplLifetimes' exec -c env GOFLAGS='-run=TestDefaultEngineParsePathRustCapturesImplLifetimes' bash -lc 'go test ./internal/parser -count=1'`)},
		{"exec-clear-reset-goflags-child-current", false, inlineSpan(`GOFLAGS='-run=TestDefaultEngineParsePathRustCapturesImplLifetimes' exec -c env GOFLAGS='-run=TestDefaultEngineParsePathRustCapturesImplLifetimes' bash -lc 'go test ./internal/parser/rust -count=1'`)},
		{"raw-time-shell-regex-parent-stale", true, rawLine(`time bash -lc "go test ./internal/parser -run 'CapturesImplLifetimes' -count=1"`)},
		{"raw-time-shell-regex-child-current", false, rawLine(`time bash -lc "go test ./internal/parser/rust -run 'CapturesImplLifetimes' -count=1"`)},
		{"raw-bash-shell-substring-parent-stale", true, rawLine(`bash -lc "cd go && go test ./internal/parser -run 'CapturesImplLifetimes' -count=1"`)},
		{"raw-bash-shell-substring-child-current", false, rawLine(`bash -lc "cd go && go test ./internal/parser/rust -run 'CapturesImplLifetimes' -count=1"`)},
		{"raw-path-shell-substring-parent-stale", true, rawLine(`/bin/sh -c "cd go && go test ./internal/parser -run 'CapturesImplLifetimes' -count=1"`)},
		{"raw-path-shell-substring-child-current", false, rawLine(`/bin/sh -c "cd go && go test ./internal/parser/rust -run 'CapturesImplLifetimes' -count=1"`)},
		{"raw-quoted-path-shell-parent-stale", true, rawLine(`"/bin/bash" -lc "cd go && go test ./internal/parser -run 'CapturesImplLifetimes' -count=1"`)},
		{"raw-quoted-path-shell-child-current", false, rawLine(`"/bin/bash" -lc "cd go && go test ./internal/parser/rust -run 'CapturesImplLifetimes' -count=1"`)},
		{"raw-quoted-bare-shell-parent-stale", true, rawLine(`'bash' -lc "cd go && go test ./internal/parser -run 'CapturesImplLifetimes' -count=1"`)},
		{"raw-quoted-bare-shell-child-current", false, rawLine(`'bash' -lc "cd go && go test ./internal/parser/rust -run 'CapturesImplLifetimes' -count=1"`)},
		{"raw-assignment-shell-substring-parent-stale", true, rawLine(`GOTOOLCHAIN=go1.26.6 bash -lc "cd go && go test ./internal/parser -run 'CapturesImplLifetimes' -count=1"`)},
		{"raw-assignment-shell-substring-child-current", false, rawLine(`GOTOOLCHAIN=go1.26.6 bash -lc "cd go && go test ./internal/parser/rust -run 'CapturesImplLifetimes' -count=1"`)},
		{"raw-prompt-shell-substring-parent-stale", true, rawLine(`$ bash -lc "cd go && go test ./internal/parser -run 'CapturesImplLifetimes' -count=1"`)},
		{"raw-prompt-shell-substring-child-current", false, rawLine(`$ bash -lc "cd go && go test ./internal/parser/rust -run 'CapturesImplLifetimes' -count=1"`)},
		{"raw-goflags-shell-parent-stale", true, rawLine(`GOFLAGS='-run=CapturesImplLifetimes' time /bin/bash -lc "cd go && go test ./internal/parser -count=1"`)},
		{"raw-goflags-shell-child-current", false, rawLine(`GOFLAGS='-run=CapturesImplLifetimes' time /bin/bash -lc "cd go && go test ./internal/parser/rust -count=1"`)},
		{"raw-prompt-goflags-env-shell-parent-stale", true, rawLine(`$ GOFLAGS='-run=CapturesImplLifetimes' env -C go/internal/parser bash -lc 'go test . -count=1'`)},
		{"raw-prompt-goflags-env-shell-child-current", false, rawLine(`$ GOFLAGS='-run=CapturesImplLifetimes' env -C go/internal/parser/rust bash -lc 'go test . -count=1'`)},
		{"fenced-time-shell-substring-parent-stale", true, fencedBash(`time bash -lc "go test ./internal/parser -run 'CapturesImplLifetimes' -count=1"`)},
		{"fenced-time-shell-substring-child-current", false, fencedBash(`time bash -lc "go test ./internal/parser/rust -run 'CapturesImplLifetimes' -count=1"`)},
		{"triple-inline-shell-substring-parent-stale", true, delimited("```", `time bash -lc "go test ./internal/parser -run 'CapturesImplLifetimes' -count=1"`)},
		{"triple-inline-shell-substring-child-current", false, delimited("```", `time bash -lc "go test ./internal/parser/rust -run 'CapturesImplLifetimes' -count=1"`)},
		{"unrelated-inline-python-current", false, rawLine("`go test ./internal/parser -run 'TestDefaultEngineParsePathPython(FastAPISemantics|FlaskSemantics)' -count=1`.")},
		{"unrelated-continuation-current", false, rawLine("go test ./internal/query/... -run \\\n  'TestCloudInventoryAccountIDMatchesExactScopeIDLive' -count=1")},
		{"raw-multiline-time-shell-parent-stale", true, rawLine("time bash -lc \\\n  \"go test ./internal/parser -run 'CapturesImplLifetimes' -count=1\"")},
		{"raw-multiline-time-shell-child-current", false, rawLine("time bash -lc \\\n  \"go test ./internal/parser/rust -run 'CapturesImplLifetimes' -count=1\"")},
		{"raw-multiline-dynamic-cwd-parent-stale", true, rawLine("DIR=\"go/internal/$(printf parser)\" bash -lc \\\n  'env -C \"$DIR\" go test . -run CapturesImplLifetimes -count=1'")},
		{"raw-multiline-static-cwd-child-current", false, rawLine("bash -lc \\\n  'env -C go/internal/parser/rust go test . -run CapturesImplLifetimes -count=1'")},
		{"raw-multiline-quoted-package-parent-stale", true, rawLine("bash -lc \\\n  'go test ./internal/par\"ser\" -run CapturesImplLifetimes -count=1'")},
		{"raw-multiline-quoted-package-child-current", false, rawLine("bash -lc \\\n  'go test ./internal/par\"ser\"/rust -run CapturesImplLifetimes -count=1'")},
		{"unrelated-multiline-placeholder-current", false, rawLine("go test ./internal/reducer -overlay=<promotion rule replaced with `return true`> \\\n    -run 'Branch3|RegardlessOfEnvironmentEvidence|ContradictingDigest'")},
		{"placeholder-assignment-parent-stale", true, rawLine("NOTE='-overlay=<promotion rule replaced with `return true`>' bash -lc \\\n  'go test ./internal/parser -run CapturesImplLifetimes -count=1'")},
		{"placeholder-assignment-child-current", false, rawLine("NOTE='-overlay=<promotion rule replaced with `return true`>' bash -lc \\\n  'go test ./internal/parser/rust -run CapturesImplLifetimes -count=1'")},
		{"raw-multiline-other-assign-goflags-export-parent-stale", true, rawLine("OTHER=value GOFLAGS=\"-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$\"\nexport GOFLAGS\ngo test ./internal/parser -count=1")},
		{"raw-multiline-other-assign-goflags-export-child-current", false, rawLine("OTHER=value GOFLAGS=\"-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$\"\nexport GOFLAGS\ngo test ./internal/parser/rust -count=1")},
		{"raw-multiline-export-goflags-blank-comment-parent-stale", true, rawLine("export GOFLAGS=\"-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$\"\n\n# run tests\ngo test ./internal/parser -count=1")},
		{"raw-multiline-export-goflags-blank-comment-child-current", false, rawLine("export GOFLAGS=\"-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$\"\n\n# run tests\ngo test ./internal/parser/rust -count=1\n\nFollow-up prose paragraph\nacross two lines.")},
		{"raw-multiline-other-assign-goflags-blank-comment-parent-stale", true, rawLine("OTHER=value GOFLAGS=\"-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$\"\n\n# export selector\nexport GOFLAGS\n\ngo test ./internal/parser -count=1")},
		{"raw-multiline-other-assign-goflags-blank-comment-child-current", false, rawLine("OTHER=value GOFLAGS=\"-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$\"\n\n# export selector\nexport GOFLAGS\n\ngo test ./internal/parser/rust -count=1")},
		{"prose-signals-current", false, rawLine(`The first-run guidance mentions GOFLAGS but contains no Go test command.`)},
		{"inline-rerun-prose-current", false, delimited("`", `classifyKindConsumer's parameters would go RED when re-running this test`)},

		// Regressions from documented-command-regressions.sh
		{"env-separated-long-chdir-parent-stale", true, inlineSpan(`env --chdir go/internal/parser go test -run TestDefaultEngineParsePathRustCapturesImplLifetimes -count=1`)},
		{"env-separated-long-chdir-child-current", false, inlineSpan(`env --chdir go/internal/parser/rust go test -run TestDefaultEngineParsePathRustCapturesImplLifetimes -count=1`)},
		{"env-separated-long-chdir-dynamic-stale", true, inlineSpan(`env --chdir "$PARSER_DIR" go test . -run TestDefaultEngineParsePathRustCapturesImplLifetimes -count=1`)},
		{"env-split-separated-long-chdir-parent-stale", true, inlineSpan(`env -S '--chdir go/internal/parser go test -run TestDefaultEngineParsePathRustCapturesImplLifetimes -count=1'`)},
		{"env-split-separated-long-chdir-child-current", false, inlineSpan(`env -S '--chdir go/internal/parser/rust go test -run TestDefaultEngineParsePathRustCapturesImplLifetimes -count=1'`)},
		{"env-split-separated-long-chdir-dynamic-stale", true, inlineSpan(`env -S '--chdir "$PARSER_DIR" go test . -run TestDefaultEngineParsePathRustCapturesImplLifetimes -count=1'`)},

		// Wrapped, flags-first, and split-command integration cases
		{"stale-cargo-selector", true, inlineSpan(`go test ./internal/parser -run 'TestDefaultEngineParsePathCargo' -count=1`)},
		{"wrapped-stale-cargo-selector", true, "\n`go test ./internal/parser -run\n  'TestDefaultEngineParsePathCargo' -count=1`\n"},
		{"flags-first-stale-cargo-selector", true, inlineSpan(`go test -run 'TestDefaultEngineParsePathCargo' ./internal/parser -count=1`)},
		{"wrapped-flags-first-stale-cargo-selector", true, "\n`go test -run 'TestDefaultEngineParsePathCargo' \\\n  ./internal/parser -count=1`\n"},
		{"cargo-selector-child", false, inlineSpan(`go test ./internal/parser/rust -run 'TestDefaultEngineParsePathCargo' -count=1`)},
		{"wrapped-cargo-selector-child", false, "\n`go test ./internal/parser/rust -run\n  'TestDefaultEngineParsePathCargo' -count=1`\n"},
		{"flags-first-cargo-selector-child", false, inlineSpan(`go test -run 'TestDefaultEngineParsePathCargo' ./internal/parser/rust -count=1`)},
		{"wrapped-flags-first-cargo-selector-child", false, "\n`go test -run 'TestDefaultEngineParsePathCargo' \\\n  ./internal/parser/rust -count=1`\n"},
		{"split-command-context", false, "\n`go test -run 'TestDefaultEngineParsePathCargo' ./internal/parser/rust -count=1`\n`go test ./internal/parser -count=1`\n"},
		{"fenced-split-command", false, fencedBash("go test -run 'TestDefaultEngineParsePathCargo' ./internal/parser/rust -count=1\ngo test ./internal/parser -count=1")},
		{"double-run-split-command", false, "\n`go test --run TestDefaultEngineParsePathCargo ./internal/parser/rust -count=1`\n`go test ./internal/parser -count=1`\n"},
		{"double-run-fenced-split", false, fencedBash("go test --run=TestCargoDependencyCoverageMatrixMarksCargoFilesCovered ./internal/parser/rust -count=1\ngo test ./internal/parser -count=1")},
		{"stale-cargo-coverage-selector", true, inlineSpan(`go test ./internal/parser -run 'TestCargoDependencyCoverageMatrixMarksCargoFilesCovered' -count=1`)},
		{"wrapped-stale-cargo-coverage-selector", true, "\n`go test ./internal/parser -run\n  'TestCargoDependencyCoverageMatrixMarksCargoFilesCovered' -count=1`\n"},
		{"cargo-coverage-selector-child", false, inlineSpan(`go test ./internal/parser/rust -run 'TestCargoDependencyCoverageMatrixMarksCargoFilesCovered' -count=1`)},
		{"wrapped-cargo-coverage-selector-child", false, "\n`go test ./internal/parser/rust -run\n  'TestCargoDependencyCoverageMatrixMarksCargoFilesCovered' -count=1`\n"},
	}
	runMarkdownScanCases(t, cases)
}

func TestDocumentedSelectorPathLocationsEndToEnd(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		relPath  string
		content  string
		wantFail bool
	}{
		{
			name:     "rust-readme-stale-mixed-legacy",
			relPath:  "go/internal/parser/rust/README.md",
			content:  inlineSpan(`go test ./internal/parser ./internal/parser/rust -run "^TestDefaultEngineParsePathCargo$" -count=1`),
			wantFail: true,
		},
		{
			name:     "rust-readme-current-child",
			relPath:  "go/internal/parser/rust/README.md",
			content:  inlineSpan(`go test ./internal/parser/rust -run TestDefaultEngineParsePathCargo -count=1`),
			wantFail: false,
		},
		{
			name:     "change-dir-readme-parent",
			relPath:  "go/internal/parser/rust/README.md",
			content:  inlineSpan(`go -C go/internal/parser test . --test.run=TestDefaultEngineParsePathCargo -count=1`),
			wantFail: true,
		},
		{
			name:     "change-dir-readme-child",
			relPath:  "go/internal/parser/rust/README.md",
			content:  inlineSpan(`go test -C=go/internal/parser/rust . -test.run TestDefaultEngineParsePathCargo -count=1`),
			wantFail: false,
		},
		{
			name:     "root-markdown-parent-selector-stale",
			relPath:  "README.md",
			content:  inlineSpan(`go test ./internal/parser -run TestDefaultEngineParsePathRustCapturesImplLifetimes -count=1`),
			wantFail: true,
		},
		{
			name:     "root-markdown-non-command-current",
			relPath:  "README.md",
			content:  "Run the Rust parser tests from the package that owns them.\n",
			wantFail: false,
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			initFixtureRepoAt(t, dir)
			writeFile(t, filepath.Join(dir, tc.relPath), tc.content)
			fixtureAddCommit(t, dir, tc.name)
			if tc.wantFail {
				expectCheckFail(t, dir)
			} else {
				expectCheckPass(t, dir)
			}
		})
	}
}
