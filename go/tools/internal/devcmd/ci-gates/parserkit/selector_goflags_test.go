// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package parserkit

import (
	"bytes"
	"fmt"
	"path/filepath"
	"testing"
)

type markdownScanCase struct {
	name     string
	wantFail bool
	markdown string
}

func runMarkdownScanCases(t *testing.T, cases []markdownScanCase) {
	t.Helper()
	realRoot := fixtureRelocatedRustSrcRoot(t)
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			writeFile(t, filepath.Join(dir, "docs/public/contributing-language-support.md"), tc.markdown)
			var errBuf bytes.Buffer
			passed := validateDocumentedParserTestCommands(dir, realRoot, &errBuf)
			gotFail := !passed
			if gotFail != tc.wantFail {
				t.Fatalf("case %s: fail=%v, want %v\nmarkdown:\n%s\nstderr:\n%s",
					tc.name, gotFail, tc.wantFail, tc.markdown, errBuf.String())
			}
		})
	}
}

func inlineSpan(cmd string) string   { return "\n`" + cmd + "`\n" }
func fencedBash(cmd string) string   { return "\n```bash\n" + cmd + "\n```\n" }
func delimited(d, cmd string) string { return "\n" + d + cmd + d + "\n" }
func customFence(open, cmd, closeFence string) string {
	return fmt.Sprintf("\n%sbash\n%s\n%s\n", open, cmd, closeFence)
}

