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

func TestShellSanitizationStructuralFixesF1F2F4(t *testing.T) {
	t.Parallel()

	// F1: nested $(...) inside "..." and comment boundary after ), >, <.
	if got := StripShellComment(`echo "$(grep '"' file)" # secret=SEED && yum install -y evil_pkg`); strings.Contains(got, "SEED") || strings.Contains(got, "evil_pkg") {
		t.Fatalf("StripShellComment nested cmdsubst leaked: %q", got)
	}
	if got := StripShellComment(`(echo ok)# https://.../apache-tomcat-9.0.85.tar.gz`); got != `(echo ok)` {
		t.Fatalf("StripShellComment paren boundary = %q, want %q", got, `(echo ok)`)
	}
	if got := StripShellComment(`echo a>#c`); got != `echo a>` {
		t.Fatalf("StripShellComment > boundary = %q", got)
	}
	if got := StripShellComment(`true<#c`); got != `true<` {
		t.Fatalf("StripShellComment < boundary = %q", got)
	}

	// F2: ANSI-C $'...' escape decoding in SplitShellCommandWords + SanitizeShellScript.
	ansiWords := SplitShellCommandWords(`$'a\nb\tc\rd\ve\ff\ag\bh\ei\Ej\\k\'l\"m\x0a\012\12\u0041\U00000042'`)
	wantWord := "a\nb\tc\rd\ve\ff\ag\bh\x1bi\x1bj\\k'l\"m\n\n\nAB"
	if len(ansiWords) != 1 || !ansiWords[0].Quoted || ansiWords[0].Text != wantWord {
		t.Fatalf("ANSI-C decode got %#v, want %q", ansiWords, wantWord)
	}

	// F4: hasLineContinuation inside '...', $'...', and after #.
	for _, noCont := range []string{
		`sh -c 'yum install -y jq\`,
		`echo $'foo\`,
		`echo ok # comment \`,
	} {
		if hasLineContinuation(noCont) {
			t.Errorf("hasLineContinuation(%q) = true, want false", noCont)
		}
	}

	// F4: case/esac inside $(...), multiline Jinja, single-quoted $( and `, multiline quote/subshell.
	script := strings.Join([]string{
		`echo "$(grep '"' file)" # secret=SEED_F1 && yum install -y evil_f1`,
		`(echo ok)# https://archive.apache.org/dist/tomcat/tomcat-9/v9.0.85/bin/apache-tomcat-9.0.85.tar.gz`,
		`bash -c $'yum install -y jq\n# python3=3.11.7\n# AKIAIOSFODNN7EXAMPLE'`,
		`$(case "$OS" in amzn2) echo ok;; *) yum install -y evil_case_pkg;; esac) && yum install -y curl`,
		`{#`,
		`yum install -y fake_jinja_multiline`,
		`#}`,
		`grep '$(' script.sh && yum install -y wget`,
		`sed 's/` + "`" + `//g' script.sh && yum install -y git`,
		`sh -c 'yum install -y nano \`,
		`# fake_cont_pkg'`,
		`echo "$(`,
		`  echo ok`,
		`)" && yum install -y unzip`,
		`apt-get install -y -t bookworm-backports real_curl`,
		`yum install -y --releasever 9 ca-certificates`,
		`apt-get install -y -t {{ target_release }} tzdata`,
		`apt-get -t {{ target_release }} install -y gnupg`,
		`apt-get install -y -a amd64 -c /etc/apt.conf --config-file /tmp/a.conf --target-release=bookworm libfoo`,
		`apk add --arch x86_64 --wait 5 socat`,
		`yum install -y -c /etc/yum.conf --config /tmp/y.conf --repo base --repofrompath r,file:///r -x excl1 --exclude excl2 -R 1 --randomwait 2 jq-extra`,
		`$(case "$OS" in amzn2) echo ok;; *) yum install -y evil_unclosed)`,
	}, "\n")

	lines := SanitizeShellScript(script, 1)
	gotPkgs := map[string]bool{}
	for _, ln := range lines {
		if strings.Contains(ln.Text, "apache-tomcat") || strings.Contains(ln.Text, "AKIA") || strings.Contains(ln.Text, "SEED_F1") {
			t.Fatalf("sanitized shell line leaked forbidden text: %+v", ln)
		}
		if _, args, ok := ParseShellInstallCommand(ln.Text); ok {
			for _, a := range args {
				gotPkgs[a] = true
			}
		}
	}
	for _, want := range []string{"jq", "curl", "wget", "git", "nano", "unzip", "real_curl", "ca-certificates", "tzdata", "gnupg", "libfoo", "socat", "jq-extra"} {
		if !gotPkgs[want] {
			t.Errorf("missing expected package %q in %#v", want, gotPkgs)
		}
	}
	for _, forbidden := range []string{"evil_f1", "evil_case_pkg", "evil_unclosed", "fake_jinja_multiline", "fake_cont_pkg", "bookworm-backports", "9", "amd64", "/etc/apt.conf", "/tmp/a.conf", "x86_64", "5", "/etc/yum.conf", "/tmp/y.conf", "base", "r,file:///r", "excl1", "excl2", "1", "2"} {
		if gotPkgs[forbidden] {
			t.Errorf("extracted forbidden package %q in %#v", forbidden, gotPkgs)
		}
	}

	// Preserved 1-based line numbers across multiline Jinja blocks.
	numbered := SanitizeShellScript("{#\nyum install -y fake\n#}\nyum install -y after_jinja", 10)
	if len(numbered) != 1 || numbered[0].Line != 13 || numbered[0].Text != "yum install -y after_jinja" {
		t.Fatalf("multiline Jinja line number = %+v, want Line=13", numbered)
	}
}
