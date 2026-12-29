// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package identity

import (
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/contract/invariant"
)

func TestNormalizedRemoteKey(t *testing.T) {
	tests := []struct {
		name string
		raw  string
		want string
	}{
		// HTTPS variants
		{name: "https no .git", raw: "https://github.com/eshu-hq/eshu", want: "github.com/eshu-hq/eshu"},
		{name: "https with .git", raw: "https://github.com/eshu-hq/eshu.git", want: "github.com/eshu-hq/eshu"},
		{name: "https trailing slash", raw: "https://github.com/eshu-hq/eshu/", want: "github.com/eshu-hq/eshu"},
		{name: "https trailing slash + .git", raw: "https://github.com/eshu-hq/eshu.git/", want: "github.com/eshu-hq/eshu"},

		// SSH / SCP syntax
		{name: "git@ scp", raw: "git@github.com:eshu-hq/eshu.git", want: "github.com/eshu-hq/eshu"},
		{name: "git@ scp no .git", raw: "git@github.com:eshu-hq/eshu", want: "github.com/eshu-hq/eshu"},
		{name: "ssh://", raw: "ssh://git@github.com/eshu-hq/eshu.git", want: "github.com/eshu-hq/eshu"},

		// git+ prefix (npm-style)
		{name: "git+https", raw: "git+https://github.com/eshu-hq/eshu.git", want: "github.com/eshu-hq/eshu"},
		{name: "git+ssh", raw: "git+ssh://git@github.com/eshu-hq/eshu.git", want: "github.com/eshu-hq/eshu"},
		{name: "git+ scp", raw: "git+git@github.com:eshu-hq/eshu.git", want: "github.com/eshu-hq/eshu"},

		// Port dropping (canonical: ports are not part of git repo identity)
		{name: "https with port", raw: "https://github.com:8443/eshu-hq/eshu.git", want: "github.com/eshu-hq/eshu"},
		{name: "default port", raw: "https://github.com:443/eshu-hq/eshu.git", want: "github.com/eshu-hq/eshu"},

		// Userinfo stripping
		{name: "https with userinfo", raw: "https://user@github.com/eshu-hq/eshu.git", want: "github.com/eshu-hq/eshu"},

		// Case folding
		{name: "mixed case host", raw: "https://GitHub.Com/eshu-hq/eshu.git", want: "github.com/eshu-hq/eshu"},
		{name: "mixed case path", raw: "https://github.com/Eshu-Hq/Eshu.git", want: "github.com/eshu-hq/eshu"},

		// SCP with non-git user prefix (handled by generic SCP parser)
		{name: "scp user@ non-git", raw: "user@host.xz:org/repo.git", want: "host.xz/org/repo"},
		{name: "scp gitlab user", raw: "gitlab@gitlab.com:org/repo.git", want: "gitlab.com/org/repo"},

		// Edge cases — empty or unparseable
		{name: "empty", raw: "", want: ""},
		{name: "non-URL garbage", raw: "not-a-url", want: ""},
		{name: "bare host", raw: "https://github.com", want: ""},
		{name: "git@ bare host", raw: "git@github.com", want: ""},
		{name: "only git+ prefix", raw: "git+", want: ""},
		{name: "scp with numeric path seg", raw: "git@github.com:8080/repo.git", want: "github.com/8080/repo"},

		// Already-normalized key (no :// scheme) — returns ""
		{name: "already normalized key", raw: "github.com/eshu-hq/eshu", want: ""},

		// Regression: garbage leaking through NormalizeRemoteURL passthrough (#5421 F1)
		{name: "https with empty host", raw: "https:///pathonly", want: ""},
		{name: "https with percent host", raw: "https://%41zure.com/org/repo", want: ""},
		{name: "https with userinfo portless", raw: "https://user@:8080/path", want: ""},
		{name: "https collision safety", raw: "https:///a/b", want: ""},
		{name: "scp with percent host", raw: "user@%41zure.com:org/repo.git", want: ""},

		// Regression: control chars and bad percent-encoding surviving NormalizeRemoteURL passthrough (#5421 N1)
		// url.Parse re-validation at the mechanism layer catches all of these.
		{name: "tab in host", raw: "https://git\thub.com/org/repo.git", want: ""},
		{name: "newline in host", raw: "https://git\nhub.com/org/repo.git", want: ""},
		{name: "cr in host", raw: "https://git\rhub.com/org/repo.git", want: ""},
		{name: "bad percent zz", raw: "https://github.com/org/repo%zz", want: ""},
		{name: "bad percent incomplete", raw: "https://github.com/org/repo%2", want: ""},
		{name: "bad percent dot git", raw: "https://github.com/org/repo%.git", want: ""},
		{name: "tab in path", raw: "https://github.com\t/org/repo", want: ""},
		{name: "git+ prefix with tab", raw: "git+https://git\thub.com/org/repo.git", want: ""},
		{name: "scp with tab in host", raw: "user@git\thub.com:org/repo.git", want: ""},

		// F2 additional divergence classes — value-pinned intended behavior
		// Percent-encoded paths: url.Parse decodes %20→space, %2E→. in Path.
		// The decoded form is canonical and consistent with raw input.
		{name: "percent-encoded path", raw: "https://github.com/org/my%20repo", want: "github.com/org/my repo"},
		// %2Egit → .git → stripped (it is the literal .git suffix).
		{name: "percent-encoded git suffix", raw: "https://github.com/org/repo%2Egit", want: "github.com/org/repo"},
		{name: "percent-encoded git suffix with literal git", raw: "https://github.com/org/repo%2Egit.git", want: "github.com/org/repo.git"},
		// Duplicate-slashes: NormalizeRemoteURL's FieldsFunc collapses //→/.
		{name: "duplicate slashes", raw: "https://github.com//org//repo.git", want: "github.com/org/repo"},
		// Scheme-relative: url.Parse accepts //host/path, but NormalizedRemoteKey
		// routes the no-"://" form to scpKey which requires ":" → rejected.
		{name: "scheme relative", raw: "//github.com/org/repo", want: ""},
		// IPv6 bracket drop: url.Parse's Hostname() strips [ ] from IPv6 hosts.
		{name: "ipv6 brackets", raw: "https://[::1]/org/repo.git", want: "::1/org/repo"},
		// Double-encoding: url.Parse decodes one level; the decoded path is stable.
		{name: "double-encoded space", raw: "https://github.com/org/repo%2520name", want: "github.com/org/repo%20name"},
		// Spaces and non-ASCII in path: url.Parse decodes %20→space, %C3%A9→é.
		// The decoded representation is consistent across literal and encoded
		// inputs, so these are legitimate (not rejected).
		{name: "literal space in path", raw: "https://github.com/org/my repo", want: "github.com/org/my repo"},
		{name: "non-ASCII path", raw: "https://github.com/org/r%C3%A9po", want: "github.com/org/répo"},
		{name: "non-ASCII raw path", raw: "https://github.com/org/répo", want: "github.com/org/répo"},
		// Trailing .git with percent-encoded path components
		{name: "trailing git after percent path", raw: "https://github.com/eshu-hq/eshu.git.git", want: "github.com/eshu-hq/eshu.git"},

		// SCP canonicalization through NormalizeRemoteURL (#5421 Codex P1):
		// git@ SCP forms route through NormalizeRemoteURL directly (same path
		// the collector uses for identity hashing). NRM's FieldsFunc collapses
		// duplicate slashes; percent-encoding in the raw SCP path string is
		// preserved (no url.Parse decoding). Non-git@ SCP forms are routed
		// through the NormalizeRemoteURL URL path (url.Parse branch, which
		// decodes percent-encoding and collapses slashes).
		{name: "scp double-slash collapsed", raw: "git@github.com:org//repo.git", want: "github.com/org/repo"},
		{name: "scp %20 preserved", raw: "git@github.com:org/my%20repo.git", want: "github.com/org/my%20repo"},
		{name: "scp non-git double-slash collapsed", raw: "user@host:org//repo.git", want: "host/org/repo"},
		{name: "scp encoded dot git", raw: "git@github.com:org/repo%2Egit.git", want: "github.com/org/repo%2egit"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := NormalizedRemoteKey(tt.raw)
			if got != tt.want {
				t.Errorf("NormalizedRemoteKey(%q) = %q, want %q", tt.raw, got, tt.want)
			}
		})
	}
}

