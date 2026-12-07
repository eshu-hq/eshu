// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package shared

import (
	"strings"
	"testing"
)

func TestStripShellCommentHandlesANSICAndPlainSingleQuotes(t *testing.T) {
	t.Parallel()

	if got := StripShellComment(`echo $'it\'s ok' # secret=SEED`); strings.Contains(got, "SEED") {
		t.Fatalf("StripShellComment leaked ANSI-C trailing comment: %q", got)
	}
	if got := StripShellComment(`echo 'foo\' # secret=SEED`); strings.Contains(got, "SEED") {
		t.Fatalf("StripShellComment failed on non-escaping plain single quote: %q", got)
	}
	if got := StripShellComment(`echo $'\\' # secret=SEED`); strings.Contains(got, "SEED") {
		t.Fatalf("StripShellComment failed on escaped backslash in ANSI-C quote: %q", got)
	}
	if got := StripShellComment(`echo '#keep'`); got != `echo '#keep'` {
		t.Fatalf("StripShellComment stripped quoted #: %q", got)
	}
}

func TestStripTemplateExpressionsHandlesJinjaAndPlainSingleQuoteBackslash(t *testing.T) {
	t.Parallel()

	got := StripTemplateExpressions(`$(printf '%s' '\') wget`)
	if got != `{{}} wget` {
		t.Fatalf("StripTemplateExpressions(printf backslash) = %q, want %q", got, `{{}} wget`)
	}

	got = StripTemplateExpressions(`{{ printf '%s' '\' }} wget`)
	if got != `{{}} wget` {
		t.Fatalf("StripTemplateExpressions(mustache backslash) = %q, want %q", got, `{{}} wget`)
	}

	got = StripTemplateExpressions(`yum install -y jq {# don't leak SEED #} {% if x %}curl{% endif %}`)
	if strings.Contains(got, "SEED") || strings.Contains(got, "if x") || !strings.Contains(got, "jq") || !strings.Contains(got, "curl") {
		t.Fatalf("StripTemplateExpressions(jinja comment/tag) = %q", got)
	}
}

func TestStripShellRedirectsAndSanitizeShellScript(t *testing.T) {
	t.Parallel()

	if got := StripShellRedirects(`yum install -y pkg2 2>&1 >/dev/null`); strings.Contains(got, "2>&1") || strings.Contains(got, "/dev/null") || !strings.Contains(got, "pkg2") {
		t.Fatalf("StripShellRedirects() = %q", got)
	}

	script := strings.Join([]string{
		`# comment ending in \`,
		`yum install -y \`,
		`  curl=7.88.1 \`,
		`  jq`,
		`cat <<-'END'`,
		`	yum install -y fake_heredoc`,
		`	END`,
		`bash -c "apt-get install -y nano # AKIAIOSFODNN7EXAMPLE my_key=123"`,
	}, "\n")
	lines := SanitizeShellScript(script, 10)
	var tools []string
	var args []string
	for _, ln := range lines {
		if tool, a, ok := ParseShellInstallCommand(ln.Text); ok {
			tools = append(tools, tool)
			args = append(args, a...)
		}
	}
	if len(tools) != 2 || tools[0] != "yum" || tools[1] != "apt-get" {
		t.Fatalf("tools = %#v, args = %#v", tools, args)
	}
	if strings.Join(args, ",") != "curl=7.88.1,jq,nano" {
		t.Fatalf("args = %#v, want [curl=7.88.1 jq nano]", args)
	}
}