func TestDocumentedSelectorGoflagsAndWrapperIntegration(t *testing.T) {
	t.Parallel()

	cases := []markdownScanCase{
		{"separator-stale-parent", true, inlineSpan(`go test ./internal/parser -run Cargo -count=1; echo ./internal/parser/rust`)},
		{"separator-current-mixed", false, inlineSpan(`go test ./internal/parser ./internal/parser/rust -run Cargo -count=1; echo done`)},
		{"normalized-path-stale-parent", true, inlineSpan(`go test ./internal/parser/../parser/ -run Cargo -count=1`)},
		{"normalized-path-current-mixed", false, inlineSpan(`go test ./internal/parser/. ./internal/parser/rust -run Cargo -count=1`)},
		{"shell-cd-parent-dot-stale", true, inlineSpan(`cd go/internal/parser && go test . -run 'TestDefaultEngineParsePathRustCapturesImplLifetimes$' -count=1`)},
		{"shell-cd-child-dot-current", false, inlineSpan(`cd go/internal/parser/rust && go test . -run 'TestDefaultEngineParsePathRustCapturesImplLifetimes$' -count=1`)},
		{"shell-cd-parent-relative-child-current", false, inlineSpan(`cd go/internal/parser && go test ./rust -run 'TestDefaultEngineParsePathRustCapturesImplLifetimes$' -count=1`)},
		{"shell-cd-child-env-prefix-current", false, inlineSpan(`cd go/internal/parser/rust && GOTOOLCHAIN=go1.26.6 go test . -run 'TestDefaultEngineParsePathRustCapturesImplLifetimes$' -count=1`)},
		{"shell-cd-child-continued-env-prefix-current", false, inlineSpan("cd go/internal/parser/rust && \\\nGOTOOLCHAIN=go1.26.6 go test . -run TestDefaultEngineParsePathRustCapturesImplLifetimes -count=1")},
		{"shell-cd-child-multiple-env-prefixes-current", false, inlineSpan(`cd go/internal/parser/rust && GOTOOLCHAIN=go1.26.6 GOCACHE=/tmp/eshu-cache go test . -run 'TestDefaultEngineParsePathRustCapturesImplLifetimes$' -count=1`)},
		{"goflags-relocated-parent-stale", true, inlineSpan(`GOFLAGS="-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$" go test ./internal/parser -count=1`)},
		{"goflags-unquoted-parent-stale", true, inlineSpan(`GOFLAGS=-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$ go test ./internal/parser -count=1`)},
		{"goflags-multiple-flags-parent-stale", true, inlineSpan(`GOFLAGS="-count=1 --run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$" go test ./internal/parser`)},
		{"goflags-env-parent-stale", true, inlineSpan(`env GOFLAGS='-test.run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$' go test ./internal/parser -count=1`)},
		{"goflags-assignment-before-env-parent-stale", true, inlineSpan(`GOFLAGS='-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$' env GOTOOLCHAIN=go1.26.6 go test ./internal/parser -count=1`)},
		{"goflags-export-newline-parent-stale", true, inlineSpan("export GOFLAGS=\"-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$\"\ngo test ./internal/parser -count=1")},
		{"goflags-export-semicolon-parent-stale", true, inlineSpan(`export GOFLAGS="-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$"; go test ./internal/parser -count=1`)},
		{"goflags-export-and-parent-stale", true, inlineSpan(`export GOFLAGS="-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$" && go test ./internal/parser -count=1`)},
		{"goflags-export-newline-child-current", false, inlineSpan("export GOFLAGS=\"-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$\"\ngo test ./internal/parser/rust -count=1")},
		{"goflags-export-newline-unrelated-current", false, inlineSpan("export GOFLAGS=\"-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$\"\ngo test ./internal/query -count=1")},
		{"goflags-export-unset-current", false, inlineSpan("export GOFLAGS=\"-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$\"\nunset GOFLAGS\ngo test ./internal/parser -count=1")},
		{"goflags-export-cli-override-current", false, inlineSpan("export GOFLAGS=\"-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$\"\ngo test ./internal/parser -run TestDefaultEngineParsePathRuby -count=1")},
		{"goflags-export-command-assignment-override-current", false, inlineSpan("export GOFLAGS=\"-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$\"\nGOFLAGS=-run=^TestDefaultEngineParsePathRuby$ go test ./internal/parser -count=1")},
		{"goflags-export-cli-relocated-override-stale", true, inlineSpan("export GOFLAGS=\"-run=^TestDefaultEngineParsePathRuby$\"\ngo test ./internal/parser -run TestDefaultEngineParsePathRustCapturesImplLifetimes -count=1")},
		{"goflags-export-dynamic-parent-stale", true, inlineSpan("export GOFLAGS=\"$PARSER_TEST_FLAGS\"\ngo test ./internal/parser -count=1")},
		{"goflags-export-or-current", false, inlineSpan(`export GOFLAGS="-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$" || go test ./internal/parser -count=1`)},
		{"goflags-export-pipeline-current", false, inlineSpan(`export GOFLAGS="-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$" | go test ./internal/parser -count=1`)},
		{"goflags-export-background-current", false, inlineSpan(`export GOFLAGS="-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$" & go test ./internal/parser -count=1`)},
		{"goflags-export-n-dialect-stale", true, inlineSpan("export GOFLAGS=\"-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$\"\nexport -n GOFLAGS\ngo test ./internal/parser -count=1")},
		{"goflags-assign-then-export-newline-parent-stale", true, inlineSpan("GOFLAGS=\"-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$\"\nexport GOFLAGS\ngo test ./internal/parser -count=1")},
		{"goflags-assign-then-export-semicolon-parent-stale", true, inlineSpan(`GOFLAGS="-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$"; export GOFLAGS; go test ./internal/parser -count=1`)},
		{"goflags-assign-then-export-first-of-many-parent-stale", true, inlineSpan(`GOFLAGS="-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$"; export GOFLAGS OTHER; go test ./internal/parser -count=1`)},
		{"goflags-assign-then-export-later-of-many-parent-stale", true, inlineSpan("GOFLAGS=\"-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$\"\nexport OTHER GOFLAGS\ngo test ./internal/parser -count=1")},
		{"goflags-first-assignment-then-export-parent-stale", true, inlineSpan(`GOFLAGS="-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$" OTHER=value; export GOFLAGS; go test ./internal/parser -count=1`)},
		{"goflags-later-assignment-then-export-parent-stale", true, inlineSpan(`OTHER=value GOFLAGS="-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$"; export GOFLAGS; go test ./internal/parser -count=1`)},
		{"goflags-escaped-space-assignment-then-export-parent-stale", true, inlineSpan(`GOFLAGS=-count=1\ -run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$; export GOFLAGS; go test ./internal/parser`)},
		{"goflags-ansi-c-assignment-then-export-parent-stale", true, inlineSpan(`GOFLAGS=$'-count=1 -run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$'; export GOFLAGS; go test ./internal/parser`)},
		{"goflags-assignment-comment-then-export-parent-stale", true, inlineSpan("GOFLAGS=\"-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$\" # Rust selector\nexport GOFLAGS\ngo test ./internal/parser -count=1")},
		{"goflags-assignment-blank-line-then-export-parent-stale", true, inlineSpan("GOFLAGS=\"-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$\"\n\nexport GOFLAGS\ngo test ./internal/parser -count=1")},
		{"goflags-export-after-command-separator-parent-stale", true, inlineSpan(`true; export GOFLAGS="-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$"; go test ./internal/parser -count=1`)},
		{"goflags-export-after-or-parent-stale", true, inlineSpan(`false || export GOFLAGS="-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$"; go test ./internal/parser -count=1`)},
		{"goflags-export-skipped-after-true-or-current", false, inlineSpan(`true || export GOFLAGS="-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$"; go test ./internal/parser -count=1`)},
		{"goflags-export-skipped-after-false-and-current", false, inlineSpan(`false && export GOFLAGS="-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$"; go test ./internal/parser -count=1`)},
		{"goflags-unset-after-false-or-current", false, inlineSpan(`export GOFLAGS="-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$"; false || unset GOFLAGS; go test ./internal/parser -count=1`)},
		{"goflags-unset-after-true-and-current", false, inlineSpan(`export GOFLAGS="-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$"; true && unset GOFLAGS; go test ./internal/parser -count=1`)},
		{"goflags-wrapper-after-prefix-parent-stale", true, inlineSpan(`GOFLAGS='-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$' sh -c 'printf ignored; go test ./internal/parser -count=1'`)},
		{"goflags-env-wrapper-after-prefix-parent-stale", true, inlineSpan(`env GOFLAGS='-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$' sh -c 'printf ignored; go test ./internal/parser -count=1'`)},
		{"goflags-after-cd-and-command-parent-stale", true, inlineSpan(`cd go/internal/parser && printf ignored && export GOFLAGS='-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$' && go test . -count=1`)},
		{"goflags-brace-export-then-parent-stale", true, inlineSpan(`{ export GOFLAGS='-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$'; }; go test ./internal/parser -count=1`)},
		{"goflags-nested-brace-group-parent-stale", true, inlineSpan(`{ { export GOFLAGS='-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$'; }; go test ./internal/parser -count=1; }`)},
		{"goflags-export-before-assignment-parent-stale", true, inlineSpan("export GOFLAGS\nGOFLAGS=\"-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$\"\ngo test ./internal/parser -count=1")},
		{"goflags-intervening-assignment-parent-stale", true, inlineSpan(`GOFLAGS="-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$"; OTHER=value; export GOFLAGS; go test ./internal/parser -count=1`)},
		{"goflags-export-double-dash-parent-stale", true, inlineSpan(`GOFLAGS="-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$"; export -- GOFLAGS; go test ./internal/parser -count=1`)},
		{"goflags-subshell-parent-stale", true, inlineSpan(`(export GOFLAGS="-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$"; go test ./internal/parser -count=1)`)},
		{"goflags-export-before-subshell-parent-stale", true, inlineSpan(`export GOFLAGS="-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$"; (go test ./internal/parser -count=1)`)},
		{"goflags-continued-go-test-parent-stale", true, inlineSpan("export GOFLAGS=\"-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$\"\ngo \\\n test ./internal/parser -count=1")},
		{"goflags-command-wrapper-parent-stale", true, inlineSpan(`export GOFLAGS="-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$"; command go test ./internal/parser -count=1`)},
		{"goflags-exec-wrapper-parent-stale", true, inlineSpan(`export GOFLAGS="-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$"; exec go test ./internal/parser -count=1`)},
		{"goflags-shell-wrapper-parent-stale", true, inlineSpan(`sh -c 'export GOFLAGS="-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$"; go test ./internal/parser -count=1'`)},
		{"goflags-assignment-shell-wrapper-parent-stale", true, inlineSpan(`GOFLAGS="-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$" sh -c 'go test ./internal/parser -count=1'`)},
		{"goflags-env-shell-wrapper-parent-stale", true, inlineSpan(`env GOFLAGS="-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$" sh -c 'go test ./internal/parser -count=1'`)},
		{"goflags-absolute-go-parent-stale", true, inlineSpan(`export GOFLAGS="-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$"; /usr/local/go/bin/go test ./internal/parser -count=1`)},
		{"goflags-append-export-parent-stale", true, inlineSpan(`export GOFLAGS+="-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$"; go test ./internal/parser -count=1`)},
		{"goflags-brace-group-parent-stale", true, inlineSpan(`{ export GOFLAGS="-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$"; go test ./internal/parser -count=1; }`)},
		{"goflags-export-before-brace-group-parent-stale", true, inlineSpan(`export GOFLAGS="-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$"; { go test ./internal/parser -count=1; }`)},
		{"goflags-command-p-wrapper-parent-stale", true, inlineSpan(`export GOFLAGS="-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$"; command -p go test ./internal/parser -count=1`)},
		{"goflags-subshell-state-does-not-escape-current", false, inlineSpan(`(export GOFLAGS="-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$"); go test ./internal/parser -count=1`)},
		{"goflags-quoted-inert-command-current", false, inlineSpan(`printf '%s\n' 'GOFLAGS=-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$; go test ./internal/parser'`)},
		{"goflags-comment-only-command-current", false, inlineSpan(`# GOFLAGS=-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$; go test ./internal/parser`)},
		{"goflags-fenced-export-parent-stale", true, fencedBash("export GOFLAGS=\"-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$\"\ngo test ./internal/parser -count=1")},
		{"goflags-fenced-escaped-assignment-parent-stale", true, fencedBash(`GOFLAGS=-count=1\ -run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$; export GOFLAGS; go test ./internal/parser`)},
		{"goflags-fenced-quoted-inert-current", false, fencedBash(`printf '%s\n' 'GOFLAGS=-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$; go test ./internal/parser'`)},
		{"run-fenced-quoted-inert-current", false, fencedBash(`printf '%s\n' 'env -C go/internal/parser go test -run TestDefaultEngineParsePathRustCapturesImplLifetimes -count=1'`)},
		{"run-inline-quoted-inert-current", false, inlineSpan(`printf '%s\n' 'env -C go/internal/parser go test -run TestDefaultEngineParsePathRustCapturesImplLifetimes -count=1'`)},
		{"goflags-fenced-heredoc-inert-current", false, fencedBash("cat <<'EOF'\nGOFLAGS=\"-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$\"; export GOFLAGS; go test ./internal/parser\nEOF")},
		{"goflags-fenced-wrapper-continuation-parent-stale", true, fencedBash("GOFLAGS='-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$' sh -c 'printf ignored; go \\\n test ./internal/parser -count=1'")},
		{"goflags-double-backtick-parent-stale", true, delimited("``", `GOFLAGS=-count=1\ -run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$; export GOFLAGS; go test ./internal/parser`)},
		{"goflags-four-backtick-parent-stale", true, customFence("````", `GOFLAGS=-count=1\ -run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$; export GOFLAGS; go test ./internal/parser`, "````")},
		{"goflags-tilde-fence-parent-stale", true, customFence("~~~", `GOFLAGS=-count=1\ -run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$; export GOFLAGS; go test ./internal/parser`, "~~~")},
		{"goflags-longer-closing-fence-parent-stale", true, customFence("```", `GOFLAGS=-count=1\ -run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$; export GOFLAGS; go test ./internal/parser`, "````")},
		{"goflags-standalone-assignment-not-exported-current", false, inlineSpan("GOFLAGS=\"-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$\"\ngo test ./internal/parser -count=1")},
		{"goflags-assign-export-unset-current", false, inlineSpan("GOFLAGS=\"-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$\"\nexport GOFLAGS\nunset GOFLAGS\ngo test ./internal/parser -count=1")},
		{"goflags-export-then-standalone-reassignment-current", false, inlineSpan("export GOFLAGS=\"-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$\"\nGOFLAGS=-run=^TestDefaultEngineParsePathRuby$\ngo test ./internal/parser -count=1")},
	}
	runMarkdownScanCases(t, cases)
}