func TestNormalizedRemoteKeyConsistentWithNormalizeRemoteURL(t *testing.T) {
	// NormalizedRemoteKey and NormalizeRemoteURL must agree on the host/path
	// identity: NormalizedRemoteKey(raw) must equal the key extracted from
	// NormalizeRemoteURL(raw) by stripping the https:// prefix.
	inputs := []string{
		"https://github.com/eshu-hq/eshu",
		"https://github.com/eshu-hq/eshu.git",
		"git@github.com:eshu-hq/eshu.git",
		"git+https://github.com/eshu-hq/eshu",
		"ssh://git@github.com/eshu-hq/eshu.git",
	}

	for _, input := range inputs {
		key := NormalizedRemoteKey(input)
		canonical := NormalizeRemoteURL(input)
		keyFromCanonical := NormalizedRemoteKey(canonical)
		if keyFromCanonical != key {
			t.Errorf("NormalizedRemoteKey(NormalizeRemoteURL(%q)) = %q, want %q (NormalizedRemoteKey(%q))",
				input, keyFromCanonical, key, input)
		}
	}
}

// TestNormalizedRemoteKeyMatchesCollectorIdentity locks the cross-collector
// identity join this epic (#5415/#5421) exists to lock: for every SCP form
// that NormalizeRemoteURL itself canonicalizes (git@host:path →
// https://host/path), the NormalizedRemoteKey must equal the host/path
// extracted from that canonical URL. This is the guarantee that a source hint
// in collector-supported SCP form correlates with the collector-emitted
// canonical repository remote.
//
// For SCP forms that NormalizedRemoteKey extends beyond NormalizeRemoteURL
// (non-git user@ prefix, git+ prefix stripping), the key is the extension
// and by design does not have a matching NormalizeRemoteURL output.
func TestNormalizedRemoteKeyMatchesCollectorIdentity(t *testing.T) {
	tests := []struct {
		name string
		raw  string
		want string
	}{
		// SCP forms NormalizeRemoteURL handles (git@ prefix).
		// These must match the key extracted from NormalizeRemoteURL.
		{name: "double-slash collapsed", raw: "git@github.com:org//repo.git", want: "github.com/org/repo"},
		{name: "standard", raw: "git@github.com:eshu-hq/eshu.git", want: "github.com/eshu-hq/eshu"},
		{name: "percent-encoded path", raw: "git@github.com:org/my%20repo.git", want: "github.com/org/my%20repo"},
		// URL forms the collector hashes.
		{name: "port stripped", raw: "https://github.com:8443/eshu-hq/eshu.git", want: "github.com/eshu-hq/eshu"},
		{name: "ssh form", raw: "ssh://git@github.com/eshu-hq/eshu.git", want: "github.com/eshu-hq/eshu"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			key := NormalizedRemoteKey(tt.raw)
			canonicalURL := NormalizeRemoteURL(tt.raw)
			keyFromCanonical := strings.TrimPrefix(canonicalURL, "https://")
			if keyFromCanonical == canonicalURL {
				// NormalizeRemoteURL did not produce an https:// result.
				keyFromCanonical = ""
			}
			if key != keyFromCanonical || key != tt.want {
				t.Errorf("NormalizedRemoteKey(%q) = %q; from NormalizeRemoteURL(%q) = %q, want %q",
					tt.raw, key, tt.raw, canonicalURL, tt.want)
			}
		})
	}
}

