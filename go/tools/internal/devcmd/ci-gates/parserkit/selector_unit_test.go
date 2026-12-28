// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package parserkit

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"
)

func TestDocumentedSelectorDirectCases(t *testing.T) {
	t.Parallel()

	var errBuf bytes.Buffer
	matcher, err := newRustSelectorMatcher(fixtureRelocatedRustSrcRoot(t), &errBuf)
	if err != nil {
		t.Fatalf("load Rust test inventory: %v", err)
	}
	eval := newCommandEvaluator(matcher)

	cases := []struct {
		name     string
		wantFail bool
		command  string
	}{
		// Mixed parent + child packages
		{"mixed-default-parent-child", false, "go test github.com/eshu-hq/eshu/go/internal/parser github.com/eshu-hq/eshu/go/internal/parser/rust -run TestDefaultEngineParsePathCargo -count=1"},
		{"mixed-default-child-parent-wrapped", false, "go test -run=TestDefaultEngineParsePathCargo \\\n  ./internal/parser/rust ./internal/parser -count=1"},
		{"mixed-coverage-parent-child-flags-first", false, "go test -run TestCargoDependencyCoverageMatrixMarksCargoFilesCovered ./internal/parser ./internal/parser/rust -count=1"},
		{"mixed-coverage-child-parent-wrapped", false, "go test ./internal/parser/rust \\\n  ./internal/parser -run=TestCargoDependencyCoverageMatrixMarksCargoFilesCovered -count=1"},
		{"mixed-test-run-parent-child", false, "go test -test.run TestDefaultEngineParsePathCargo ./internal/parser ./internal/parser/rust -count=1"},
		{"mixed-test-run-child-parent-wrapped", false, "go test ./internal/parser/rust \\\n  ./internal/parser -test.run=TestCargoDependencyCoverageMatrixMarksCargoFilesCovered -count=1"},

		// Comments, -args, --
		{"child-mention-in-comment", true, "go test ./internal/parser -run TestDefaultEngineParsePathCargo -count=1 # ./internal/parser/rust"},
		{"child-mention-after-args", true, "go test ./internal/parser -run TestDefaultEngineParsePathCargo -count=1 -args ./internal/parser/rust"},
		{"child-mention-after-double-dash", true, "go test ./internal/parser -run TestDefaultEngineParsePathCargo -count=1 -- ./internal/parser/rust"},
		{"selector-and-child-after-args", true, "go test ./internal/parser -count=1 -args -test.run TestDefaultEngineParsePathCargo ./internal/parser/rust"},
		{"selector-and-child-after-double-dash", true, "go test ./internal/parser -count=1 -- -test.run TestDefaultEngineParsePathCargo ./internal/parser/rust"},

		// Separators
		{"child-mention-after-semicolon", true, "go test ./internal/parser -run TestDefaultEngineParsePathCargo -count=1; echo ./internal/parser/rust"},
		{"child-mention-after-and", true, "go test ./internal/parser -run TestDefaultEngineParsePathCargo -count=1 && echo ./internal/parser/rust"},
		{"child-mention-after-or", true, "go test ./internal/parser -run TestDefaultEngineParsePathCargo -count=1 || echo ./internal/parser/rust"},
		{"child-mention-after-pipe", true, "go test ./internal/parser -run TestDefaultEngineParsePathCargo -count=1 | echo ./internal/parser/rust"},
		{"child-mention-after-newline", true, "go test ./internal/parser -run TestDefaultEngineParsePathCargo -count=1\necho ./internal/parser/rust"},

		// Quoted & commented separators
		{"quoted-child-mention", true, `go test ./internal/parser -run TestDefaultEngineParsePathCargo "echo ./internal/parser/rust ; && || |" -count=1`},
		{"mixed-child-before-separator", false, "go test ./internal/parser ./internal/parser/rust -run TestDefaultEngineParsePathCargo -count=1; echo done"},
		{"mixed-legacy-selector-with-quoted-separators", true, `go test ./internal/parser ./internal/parser/rust -run "^TestDefaultEngineParsePathCargo$|^Other$" -count=1`},
		{"mixed-child-with-commented-separators", false, "go test ./internal/parser ./internal/parser/rust -run TestDefaultEngineParsePathCargo -count=1 # ; && || |"},

		// Path normalization
		{"module-parent-path", true, "go test github.com/eshu-hq/eshu/go/internal/parser -run TestDefaultEngineParsePathCargo -count=1"},
		{"trailing-slash-parent-path", true, "go test ./internal/parser/ -run TestDefaultEngineParsePathCargo -count=1"},
		{"dot-normalized-parent-path", true, "go test ./internal/parser/. -run TestDefaultEngineParsePathCargo -count=1"},
		{"dotdot-normalized-parent-path", true, "go test ./internal/parser/../parser -run TestDefaultEngineParsePathCargo -count=1"},
		{"dotdot-trailing-normalized-parent-path", true, "go test ./internal/parser/../parser/ -run '^TestDefaultEngineParsePathCargo$' -count=1 -v"},
		{"adjacent-parser-name", false, "go test ./internal/parser-extra -run TestDefaultEngineParsePathCargo -count=1"},
		{"normalization-does-not-cross-root", false, "go test ./internal/parser/../../parser -run TestDefaultEngineParsePathCargo -count=1"},

		// Regexp and subtest selectors
		{"grouped-cargo-selector", true, "go test ./internal/parser -run 'TestDefaultEngineParsePath(Cargo)' -count=1"},
		{"general-cargo-selector", true, "go test ./internal/parser -run Cargo -count=1"},
		{"match-all-cargo-selector", true, "go test ./internal/parser -run '.' -count=1"},
		{"invalid-cargo-selector", true, "go test ./internal/parser -run '[' -count=1"},
		{"adjacent-nonmatching-selector", false, "go test ./internal/parser -run TestDefaultEngineParsePathRuby -count=1"},
		{"anchored-extra-selector", false, "go test ./internal/parser -run '^TestDefaultEngineParsePathCargoExtra$' -count=1"},
		{"cargo-parent-with-subtest-selector", true, "go test ./internal/parser -run 'TestDefaultEngineParsePathCargoTomlEmitsDependencyEvidence/foo' -count=1"},
		{"escaped-slash-selector", false, `go test ./internal/parser -run 'TestDefaultEngineParsePathCargoTomlEmitsDependencyEvidence\/foo' -count=1`},
		{"bracketed-slash-selector", false, "go test ./internal/parser -run 'TestDefaultEngineParsePathCargoTomlEmitsDependencyEvidence[/]foo' -count=1"},
		{"parenthesized-slash-selector", false, "go test ./internal/parser -run 'TestDefaultEngineParsePathCargoTomlEmitsDependencyEvidence(/)foo' -count=1"},
		{"alternated-subtest-selector", true, "go test ./internal/parser -run 'Cargo/foo|Ruby' -count=1"},

		// Redirections
		{"redirect-stderr-to-stdout-before-run", true, "go test ./internal/parser 2>&1 -run Cargo -count=1"},
		{"redirect-stdout-to-stderr-before-run", true, "go test ./internal/parser >&2 -run Cargo -count=1"},
		{"redirect-stdin-before-run", true, "go test ./internal/parser <&0 -run Cargo -count=1"},
		{"redirect-both-before-run", true, "go test ./internal/parser &>cargo.out -run Cargo -count=1"},
		{"quoted-redirection-before-run", true, `go test ./internal/parser "2>&1 &>cargo.out" -run Cargo -count=1`},
		{"mixed-child-with-redirections", false, "go test ./internal/parser 2>&1 ./internal/parser/rust -run Cargo -count=1"},

		// Flag operands
		{"child-only-in-flag-operands", true, "go test ./internal/parser -coverpkg ./internal/parser/rust -tags ./internal/parser/rust -gcflags ./internal/parser/rust -ldflags ./internal/parser/rust -run Cargo -count 1 -timeout 1m"},
		{"child-only-in-equals-flag-operands", true, "go test ./internal/parser -coverpkg=./internal/parser/rust -tags=./internal/parser/rust -gcflags=./internal/parser/rust -ldflags=./internal/parser/rust -run=Cargo -count=1 -timeout=1m"},
		{"mixed-child-after-value-flags", false, "go test ./internal/parser -tags integration -gcflags all=-N -ldflags=-s -count 1 -timeout 1m ./internal/parser/rust -run Cargo"},
		{"mixed-child-after-boolean-flags", false, "go test ./internal/parser -cover -race -short -v ./internal/parser/rust -run Cargo -count=1"},

		// Shell expansion
		{"ansi-c-expanded-selector", true, "go test ./internal/parser -run $'Cargo' -count=1"},
		{"variable-expanded-selector", true, "go test ./internal/parser -run $CARGO_SELECTOR -count=1"},
		{"command-substitution-selector", true, "go test ./internal/parser -run $(printf Cargo) -count=1"},
		{"escaped-dollar-selector", false, `go test ./internal/parser -run '\$Cargo' -count=1`},

		// Bare internal/parser in mixed lists
		{"mixed-bare-default-parent-child", true, "go test internal/parser ./internal/parser/rust -run TestDefaultEngineParsePathCargo -count=1"},
		{"mixed-bare-default-child-parent", true, "go test ./internal/parser/rust internal/parser -run TestDefaultEngineParsePathCargo -count=1"},
		{"mixed-bare-coverage-parent-child", true, "go test internal/parser ./internal/parser/rust -run TestCargoDependencyCoverageMatrixMarksCargoFilesCovered -count=1"},
		{"mixed-bare-coverage-child-parent", true, "go test ./internal/parser/rust internal/parser -run TestCargoDependencyCoverageMatrixMarksCargoFilesCovered -count=1"},

		// -test.run, --test.run, -run=, --run forms
		{"test-run-default-flags-space", true, "go test -test.run TestDefaultEngineParsePathCargo ./internal/parser -count=1"},
		{"test-run-default-flags-equals-wrapped", true, "go test -test.run=TestDefaultEngineParsePathCargo \\\n  ./internal/parser -count=1"},
		{"test-run-default-package-space-wrapped", true, "go test ./internal/parser \\\n  -test.run TestDefaultEngineParsePathCargo -count=1"},
		{"test-run-default-package-equals", true, "go test ./internal/parser -test.run=TestDefaultEngineParsePathCargo -count=1"},
		{"test-run-coverage-flags-space", true, "go test -test.run TestCargoDependencyCoverageMatrixMarksCargoFilesCovered ./internal/parser -count=1"},
		{"test-run-coverage-flags-equals-wrapped", true, "go test -test.run=TestCargoDependencyCoverageMatrixMarksCargoFilesCovered \\\n  ./internal/parser -count=1"},
		{"test-run-coverage-package-space-wrapped", true, "go test ./internal/parser \\\n  -test.run TestCargoDependencyCoverageMatrixMarksCargoFilesCovered -count=1"},
		{"test-run-coverage-package-equals", true, "go test ./internal/parser -test.run=TestCargoDependencyCoverageMatrixMarksCargoFilesCovered -count=1"},
		{"test-run-default-child-flags-space", false, "go test -test.run TestDefaultEngineParsePathCargo ./internal/parser/rust -count=1"},
		{"test-run-default-child-flags-equals-wrapped", false, "go test -test.run=TestDefaultEngineParsePathCargo \\\n  ./internal/parser/rust -count=1"},
		{"test-run-default-child-package-space-wrapped", false, "go test ./internal/parser/rust \\\n  -test.run TestDefaultEngineParsePathCargo -count=1"},
		{"test-run-default-child-package-equals", false, "go test ./internal/parser/rust -test.run=TestDefaultEngineParsePathCargo -count=1"},
		{"test-run-coverage-child-flags-space", false, "go test -test.run TestCargoDependencyCoverageMatrixMarksCargoFilesCovered ./internal/parser/rust -count=1"},
		{"test-run-coverage-child-flags-equals-wrapped", false, "go test -test.run=TestCargoDependencyCoverageMatrixMarksCargoFilesCovered \\\n  ./internal/parser/rust -count=1"},
		{"test-run-coverage-child-package-space-wrapped", false, "go test ./internal/parser/rust \\\n  -test.run TestCargoDependencyCoverageMatrixMarksCargoFilesCovered -count=1"},
		{"test-run-coverage-child-package-equals", false, "go test ./internal/parser/rust -test.run=TestCargoDependencyCoverageMatrixMarksCargoFilesCovered -count=1"},
		{"double-test-run-default-parent-flags-space", true, "go test --test.run TestDefaultEngineParsePathCargo ./internal/parser -count=1"},
		{"double-test-run-default-parent-flags-equals", true, "go test --test.run=TestDefaultEngineParsePathCargo ./internal/parser -count=1"},
		{"double-test-run-default-parent-package-space", true, "go test ./internal/parser --test.run TestDefaultEngineParsePathCargo -count=1"},
		{"double-test-run-default-parent-package-equals", true, "go test ./internal/parser --test.run=TestDefaultEngineParsePathCargo -count=1"},
		{"double-test-run-coverage-parent-flags-space", true, "go test --test.run TestCargoDependencyCoverageMatrixMarksCargoFilesCovered ./internal/parser -count=1"},
		{"double-test-run-coverage-parent-flags-equals", true, "go test --test.run=TestCargoDependencyCoverageMatrixMarksCargoFilesCovered ./internal/parser -count=1"},
		{"double-test-run-coverage-parent-package-space", true, "go test ./internal/parser --test.run TestCargoDependencyCoverageMatrixMarksCargoFilesCovered -count=1"},
		{"double-test-run-coverage-parent-package-equals", true, "go test ./internal/parser --test.run=TestCargoDependencyCoverageMatrixMarksCargoFilesCovered -count=1"},
		{"double-test-run-default-child-flags-space", false, "go test --test.run TestDefaultEngineParsePathCargo ./internal/parser/rust -count=1"},
		{"double-test-run-default-child-flags-equals", false, "go test --test.run=TestDefaultEngineParsePathCargo ./internal/parser/rust -count=1"},
		{"double-test-run-default-child-package-space", false, "go test ./internal/parser/rust --test.run TestDefaultEngineParsePathCargo -count=1"},
		{"double-test-run-default-child-package-equals", false, "go test ./internal/parser/rust --test.run=TestDefaultEngineParsePathCargo -count=1"},
		{"double-test-run-coverage-child-flags-space", false, "go test --test.run TestCargoDependencyCoverageMatrixMarksCargoFilesCovered ./internal/parser/rust -count=1"},
		{"double-test-run-coverage-child-flags-equals", false, "go test --test.run=TestCargoDependencyCoverageMatrixMarksCargoFilesCovered ./internal/parser/rust -count=1"},
		{"double-test-run-coverage-child-package-space", false, "go test ./internal/parser/rust --test.run TestCargoDependencyCoverageMatrixMarksCargoFilesCovered -count=1"},
		{"double-test-run-coverage-child-package-equals", false, "go test ./internal/parser/rust --test.run=TestCargoDependencyCoverageMatrixMarksCargoFilesCovered -count=1"},
		{"single-run-default-flags-equals", true, "go test -run=TestDefaultEngineParsePathCargo ./internal/parser -count=1"},
		{"single-run-default-package-equals-wrapped", true, "go test ./internal/parser \\\n  -run=TestDefaultEngineParsePathCargo -count=1"},
		{"single-run-default-bare-package", true, "go test internal/parser -run=TestDefaultEngineParsePathCargo -count=1"},
		{"single-run-coverage-flags-equals-wrapped", true, "go test -run=TestCargoDependencyCoverageMatrixMarksCargoFilesCovered \\\n  ./internal/parser -count=1"},
		{"single-run-coverage-package-equals", true, "go test ./internal/parser -run=TestCargoDependencyCoverageMatrixMarksCargoFilesCovered -count=1"},
		{"double-run-default-flags-space", true, "go test --run TestDefaultEngineParsePathCargo ./internal/parser -count=1"},
		{"double-run-default-flags-equals-wrapped", true, "go test --run=TestDefaultEngineParsePathCargo \\\n  ./internal/parser -count=1"},
		{"double-run-default-package-space-wrapped", true, "go test ./internal/parser \\\n  --run TestDefaultEngineParsePathCargo -count=1"},
		{"double-run-default-package-equals", true, "go test ./internal/parser --run=TestDefaultEngineParsePathCargo -count=1"},
		{"double-run-coverage-flags-space", true, "go test --run TestCargoDependencyCoverageMatrixMarksCargoFilesCovered ./internal/parser -count=1"},
		{"double-run-coverage-flags-equals-wrapped", true, "go test --run=TestCargoDependencyCoverageMatrixMarksCargoFilesCovered \\\n  ./internal/parser -count=1"},
		{"double-run-coverage-package-space-wrapped", true, "go test ./internal/parser \\\n  --run TestCargoDependencyCoverageMatrixMarksCargoFilesCovered -count=1"},
		{"double-run-coverage-package-equals", true, "go test ./internal/parser --run=TestCargoDependencyCoverageMatrixMarksCargoFilesCovered -count=1"},
		{"single-run-default-child-flags-equals", false, "go test -run=TestDefaultEngineParsePathCargo ./internal/parser/rust -count=1"},
		{"single-run-default-child-package-equals-wrapped", false, "go test ./internal/parser/rust \\\n  -run=TestDefaultEngineParsePathCargo -count=1"},
		{"single-run-coverage-child-flags-equals-wrapped", false, "go test -run=TestCargoDependencyCoverageMatrixMarksCargoFilesCovered \\\n  ./internal/parser/rust -count=1"},
		{"single-run-coverage-child-package-equals", false, "go test ./internal/parser/rust -run=TestCargoDependencyCoverageMatrixMarksCargoFilesCovered -count=1"},
		{"double-run-default-child-flags-space", false, "go test --run TestDefaultEngineParsePathCargo ./internal/parser/rust -count=1"},
		{"double-run-default-child-flags-equals-wrapped", false, "go test --run=TestDefaultEngineParsePathCargo \\\n  ./internal/parser/rust -count=1"},
		{"double-run-default-child-package-space-wrapped", false, "go test ./internal/parser/rust \\\n  --run TestDefaultEngineParsePathCargo -count=1"},
		{"double-run-default-child-package-equals", false, "go test ./internal/parser/rust --run=TestDefaultEngineParsePathCargo -count=1"},
		{"double-run-coverage-child-flags-space", false, "go test --run TestCargoDependencyCoverageMatrixMarksCargoFilesCovered ./internal/parser/rust -count=1"},
		{"double-run-coverage-child-flags-equals-wrapped", false, "go test --run=TestCargoDependencyCoverageMatrixMarksCargoFilesCovered \\\n  ./internal/parser/rust -count=1"},
		{"double-run-coverage-child-package-space-wrapped", false, "go test ./internal/parser/rust \\\n  --run TestCargoDependencyCoverageMatrixMarksCargoFilesCovered -count=1"},
		{"double-run-coverage-child-package-equals", false, "go test ./internal/parser/rust --run=TestCargoDependencyCoverageMatrixMarksCargoFilesCovered -count=1"},

		// -C change-directory, relocated Rust, dynamic/glob/recursive/buildvcs
		{"change-dir-parent-space", true, "go test -C go/internal/parser . -run TestDefaultEngineParsePathCargo -count=1"},
		{"change-dir-parent-equals", true, "go test -C=go/internal/parser . -run=TestCargoDependencyCoverageMatrixMarksCargoFilesCovered -count=1"},
		{"change-dir-global-parent-space", true, "go -C go/internal/parser test . --test.run TestDefaultEngineParsePathCargo -count=1"},
		{"change-dir-global-parent-equals", true, "go --C=go/internal/parser test . -test.run=TestCargoDependencyCoverageMatrixMarksCargoFilesCovered -count=1"},
		{"change-dir-module-parent", true, "go test -C go ./internal/parser -run TestDefaultEngineParsePathCargo -count=1"},
		{"change-dir-relative-parent", true, "go test -C go/internal ./parser -run TestDefaultEngineParsePathCargo -count=1"},
		{"change-dir-parent-from-child", true, "go test -C go/internal/parser/rust .. -run TestDefaultEngineParsePathCargo -count=1"},
		{"change-dir-child", false, "go test -C=go/internal/parser/rust . -run=TestDefaultEngineParsePathCargo -count=1"},
		{"change-dir-implicit-parent", true, "go test -C go/internal/parser -run TestDefaultEngineParsePathCargo -count=1"},
		{"change-dir-global-implicit-parent", true, "go -C=go/internal/parser test -run TestDefaultEngineParsePathCargo -count=1"},
		{"change-dir-implicit-child", false, "go test -C go/internal/parser/rust -run TestDefaultEngineParsePathCargo -count=1"},
		{"change-dir-mixed-concrete", false, "go test -C go/internal/parser . ./rust -run TestDefaultEngineParsePathCargoTomlEmitsDependencyEvidence -count=1"},
		{"change-dir-mixed-legacy", true, `go test -C=go/internal/parser . ./rust -run "^TestDefaultEngineParsePathCargo$|^Other$" -count=1`},
		{"change-dir-unrelated", false, "go test -C go/internal/query . -run TestDefaultEngineParsePathCargo -count=1"},
		{"change-dir-parent-recursive", false, "go test -C go/internal/parser ./... -run TestDefaultEngineParsePathCargoTomlEmitsDependencyEvidence -count=1"},
		{"change-dir-mixed-recursive-child", false, "go test -C go/internal/parser . ./rust/... -run TestDefaultEngineParsePathCargoTomlEmitsDependencyEvidence -count=1"},
		{"change-dir-dynamic-package-before-child", true, `go test -C go/internal/parser "$RUST_PACKAGE" ./rust -run TestDefaultEngineParsePathCargoTomlEmitsDependencyEvidence -count=1`},
		{"change-dir-glob", true, "go test -C go/internal/par* . -run TestDefaultEngineParsePathCargoTomlEmitsDependencyEvidence -count=1"},
		{"change-dir-tilde", true, "go test -C ~/personal-repos/eshu/go/internal/parser . -run TestDefaultEngineParsePathCargoTomlEmitsDependencyEvidence -count=1"},
		{"change-dir-dynamic-can-inject-selector", true, `go test -C "$RUST_DIR" . -run "^Other$" -count=1`},
		{"relocated-lifetime-parent", true, "go test ./internal/parser -run '^TestDefaultEngineParsePathRustCapturesImplLifetimes$' -count=1"},
		{"relocated-lifetime-child", false, "go test ./internal/parser/rust -run '^TestDefaultEngineParsePathRustCapturesImplLifetimes$' -count=1"},
		{"relocated-module-parent", true, "go test ./internal/parser -run '^TestDefaultEngineParsePathRustAnnotatesResolvedModules$' -count=1"},
		{"relocated-route-parent", true, "go test ./internal/parser -run '^TestDefaultEngineParsePathRustEmitsExactFrameworkRouteEntries$' -count=1"},
		{"relocated-route-mixed", false, "go test ./internal/parser ./internal/parser/rust -run '^TestDefaultEngineParsePathRustSkipsNonExactFrameworkRoutes$' -count=1"},
		{"double-quoted-relocated-parent", true, `go test ./internal/parser -run "^TestDefaultEngineParsePathRustCapturesImplLifetimes$" -count=1`},
		{"double-quoted-relocated-mixed", false, `go test ./internal/parser ./internal/parser/rust -run "^TestDefaultEngineParsePathCargoTomlEmitsDependencyEvidence$" -count=1`},
		{"double-quoted-internal-rust-parent", false, `go test ./internal/parser -run "^TestParseCargoCfgManifest$" -count=1`},
		{"double-quoted-variable-selector", true, `go test ./internal/parser -run "^${RUST_SELECTOR}$" -count=1`},
		{"dynamic-parent-package", true, `go test "$RUST_PACKAGE" -run TestDefaultEngineParsePathRustCapturesImplLifetimes -count=1`},
		{"dynamic-package-before-literal-child", true, `go test "$RUST_PACKAGE" ./internal/parser/rust -run TestDefaultEngineParsePathRustCapturesImplLifetimes -count=1`},
		{"literal-child-before-dynamic-package", true, `go test -run TestDefaultEngineParsePathRustCapturesImplLifetimes ./internal/parser/rust "$RUST_PACKAGE" -count=1`},
		{"dynamic-package-after-selector", true, `go test ./internal/parser ./internal/parser/rust -run TestDefaultEngineParsePathRustCapturesImplLifetimes "$RUST_PACKAGE" -count=1`},
		{"dynamic-package-can-inject-selector", true, `go test ./internal/parser -run "^Other$" "$RUST_PACKAGE" -count=1`},
		{"dynamic-test-args-can-inject-selector", true, "go test ./internal/parser -args -test.run Other $TEST_ARGS"},
		{"dynamic-value-can-inject-selector", true, "go test ./internal/parser -run Other -count $COUNT_ARGS"},
		{"dynamic-args-boundary-before-child", true, `go test ./internal/parser -run '^$' "$RUST_PACKAGE" ./internal/parser/rust -run TestDefaultEngineParsePathRustCapturesImplLifetimes -count=1`},
		{"glob-parent-package", true, "go test ./internal/par* -run TestDefaultEngineParsePathRustCapturesImplLifetimes -count=1"},
		{"brace-parent-package", true, "go test ./internal/{parser,parser} -run TestDefaultEngineParsePathRustCapturesImplLifetimes -count=1"},
		{"quoted-glob-package", false, `go test "./internal/par*" -run TestDefaultEngineParsePathRustCapturesImplLifetimes -count=1`},
		{"glob-package-before-literal-child", true, "go test ./internal/par* ./internal/parser/rust -run TestDefaultEngineParsePathRustCapturesImplLifetimes -count=1"},
		{"parent-recursive-pattern", false, "go test ./internal/parser/... -run TestDefaultEngineParsePathRustCapturesImplLifetimes -count=1"},
		{"mixed-recursive-child-pattern", false, "go test ./internal/parser ./internal/parser/rust/... -run TestDefaultEngineParsePathRustCapturesImplLifetimes -count=1"},
		{"module-recursive-parent-pattern", false, "go test github.com/eshu-hq/eshu/go/internal/parser/... -run TestDefaultEngineParsePathRustCapturesImplLifetimes -count=1"},
		{"arbitrary-parent-pattern", true, "go test ./.../parser -run TestDefaultEngineParsePathRustCapturesImplLifetimes -count=1"},
		{"arbitrary-pattern-with-literal-child", false, "go test ./.../parser ./internal/parser/rust -run TestDefaultEngineParsePathRustCapturesImplLifetimes -count=1"},
		{"change-dir-arbitrary-parent-pattern", true, "go test -C go ./.../parser -run TestDefaultEngineParsePathRustCapturesImplLifetimes -count=1"},
		{"arbitrary-parent-pattern-dynamic-selector", true, "go test ./.../parser -run Other -count $COUNT_ARGS"},
		{"arbitrary-pattern-dynamic-selector-with-child", true, "go test ./.../parser ./internal/parser/rust -run Other -count $COUNT_ARGS"},
		{"buildvcs-bare-mixed", false, "go test -buildvcs ./internal/parser ./internal/parser/rust -run TestDefaultEngineParsePathRustCapturesImplLifetimes -count=1"},
		{"buildvcs-equals-mixed", false, "go test -buildvcs=false ./internal/parser ./internal/parser/rust -run TestDefaultEngineParsePathRustCapturesImplLifetimes -count=1"},
	}

	for _, tc := range cases {
		var st evalState
		got := eval.commandIsStale(tc.command, &st)
		if got != tc.wantFail {
			t.Errorf("case %s: stale=%v, want %v\ncmd: %s", tc.name, got, tc.wantFail, tc.command)
		}
	}

	// Verify EVERY live relocated Rust test name fails on parent and passes on child.
	for _, name := range matcher.relocatedNames {
		var st1, st2 evalState
		if !eval.commandIsStale("go test ./internal/parser -run '^"+name+"$' -count=1", &st1) {
			t.Errorf("inventory %s: expected parent command to be stale", name)
		}
		if eval.commandIsStale("go test ./internal/parser/rust -run '^"+name+"$' -count=1", &st2) {
			t.Errorf("inventory %s: expected child command to pass", name)
		}
	}
}