func TestDocumentedSelectorEnvAndSplitIntegration(t *testing.T) {
	t.Parallel()

	cases := []markdownScanCase{
		{"goflags-env-unset-option-parent-stale", true, inlineSpan(`env -u ESHU_REVIEW_UNUSED GOFLAGS='-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$' GOTOOLCHAIN=go1.26.6 go test ./internal/parser -count=1`)},
		{"goflags-env-path-option-parent-stale", true, inlineSpan(`env -P /opt/homebrew/bin GOFLAGS='-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$' GOTOOLCHAIN=go1.26.6 go test ./internal/parser -count=1`)},
		{"goflags-env-attached-path-option-parent-stale", true, inlineSpan(`env -P/opt/homebrew/bin GOFLAGS='-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$' go test ./internal/parser -count=1`)},
		{"goflags-env-path-option-child-current", false, inlineSpan(`env -P /opt/homebrew/bin GOFLAGS='-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$' go test ./internal/parser/rust -count=1`)},
		{"goflags-env-path-option-unrelated-current", false, inlineSpan(`env -P /opt/homebrew/bin GOFLAGS='-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$' go test ./internal/query -count=1`)},
		{"goflags-env-verbose-option-parent-stale", true, inlineSpan(`env -v GOFLAGS='-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$' go test ./internal/parser -count=1`)},
		{"goflags-env-repeated-verbose-option-parent-stale", true, inlineSpan(`env -vv GOFLAGS='-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$' go test ./internal/parser -count=1`)},
		{"goflags-env-verbose-option-child-current", false, inlineSpan(`env -v GOFLAGS='-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$' go test ./internal/parser/rust -count=1`)},
		{"goflags-env-clustered-ignore-verbose-current", false, inlineSpan(`GOFLAGS=-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$ env -iv GOTOOLCHAIN=local go test ./internal/parser -count=1`)},
		{"goflags-env-clustered-verbose-ignore-current", false, inlineSpan(`GOFLAGS=-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$ env -vi GOTOOLCHAIN=local go test ./internal/parser -count=1`)},
		{"goflags-env-chdir-option-parent-stale", true, inlineSpan(`env -C go GOFLAGS='-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$' go test ./internal/parser -count=1`)},
		{"env-chdir-implicit-parent-stale", true, inlineSpan(`env -C go/internal/parser go test -run TestDefaultEngineParsePathRustCapturesImplLifetimes -count=1`)},
		{"env-chdir-implicit-child-current", false, inlineSpan(`env -C go/internal/parser/rust go test -run TestDefaultEngineParsePathRustCapturesImplLifetimes -count=1`)},
		{"assignment-env-chdir-implicit-parent-stale", true, inlineSpan(`GOTOOLCHAIN=local env -C go/internal/parser go test -run TestDefaultEngineParsePathRustCapturesImplLifetimes -count=1`)},
		{"assignment-env-chdir-implicit-child-current", false, inlineSpan(`GOTOOLCHAIN=local env -C go/internal/parser/rust go test -run TestDefaultEngineParsePathRustCapturesImplLifetimes -count=1`)},
		{"env-chdir-terminator-implicit-parent-stale", true, inlineSpan(`env -C go/internal/parser -- go test -run TestDefaultEngineParsePathRustCapturesImplLifetimes -count=1`)},
		{"env-chdir-terminator-implicit-child-current", false, inlineSpan(`env -C go/internal/parser/rust -- go test -run TestDefaultEngineParsePathRustCapturesImplLifetimes -count=1`)},
		{"env-chdir-absolute-go-implicit-parent-stale", true, inlineSpan(`env -C go/internal/parser /usr/local/go/bin/go test -run TestDefaultEngineParsePathRustCapturesImplLifetimes -count=1`)},
		{"env-chdir-absolute-go-implicit-child-current", false, inlineSpan(`env -C go/internal/parser/rust /usr/local/go/bin/go test -run TestDefaultEngineParsePathRustCapturesImplLifetimes -count=1`)},
		{"env-chdir-escaped-go-path-implicit-parent-stale", true, inlineSpan(`env -C go/internal/parser /Applications/Go\ Tools/bin/go test -run TestDefaultEngineParsePathRustCapturesImplLifetimes -count=1`)},
		{"env-chdir-escaped-go-path-implicit-child-current", false, inlineSpan(`env -C go/internal/parser/rust /Applications/Go\ Tools/bin/go test -run TestDefaultEngineParsePathRustCapturesImplLifetimes -count=1`)},
		{"env-chdir-quoted-go-path-implicit-parent-stale", true, inlineSpan(`env -C go/internal/parser "/Applications/Go Tools/bin/go" test -run TestDefaultEngineParsePathRustCapturesImplLifetimes -count=1`)},
		{"env-chdir-quoted-go-path-implicit-child-current", false, inlineSpan(`env -C go/internal/parser/rust "/Applications/Go Tools/bin/go" test -run TestDefaultEngineParsePathRustCapturesImplLifetimes -count=1`)},
		{"env-chdir-command-implicit-parent-stale", true, inlineSpan(`env -C go/internal/parser command go test -run TestDefaultEngineParsePathRustCapturesImplLifetimes -count=1`)},
		{"env-chdir-command-implicit-child-current", false, inlineSpan(`env -C go/internal/parser/rust command go test -run TestDefaultEngineParsePathRustCapturesImplLifetimes -count=1`)},
		{"env-chdir-exec-implicit-parent-stale", true, inlineSpan(`env -C go/internal/parser exec go test -run TestDefaultEngineParsePathRustCapturesImplLifetimes -count=1`)},
		{"env-chdir-exec-implicit-child-current", false, inlineSpan(`env -C go/internal/parser/rust exec go test -run TestDefaultEngineParsePathRustCapturesImplLifetimes -count=1`)},
		{"env-chdir-command-absolute-go-parent-stale", true, inlineSpan(`env -C go/internal/parser command /usr/local/go/bin/go test -run TestDefaultEngineParsePathRustCapturesImplLifetimes -count=1`)},
		{"env-chdir-command-absolute-go-child-current", false, inlineSpan(`env -C go/internal/parser/rust command /usr/local/go/bin/go test -run TestDefaultEngineParsePathRustCapturesImplLifetimes -count=1`)},
		{"multiline-cd-absolute-go-parent-stale", true, fencedBash("cd go/internal/parser\n/usr/local/go/bin/go test -run TestDefaultEngineParsePathRustCapturesImplLifetimes -count=1")},
		{"multiline-cd-absolute-go-child-current", false, fencedBash("cd go/internal/parser/rust\n/usr/local/go/bin/go test -run TestDefaultEngineParsePathRustCapturesImplLifetimes -count=1")},
		{"shell-prompt-env-chdir-parent-stale", true, inlineSpan(`$ env -C go/internal/parser go test -run TestDefaultEngineParsePathRustCapturesImplLifetimes -count=1`)},
		{"shell-prompt-env-chdir-child-current", false, inlineSpan(`$ env -C go/internal/parser/rust go test -run TestDefaultEngineParsePathRustCapturesImplLifetimes -count=1`)},
		{"quoted-go-chdir-parent-stale", true, fencedBash(`"/usr/local/go/bin/go" -C go/internal/parser test -run TestDefaultEngineParsePathRustCapturesImplLifetimes -count=1`)},
		{"quoted-go-chdir-child-current", false, fencedBash(`"/usr/local/go/bin/go" -C go/internal/parser/rust test -run TestDefaultEngineParsePathRustCapturesImplLifetimes -count=1`)},
		{"goflags-env-attached-chdir-option-child-current", false, inlineSpan(`env -Cgo/internal/parser/rust GOFLAGS='-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$' go test . -count=1`)},
		{"goflags-env-chdir-option-unrelated-current", false, inlineSpan(`env -C go/internal/query GOFLAGS='-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$' go test . -count=1`)},
		{"goflags-env-dynamic-chdir-option-stale", true, inlineSpan(`env -C "$PARSER_DIR" GOFLAGS='-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$' go test . -count=1`)},
		{"goflags-shell-and-env-chdir-parent-stale", true, inlineSpan(`cd go && /usr/bin/env -C internal GOFLAGS='-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$' go test ./parser -count=1`)},
		{"goflags-env-split-string-parent-stale", true, inlineSpan(`GOFLAGS='-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$' /usr/bin/env -S 'GOTOOLCHAIN=go1.26.6 go test ./internal/parser -count=1'`)},
		{"goflags-env-split-string-child-current", false, inlineSpan(`GOFLAGS='-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$' env -S 'go test ./internal/parser/rust -count=1'`)},
		{"goflags-env-split-string-unrelated-current", false, inlineSpan(`GOFLAGS='-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$' env -S 'go test ./internal/query -count=1'`)},
		{"goflags-inside-env-split-chdir-child-current", false, inlineSpan(`env -S '-C go/internal/parser/rust GOFLAGS=-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$ go test . -count=1'`)},
		{"goflags-inside-env-split-chdir-unrelated-current", false, inlineSpan(`env -S '-C go/internal/query GOFLAGS=-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$ go test . -count=1'`)},
		{"goflags-inside-env-split-string-parent-stale", true, inlineSpan(`env -S 'GOFLAGS=-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$ go test ./internal/parser -count=1'`)},
		{"goflags-inside-nested-env-split-string-parent-stale", true, inlineSpan(`env -S 'env GOFLAGS=-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$ GOTOOLCHAIN=go1.26.6 go test ./internal/parser -count=1'`)},
		{"goflags-inside-shell-wrapper-split-string-parent-stale", true, inlineSpan(`env -S 'sh -c "GOFLAGS=-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$ GOTOOLCHAIN=go1.26.6 go test ./internal/parser -count=1"'`)},
		{"goflags-inside-shell-wrapper-split-string-nonmatching-current", false, inlineSpan(`env -S 'sh -c "GOFLAGS=-run=^TestDefaultEngineParsePathRuby$ go test ./internal/parser -count=1"'`)},
		{"goflags-shell-wrapper-local-overrides-inherited-current", false, inlineSpan(`GOFLAGS=-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$ env -S 'sh -c "GOFLAGS=-run=^TestDefaultEngineParsePathRuby$ go test ./internal/parser -count=1"'`)},
		{"goflags-shell-wrapper-last-local-assignment-current", false, inlineSpan(`env -S 'sh -c "GOFLAGS=-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$ GOFLAGS=-run=^TestDefaultEngineParsePathRuby$ go test ./internal/parser -count=1"'`)},
		{"goflags-shell-wrapper-last-local-assignment-stale", true, inlineSpan(`env -S 'sh -c "GOFLAGS=-run=^TestDefaultEngineParsePathRuby$ GOFLAGS=-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$ go test ./internal/parser -count=1"'`)},
		{"goflags-inside-inert-split-string-data-current", false, inlineSpan(`env -S 'printf "GOFLAGS=-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$ go test ./internal/parser\\n"'`)},
		{"goflags-before-inert-split-string-data-current", false, inlineSpan(`GOFLAGS=-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$ env -S 'printf "go test ./internal/parser\\n"'`)},
		{"goflags-inside-login-shell-wrapper-split-string-parent-stale", true, inlineSpan(`env -S '/bin/zsh -lc "GOFLAGS=-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$ go test ./internal/parser -count=1"'`)},
		{"goflags-shell-wrapper-inherits-child-cwd-current", false, inlineSpan(`cd go/internal/parser/rust && env -S 'sh -c "GOFLAGS=-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$ GOTOOLCHAIN=go1.26.6 go test . -count=1"'`)},
		{"goflags-shell-wrapper-composes-inner-child-cwd-current", false, inlineSpan(`cd go && env -S 'sh -c "cd internal/parser/rust && GOFLAGS=-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$ go test . -count=1"'`)},
		{"goflags-shell-wrapper-semicolon-inner-parent-cwd-stale", true, inlineSpan(`env -S 'sh -c "cd go/internal/parser; GOFLAGS=-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$ go test . -count=1"'`)},
		{"goflags-shell-wrapper-semicolon-inner-child-cwd-current", false, inlineSpan(`env -S 'sh -c "cd go/internal/parser/rust; GOFLAGS=-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$ go test . -count=1"'`)},
		{"goflags-shell-wrapper-inherits-env-child-cwd-current", false, inlineSpan(`env -C go/internal/parser/rust -S 'sh -c "GOFLAGS=-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$ go test . -count=1"'`)},
		{"goflags-shell-wrapper-inner-go-chdir-parent-stale", true, inlineSpan(`cd go/internal/parser/rust && env -S 'sh -c "GOFLAGS=-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$ go -C .. test . -count=1"'`)},
		{"goflags-shell-wrapper-inner-go-chdir-child-current", false, inlineSpan(`cd go/internal/parser && env -S 'sh -c "GOFLAGS=-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$ go -C rust test . -count=1"'`)},
		{"goflags-shell-wrapper-preamble-parent-stale", true, inlineSpan(`GOFLAGS=-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$ env -S 'sh -c "unset ESHU_REVIEW_UNUSED; GOTOOLCHAIN=go1.26.6 go test ./internal/parser -count=1"'`)},
		{"goflags-shell-wrapper-and-preamble-parent-stale", true, inlineSpan(`GOFLAGS=-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$ env -S 'sh -c "unset ESHU_REVIEW_UNUSED && GOTOOLCHAIN=go1.26.6 go test ./internal/parser -count=1"'`)},
		{"goflags-shell-wrapper-newline-preamble-parent-stale", true, inlineSpan("GOFLAGS=-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$ env -S 'sh -c \"unset ESHU_REVIEW_UNUSED\nGOTOOLCHAIN=go1.26.6 go test ./internal/parser -count=1\"'")},
		{"goflags-shell-wrapper-comment-newline-parent-stale", true, inlineSpan("env -S 'sh -c \"unset ESHU_REVIEW_UNUSED # comment\nGOFLAGS=-run=TestDefaultEngineParsePathRustCapturesImplLifetimes go test ./internal/parser -count=1\"'")},
		{"goflags-shell-wrapper-inert-comment-newline-parent-stale", true, inlineSpan("env -S 'sh -c \"printf ignored # comment\nGOFLAGS=-run=TestDefaultEngineParsePathRustCapturesImplLifetimes go test ./internal/parser -count=1\"'")},
		{"goflags-shell-wrapper-exit-comment-newline-current", false, inlineSpan("env -S 'sh -c \"exit 0 # comment\nGOFLAGS=-run=TestDefaultEngineParsePathRustCapturesImplLifetimes go test ./internal/parser -count=1\"'")},
		{"goflags-shell-wrapper-comment-only-parent-stale", true, inlineSpan("env -S 'sh -c \"# setup comment\nGOFLAGS=-run=TestDefaultEngineParsePathRustCapturesImplLifetimes go test ./internal/parser -count=1\"'")},
		{"goflags-shell-wrapper-comment-only-child-current", false, inlineSpan("env -S 'sh -c \"# setup comment\nGOFLAGS=-run=TestDefaultEngineParsePathRustCapturesImplLifetimes go test ./internal/parser/rust -count=1\"'")},
		{"goflags-shell-wrapper-comment-only-unrelated-current", false, inlineSpan("env -S 'sh -c \"# setup comment\nGOFLAGS=-run=TestDefaultEngineParsePathRustCapturesImplLifetimes go test ./internal/query -count=1\"'")},
		{"goflags-shell-wrapper-terminating-preamble-current", false, inlineSpan(`GOFLAGS=-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$ env -S 'sh -c "exit 0; GOTOOLCHAIN=go1.26.6 go test ./internal/parser -count=1"'`)},
		{"goflags-shell-wrapper-exit-pipeline-parent-stale", true, inlineSpan(`env -S 'sh -c "exit 0 | GOFLAGS=-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$ go test ./internal/parser -count=1"'`)},
		{"goflags-shell-wrapper-exit-background-parent-stale", true, inlineSpan(`env -S 'sh -c "exit 0 & GOFLAGS=-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$ go test ./internal/parser -count=1"'`)},
		{"goflags-shell-wrapper-or-list-parent-stale", true, inlineSpan(`env -S 'sh -c "false || GOFLAGS=-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$ go test ./internal/parser -count=1"'`)},
		{"goflags-shell-wrapper-pipeline-parent-stale", true, inlineSpan(`env -S 'sh -c "printf ignored | GOFLAGS=-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$ go test ./internal/parser -count=1"'`)},
		{"goflags-shell-wrapper-background-parent-stale", true, inlineSpan(`env -S 'sh -c "sleep 0 & GOFLAGS=-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$ go test ./internal/parser -count=1"'`)},
		{"goflags-shell-wrapper-redirection-child-current", false, inlineSpan(`env -S 'sh -c "GOFLAGS=-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$ go test ./internal/parser/rust -count=1 2>&1"'`)},
		{"goflags-shell-wrapper-redirection-parent-stale", true, inlineSpan(`env -S 'sh -c "GOFLAGS=-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$ go test ./internal/parser -count=1 2>&1"'`)},
		{"goflags-shell-wrapper-quoted-operators-inert-current", false, inlineSpan(`env -S 'sh -c "printf \"GOFLAGS=-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$ go test ./internal/parser | ignored && ignored\""'`)},
		{"goflags-env-option-before-split-string-parent-stale", true, inlineSpan(`env -v -S 'GOFLAGS=-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$ go test ./internal/parser -count=1'`)},
		{"goflags-env-path-before-split-string-parent-stale", true, inlineSpan(`env -P /opt/homebrew/bin -S 'GOFLAGS=-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$ go test ./internal/parser -count=1'`)},
		{"goflags-shell-cd-env-split-string-parent-stale", true, inlineSpan(`cd go && /usr/bin/env -S 'GOFLAGS=-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$ go test ./internal/parser -count=1'`)},
		{"goflags-env-attached-split-string-parent-stale", true, inlineSpan(`GOFLAGS=-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$ env -S'go test ./internal/parser -count=1'`)},
		{"goflags-inside-env-attached-split-string-parent-stale", true, inlineSpan(`env -S'GOFLAGS=-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$ go test ./internal/parser -count=1'`)},
		{"goflags-env-split-string-utility-argument-parent-stale", true, inlineSpan(`GOFLAGS=-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$ /usr/bin/env -S 'GOTOOLCHAIN=go1.26.6 go test ./internal/parser -count=1 -args GOFLAGS=-run=TestDefaultEngineParsePathRuby'`)},
		{"goflags-env-split-string-utility-argument-nonmatching-current", false, inlineSpan(`GOFLAGS=-run=^TestDefaultEngineParsePathRuby$ env -S 'go test ./internal/parser -count=1 -args GOFLAGS=-run=TestDefaultEngineParsePathRustCapturesImplLifetimes'`)},
		{"goflags-env-split-string-ignore-environment-current", false, inlineSpan(`GOFLAGS=-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$ env -S '-i go test ./internal/parser -count=1'`)},
		{"goflags-env-split-string-dash-ignore-environment-current", false, inlineSpan(`GOFLAGS=-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$ env -S '- GOTOOLCHAIN=local go test ./internal/parser -count=1'`)},
		{"goflags-env-split-string-long-ignore-environment-current", false, inlineSpan(`GOFLAGS=-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$ env -S '--ignore-environment GOTOOLCHAIN=local go test ./internal/parser -count=1'`)},
		{"goflags-env-split-string-unset-current", false, inlineSpan(`GOFLAGS=-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$ env -S '-u GOFLAGS go test ./internal/parser -count=1'`)},
		{"goflags-env-split-string-nonmatching-current", false, inlineSpan(`GOFLAGS=-run=^TestDefaultEngineParsePathRuby$ env -S 'go test ./internal/parser -count=1'`)},
		{"goflags-inside-env-split-string-nonmatching-current", false, inlineSpan(`env -S 'GOFLAGS=-run=^TestDefaultEngineParsePathRuby$ go test ./internal/parser -count=1'`)},
		{"goflags-unset-clears-leading-current", false, inlineSpan(`GOFLAGS=-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$ env -u GOFLAGS go test ./internal/parser -count=1`)},
		{"goflags-ignore-environment-clears-leading-current", false, inlineSpan(`GOFLAGS=-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$ env -i go test ./internal/parser -count=1`)},
		{"goflags-dash-clears-leading-current", false, inlineSpan(`GOFLAGS=-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$ env - go test ./internal/parser -count=1`)},
		{"goflags-reassigned-after-unset-parent-stale", true, inlineSpan(`GOFLAGS=-run=^TestDefaultEngineParsePathRuby$ env -u GOFLAGS GOFLAGS=-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$ go test ./internal/parser -count=1`)},
		{"goflags-shell-cd-parent-stale", true, inlineSpan(`cd go && GOFLAGS=-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$ go test ./internal/parser -count=1`)},
		{"goflags-child-current", false, inlineSpan(`GOFLAGS=-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$ go test ./internal/parser/rust -count=1`)},
		{"goflags-mixed-current", false, inlineSpan(`GOFLAGS=-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$ go test ./internal/parser ./internal/parser/rust -count=1`)},
		{"goflags-unrelated-current", false, inlineSpan(`GOFLAGS=-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$ go test ./internal/query -count=1`)},
		{"goflags-without-selector-current", false, inlineSpan(`GOFLAGS=-count=1 go test ./internal/parser`)},
		{"goflags-nonmatching-selector-current", false, inlineSpan(`GOFLAGS=-run=^TestDefaultEngineParsePathRuby$ go test ./internal/parser -count=1`)},
		{"goflags-empty-current", false, inlineSpan(`GOFLAGS= go test ./internal/parser -count=1`)},
		{"goflags-cli-selector-overrides-current", false, inlineSpan(`GOFLAGS=-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$ go test ./internal/parser -run ^'TestDefaultEngineParsePathRuby$' -count=1`)},
		{"goflags-cli-selector-overrides-stale", true, inlineSpan(`GOFLAGS=-run=^TestDefaultEngineParsePathRuby$ go test ./internal/parser -run ^'TestDefaultEngineParsePathRustCapturesImplLifetimes$' -count=1`)},
		{"goflags-last-assignment-current", false, inlineSpan(`GOFLAGS=-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$ GOFLAGS=-run=^TestDefaultEngineParsePathRuby$ go test ./internal/parser -count=1`)},
		{"goflags-last-assignment-stale", true, inlineSpan(`GOFLAGS=-run=^TestDefaultEngineParsePathRuby$ GOFLAGS=-run=^TestDefaultEngineParsePathRustCapturesImplLifetimes$ go test ./internal/parser -count=1`)},
		{"goflags-dynamic-parent-stale", true, inlineSpan(`GOFLAGS="$GOFLAGS" go test ./internal/parser -count=1`)},
		{"goflags-dynamic-child-stale", true, inlineSpan(`GOFLAGS="$GOFLAGS" go test ./internal/parser/rust -count=1`)},
		{"goflags-dynamic-unrelated-current", false, inlineSpan(`GOFLAGS="$GOFLAGS" go test ./internal/query -count=1`)},
		{"goflags-split-value-parent-stale", true, inlineSpan(`GOFLAGS="-run TestDefaultEngineParsePathRustCapturesImplLifetimes" go test ./internal/parser -count=1`)},
		{"goflags-split-value-unrelated-current", false, inlineSpan(`GOFLAGS="-run TestDefaultEngineParsePathRustCapturesImplLifetimes" go test ./internal/query -count=1`)},
		{"shell-cd-child-dynamic-env-prefix-stale", true, inlineSpan(`cd go/internal/parser/rust && GOTOOLCHAIN="$TOOLCHAIN" go test . -run 'TestDefaultEngineParsePathRustCapturesImplLifetimes$' -count=1`)},
		{"shell-cd-child-command-env-prefix-stale", true, inlineSpan(`cd go/internal/parser/rust && GOCACHE="$(pwd)/cache" go test . -run 'TestDefaultEngineParsePathRustCapturesImplLifetimes$' -count=1`)},
		{"shell-cd-child-malformed-env-prefix-stale", true, inlineSpan(`cd go/internal/parser/rust && GOTOOLCHAIN="go1.26.6 go test . -run TestDefaultEngineParsePathRustCapturesImplLifetimes -count=1`)},
		{"shell-cd-unrelated-dynamic-env-prefix-current", false, inlineSpan(`cd go/internal/query && GOTOOLCHAIN="$TOOLCHAIN" go test . -run TestDefaultEngineParsePathRustCapturesImplLifetimes -count=1`)},
		{"shell-cd-unrelated-env-command-prefix-current", false, inlineSpan(`cd go/internal/query && env GOTOOLCHAIN=go1.26.6 go test . -run TestDefaultEngineParsePathRustCapturesImplLifetimes -count=1`)},
		{"shell-cd-unrelated-malformed-env-prefix-current", false, inlineSpan(`cd go/internal/query && GOTOOLCHAIN="go1.26.6 go test . -run TestDefaultEngineParsePathRustCapturesImplLifetimes -count=1`)},
		{"shell-dynamic-cd-parent-relative-stale", true, inlineSpan(`cd "$(git rev-parse --show-toplevel)/go/internal" && go test ./parser -run TestDefaultEngineParsePathRustCapturesImplLifetimes -count=1`)},
		{"shell-multiline-cd-parent-relative-stale", true, inlineSpan("cd go/internal\ngo test ./parser -run TestDefaultEngineParsePathRustCapturesImplLifetimes -count=1")},
		{"shell-multiline-cd-child-dot-current", false, inlineSpan("cd go/internal/parser/rust\ngo test . -run TestDefaultEngineParsePathRustCapturesImplLifetimes -count=1")},
		{"shell-multiline-cd-env-prefix-child-current", false, inlineSpan("cd go/internal/parser/rust\nGOTOOLCHAIN=go1.26.6 \\\nGOCACHE=/tmp/eshu-cache \\\ngo test . -run TestDefaultEngineParsePathRustCapturesImplLifetimes -count=1")},
		{"shell-multiline-later-cd-does-not-rebind-prefix", false, inlineSpan("cd go\ngo test -c -o /tmp/query.test ./internal/query\ncd internal/query && \\\n/tmp/query.test -test.run Cargo -test.count=1")},
		{"quoted-cd-data-does-not-change-directory", true, inlineSpan(`cd go/internal/parser && printf '%s\\n' 'cd go/internal/parser/rust' && go test . -run TestDefaultEngineParsePathRustCapturesImplLifetimes -count=1`)},
		{"slash-selector-stale-parent", true, inlineSpan(`go test ./internal/parser -run 'TestDefaultEngineParsePathCargoTomlEmitsDependencyEvidence/foo' -count=1`)},
		{"slash-selector-nonmatching-parent", false, inlineSpan(`go test ./internal/parser -run 'TestDefaultEngineParsePathCargoTomlEmitsDependencyEvidence[/]foo' -count=1`)},
		{"flag-operand-stale-parent", true, inlineSpan(`go test ./internal/parser -coverpkg ./internal/parser/rust -run Cargo -count=1`)},
		{"boolean-flag-current-mixed", false, inlineSpan(`go test ./internal/parser -cover -v ./internal/parser/rust -run Cargo -count=1`)},
		{"escaped-dollar-unquoted-current", false, inlineSpan(`go test ./internal/parser -run \$Cargo -count=1`)},
		{"escaped-dollar-double-quoted-current", false, inlineSpan(`go test ./internal/parser -run "\$Cargo" -count=1`)},
		{"double-quoted-escaped-slash-current", false, inlineSpan(`go test ./internal/parser -run "TestDefaultEngineParsePathCargoTomlEmitsDependencyEvidence\/foo" -count=1`)},
		{"double-quoted-escaped-bracket-current", false, inlineSpan(`go test ./internal/parser -run "TestDefaultEngineParsePathCargo\[" -count=1`)},
	}
	runMarkdownScanCases(t, cases)
}