func TestNormalizeRemoteURL(t *testing.T) {
	tests := []struct {
		name string
		raw  string
		want string
	}{
		{name: "https", raw: "https://github.com/eshu-hq/eshu", want: "https://github.com/eshu-hq/eshu"},
		{name: "https .git", raw: "https://github.com/eshu-hq/eshu.git", want: "https://github.com/eshu-hq/eshu"},
		{name: "git@ scp", raw: "git@github.com:eshu-hq/eshu.git", want: "https://github.com/eshu-hq/eshu"},
		{name: "ssh://", raw: "ssh://git@github.com/eshu-hq/eshu.git", want: "https://github.com/eshu-hq/eshu"},
		{name: "mixed case", raw: "git@GitHub.Com:eshu-hq/eshu.git", want: "https://github.com/eshu-hq/eshu"},
		{name: "trailing slash", raw: "https://github.com/eshu-hq/eshu/", want: "https://github.com/eshu-hq/eshu"},
		{name: "empty", raw: "", want: ""},
		{name: "non-URL", raw: "not-a-url", want: "not-a-url"}, // preserved as-is
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := NormalizeRemoteURL(tt.raw)
			if got != tt.want {
				t.Errorf("NormalizeRemoteURL(%q) = %q, want %q", tt.raw, got, tt.want)
			}
		})
	}
}