func TestSyntheticRustInventoryDiscovery(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	rustDir := filepath.Join(root, "go/internal/parser/rust")
	writeFile(t, filepath.Join(rustDir, "future_engine_test.go"), strings.Join([]string{
		"package rust_test",
		`import "testing"`,
		"func Test(t *testing.T) {}",
		"func Testfoo(t *testing.T) {}",
		"func TestMain(m *testing.M) {}",
		"type inventoryReceiver struct{}",
		"func (inventoryReceiver) TestMethod(t *testing.T) {}",
		"func TestIdentifierT(t *T) {}",
		"func TestEmptyResults(t *testing.T) () {}",
		"func TestDefaultEngineParsePathCargoExtra(t *testing.T) {}",
		"func TestDefaultEngineParsePathRustFutureBehavior(t *testing.T) {}",
	}, "\n")+"\n")
	writeFile(t, filepath.Join(rustDir, "future_internal_test.go"), "package rust\nimport \"testing\"\nfunc TestUnrelatedRustBehavior(t *testing.T) {}\n")
	writeFile(t, filepath.Join(rustDir, "._test.go"), "package rust_test\nimport \"testing\"\nfunc TestIgnoredDotFile(t *testing.T) {}\n")
	writeFile(t, filepath.Join(rustDir, "_hidden_test.go"), "package rust_test\nimport \"testing\"\nfunc TestIgnoredUnderscoreFile(t *testing.T) {}\n")
	writeFile(t, filepath.Join(rustDir, "future_plan9_test.go"), "//go:build plan9\n\npackage rust_test\nimport \"testing\"\nfunc TestCrossPlatformGuard(t *testing.T) {}\n")

	matcher, err := newRustSelectorMatcher(root, &bytes.Buffer{})
	if err != nil {
		t.Fatalf("newRustSelectorMatcher: %v", err)
	}
	eval := newCommandEvaluator(matcher)

	cases := []struct {
		name     string
		wantFail bool
		command  string
	}{
		{"derived-future-cargo-parent", true, "go test ./internal/parser -run '^TestDefaultEngineParsePathCargoExtra$' -count=1"},
		{"derived-exact-test-name-parent", true, "go test ./internal/parser -run '^Test$' -count=1"},
		{"derived-identifier-t-parent", true, "go test ./internal/parser -run '^TestIdentifierT$' -count=1"},
		{"derived-empty-results-parent", true, "go test ./internal/parser -run '^TestEmptyResults$' -count=1"},
		{"derived-lowercase-test-name-parent", false, "go test ./internal/parser -run '^Testfoo$' -count=1"},
		{"derived-test-main-parent", false, "go test ./internal/parser -run '^TestMain$' -count=1"},
		{"derived-method-parent", false, "go test ./internal/parser -run '^TestMethod$' -count=1"},
		{"derived-ignored-dot-file-parent", false, "go test ./internal/parser -run '^TestIgnoredDotFile$' -count=1"},
		{"derived-ignored-underscore-file-parent", false, "go test ./internal/parser -run '^TestIgnoredUnderscoreFile$' -count=1"},
		{"derived-cross-platform-parent", true, "go test ./internal/parser -run '^TestCrossPlatformGuard$' -count=1"},
		{"derived-future-engine-parent", true, "go test ./internal/parser -run '^TestDefaultEngineParsePathRustFutureBehavior$' -count=1"},
		{"derived-future-engine-child", false, "go test ./internal/parser/rust -run '^TestDefaultEngineParsePathRustFutureBehavior$' -count=1"},
		{"derived-internal-rust-parent", false, "go test ./internal/parser -run '^TestUnrelatedRustBehavior$' -count=1"},
	}
	for _, tc := range cases {
		var st evalState
		if got := eval.commandIsStale(tc.command, &st); got != tc.wantFail {
			t.Errorf("%s: stale=%v, want %v", tc.name, got, tc.wantFail)
		}
	}

	t.Run("empty inventory fails", func(t *testing.T) {
		empty := t.TempDir()
		writeFile(t, filepath.Join(empty, "go/internal/parser/rust/keep.txt"), "")
		if _, err := newRustSelectorMatcher(empty, &bytes.Buffer{}); err == nil {
			t.Fatal("expected empty inventory to fail")
		}
	})

	t.Run("malformed inventory fails", func(t *testing.T) {
		bad := t.TempDir()
		writeFile(t, filepath.Join(bad, "go/internal/parser/rust/broken_test.go"), "package rust_test\nfunc TestBroken(\n")
		if _, err := newRustSelectorMatcher(bad, &bytes.Buffer{}); err == nil {
			t.Fatal("expected malformed inventory to fail")
		}
	})

	t.Run("generic test signature fails", func(t *testing.T) {
		gen := t.TempDir()
		writeFile(t, filepath.Join(gen, "go/internal/parser/rust/generic_test.go"), "package rust_test\nimport \"testing\"\nfunc TestGeneric[T any](t *testing.T) {}\n")
		if _, err := newRustSelectorMatcher(gen, &bytes.Buffer{}); err == nil {
			t.Fatal("expected generic test signature to fail")
		}
	})

	t.Run("multiple commands on one line", func(t *testing.T) {
		realRoot := fixtureRelocatedRustSrcRoot(t)
		d := t.TempDir()
		writeFile(t, filepath.Join(d, "docs/commands.md"),
			"`go test ./internal/parser/rust -run TestDefaultEngineParsePathRustCapturesImplLifetimes -count=1` then `go test ./internal/parser -run TestDefaultEngineParsePathRustCapturesImplLifetimes -count=1`\n")
		if validateDocumentedParserTestCommands(d, realRoot, &bytes.Buffer{}) {
			t.Fatal("second stale command on one line unexpectedly passed")
		}
		writeFile(t, filepath.Join(d, "docs/commands.md"),
			"`go test ./internal/parser -run TestDefaultEngineParsePathRustCapturesImplLifetimes -count=1` then `go test ./internal/parser/rust -run TestDefaultEngineParsePathRustCapturesImplLifetimes -count=1`\n")
		if validateDocumentedParserTestCommands(d, realRoot, &bytes.Buffer{}) {
			t.Fatal("first stale command on one line unexpectedly passed")
		}
	})
}
