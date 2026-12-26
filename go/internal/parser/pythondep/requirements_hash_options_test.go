// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pythondep

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"testing"

	pymanifest "github.com/eshu-hq/eshu-sdk/parsercontract/manifest/python"
)

// TestParseRequirementsStripsTrailingPipHashOptions proves #12883:
// `pip-compile --generate-hashes` / `uv pip compile --generate-hashes` lines
// continue with dozens of `--hash=sha256:...` options via trailing backslashes.
// Those installer options must be stripped before marker/specifier parsing so
// pinned versions stay clean (e.g. `==51.0.1`) instead of bloating
// `requested_range` past PostgreSQL B-tree limits.
func TestParseRequirementsStripsTrailingPipHashOptions(t *testing.T) {
	t.Parallel()

	var cryptoLines []string
	cryptoLines = append(cryptoLines, "cryptography==51.0.1 \\")
	for i := range 70 {
		h := sha256.Sum256([]byte(fmt.Sprintf("wheel-%d", i)))
		suffix := " \\"
		if i == 69 {
			suffix = ""
		}
		cryptoLines = append(cryptoLines, fmt.Sprintf("    --hash=sha256:%s%s", hex.EncodeToString(h[:]), suffix))
	}

	content := strings.Join([]string{
		strings.Join(cryptoLines, "\n"),
		"pyyaml==6.0.2 ; python_version >= \"3.10\" \\",
		"    --hash=sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef \\",
		"    --hash=sha256:fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210",
		"requests==2.32.3 --hash sha256:deadbeef --no-binary=requests",
		"uvicorn[standard]==0.34.0 -C --build-option=--pure",
		"urllib3==2.2.3 ; platform_release == \"--hash=quoted-literal\"",
		"-e ./local-pkg --global-option=--foo",
		"my-pkg-with--double-dash==1.0.0",
	}, "\n")

	path := writeTempFile(t, "requirements.txt", content)
	payload, err := ParseRequirements(path)
	if err != nil {
		t.Fatalf("ParseRequirements() error = %v, want nil", err)
	}
	rows := variableRows(t, payload)
	byName := rowsByName(rows)

	if got, want := byName["cryptography"]["value"], "==51.0.1"; got != want {
		t.Fatalf("cryptography value = %#v, want %q", got, want)
	}
	if got, want := byName["pyyaml"]["value"], "==6.0.2"; got != want {
		t.Fatalf("pyyaml value = %#v, want %q", got, want)
	}
	if got, want := byName["pyyaml"]["marker"], `python_version >= "3.10"`; got != want {
		t.Fatalf("pyyaml marker = %#v, want %q", got, want)
	}
	if got, want := byName["requests"]["value"], "==2.32.3"; got != want {
		t.Fatalf("requests value = %#v, want %q", got, want)
	}
	if got, want := byName["uvicorn"]["value"], "==0.34.0"; got != want {
		t.Fatalf("uvicorn value = %#v, want %q", got, want)
	}
	if got, want := byName["urllib3"]["marker"], `platform_release == "--hash=quoted-literal"`; got != want {
		t.Fatalf("urllib3 quoted marker = %#v, want %q", got, want)
	}
	if got, want := byName["my-pkg-with--double-dash"]["value"], "==1.0.0"; got != want {
		t.Fatalf("my-pkg-with--double-dash value = %#v, want %q", got, want)
	}
	editable := findRowByConfigKind(rows, "editable_dependency")
	if editable == nil || editable["value"] != "./local-pkg" {
		t.Fatalf("editable row = %#v, want value ./local-pkg", editable)
	}
}

func TestStripTrailingPipOptionsEdgeCases(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		in   string
		want string
	}{
		{name: "hash equals", in: "click==8.5.1 --hash=sha256:abc", want: "click==8.5.1"},
		{name: "hash space", in: "click==8.5.1 --hash sha256:abc", want: "click==8.5.1"},
		{name: "hash at eol", in: "click==8.5.1 --hash", want: "click==8.5.1"},
		{name: "tab separator", in: "click==8.5.1\t--install-option=--foo", want: "click==8.5.1"},
		{name: "config settings", in: "click==8.5.1 --config-settings=k=v", want: "click==8.5.1"},
		{name: "only binary", in: "click==8.5.1 --only-binary=:all:", want: "click==8.5.1"},
		{name: "escaped quote in marker", in: `click==8.5.1 ; os_name == "a\" --hash=x" --hash=sha256:real`, want: `click==8.5.1 ; os_name == "a\" --hash=x"`},
		{name: "similar flag not pip option", in: "click==8.5.1 --hashish=1", want: "click==8.5.1 --hashish=1"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := pymanifest.StripTrailingPipOptions(tc.in); got != tc.want {
				t.Fatalf("StripTrailingPipOptions(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestSanitizePipRequirementSpecifierCoversSpaceBareAndShortC(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		in   string
		want string
	}{
		{name: "clean specifier", in: "==51.0.1", want: "==51.0.1"},
		{name: "collapsed hash equals", in: "==51.0.1--hash=sha256:abc", want: "==51.0.1"},
		{name: "collapsed hash value", in: "==51.0.1--hashsha256:abc", want: "==51.0.1"},
		{name: "space hash value", in: "==51.0.1 --hash sha256:abc", want: "==51.0.1"},
		{name: "bare hash", in: "==51.0.1 --hash", want: "==51.0.1"},
		{name: "space -C", in: "==0.34.0 -C --build-option=--pure", want: "==0.34.0"},
		{name: "collapsed -C--", in: "==0.34.0-C--build-option=--pure", want: "==0.34.0"},
		{name: "collapsed -C=", in: "==0.34.0-C=foo=bar", want: "==0.34.0"},
		{name: "bare trailing -C", in: "==0.34.0-C", want: "==0.34.0"},
		{name: "quoted literal preserved", in: `==2.2.3 ; platform_release == "--hash=quoted"`, want: `==2.2.3 ; platform_release == "--hash=quoted"`},
		{name: "quoted escaped then real", in: `==2.2.3 ; os_name == "a\"--hash=x"--hash=sha256:real`, want: `==2.2.3 ; os_name == "a\"--hash=x"`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := pymanifest.SanitizePipRequirementSpecifier(tc.in); got != tc.want {
				t.Fatalf("SanitizePipRequirementSpecifier(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}