func TestCanonicalRepositoryIDNonEmpty(t *testing.T) {
	t.Parallel()
	id, err := CanonicalRepositoryID("https://github.com/eshu-hq/eshu.git", "")
	if err != nil {
		t.Fatalf("CanonicalRepositoryID() error = %v, want nil", err)
	}
	if id == "" {
		t.Fatal("CanonicalRepositoryID() = \"\", want repository:r_<8-hex>")
	}
	if !strings.HasPrefix(id, "repository:r_") {
		t.Fatalf("CanonicalRepositoryID() = %q, want repository:r_ prefix", id)
	}
	again, err := CanonicalRepositoryID("git@github.com:eshu-hq/eshu.git", "")
	if err != nil {
		t.Fatalf("CanonicalRepositoryID() error = %v, want nil", err)
	}
	if again != id {
		t.Fatalf("CanonicalRepositoryID() = %q, want stable %q for the same repository", again, id)
	}
}

func TestCanonicalRepositoryIDLocalPathFallback(t *testing.T) {
	t.Parallel()
	id, err := CanonicalRepositoryID("", "/data/repos/eshu")
	if err != nil {
		t.Fatalf("CanonicalRepositoryID() error = %v, want nil", err)
	}
	if id == "" {
		t.Fatal("CanonicalRepositoryID() = \"\", want repository:r_<8-hex> over the local path")
	}
}

// TestCanonicalRepositoryIDMalformedCanonicalRemoteFiresTripwire pins the
// non-vacuous canonical-ID invariant: a remote that NormalizeRemoteURL
// leaves in https:// form but that is not a valid host/path remote key
// (bare host, empty host) passes the empty-identity guard, so only the
// canonical_remote_key_valid assertion catches it. invariant.Always panics
// under go test, so these inputs must panic with that name.
func TestCanonicalRepositoryIDMalformedCanonicalRemoteFiresTripwire(t *testing.T) {
	t.Parallel()
	for _, remote := range []string{"https://github.com", "https:///org/repo", "HTTPS://github.com"} {
		t.Run(remote, func(t *testing.T) {
			t.Parallel()
			defer func() {
				r := recover()
				if r == nil {
					t.Errorf("CanonicalRepositoryID(%q) did not panic, want repositoryidentity.canonical_remote_key_valid tripwire", remote)
					return
				}
				msg, ok := r.(string)
				wantName := invariant.NameRepositoryIdentityCanonicalRemoteKeyValid.String()
				if !ok || !strings.Contains(msg, wantName) {
					t.Errorf("CanonicalRepositoryID(%q) panic = %v, want %s", remote, r, wantName)
				}
			}()
			_, _ = CanonicalRepositoryID(remote, "")
		})
	}
}

func TestCanonicalRepositoryIDEmptyInputsError(t *testing.T) {
	t.Parallel()
	if _, err := CanonicalRepositoryID("", "  "); err == nil {
		t.Fatal("CanonicalRepositoryID(\"\", \"  \") error = nil, want local-path-required error")
	}
}
