// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationships

import (
	"encoding/json"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"
)

// sortedAnchors returns a deterministic copy for comparison.
func sortedAnchors(anchors []string) []string {
	out := append([]string(nil), anchors...)
	sort.Strings(out)
	return out
}

func TestCatalogPayloadAnchorsSingleTokenAlias(t *testing.T) {
	t.Parallel()

	got := CatalogPayloadAnchors([]CatalogEntry{
		{RepoID: "repo:payments", Aliases: []string{"payments-service"}},
	})
	// "payments-service" tokenizes to one token "payments-service" (the '-' is a
	// token char), so the only anchor is the whole alias lowercased.
	want := []string{"payments-service"}
	if !reflect.DeepEqual(sortedAnchors(got), sortedAnchors(want)) {
		t.Fatalf("anchors = %v, want %v", got, want)
	}
}

func TestCatalogPayloadAnchorsMultiTokenAliasUsesLongestToken(t *testing.T) {
	t.Parallel()

	// "team payments service" tokenizes to ["team","payments","service"]. It has no
	// slash, so nothing says which token is the name and the longest one stands in
	// as the likely rarest. A slash alias takes its last token instead, which the
	// owner-token regression pins.
	got := CatalogPayloadAnchors([]CatalogEntry{
		{RepoID: "repo:payments", Aliases: []string{"team payments service"}},
	})
	want := []string{"payments"}
	if !reflect.DeepEqual(sortedAnchors(got), sortedAnchors(want)) {
		t.Fatalf("anchors = %v, want %v", got, want)
	}
}

func TestCatalogPayloadAnchorsTerraformModuleProviderSuffix(t *testing.T) {
	t.Parallel()

	// A catalog alias like "terraform-modules-aws" is matched by the matcher via
	// the private-registry-provider lookup, where ONLY the "<provider>" path
	// segment ("aws") appears verbatim in the module source payload. The full
	// alias token never appears, so the anchor must include the captured suffix.
	got := CatalogPayloadAnchors([]CatalogEntry{
		{RepoID: "repo:tf-aws", Aliases: []string{"terraform-modules-aws"}},
	})
	want := []string{"terraform-modules-aws", "aws"}
	if !reflect.DeepEqual(sortedAnchors(got), sortedAnchors(want)) {
		t.Fatalf("anchors = %v, want %v", got, want)
	}
}

func TestCatalogPayloadAnchorsTerraformModuleSingularSuffix(t *testing.T) {
	t.Parallel()

	got := CatalogPayloadAnchors([]CatalogEntry{
		{RepoID: "repo:tf-gcp", Aliases: []string{"terraform-module-gcp"}},
	})
	want := []string{"terraform-module-gcp", "gcp"}
	if !reflect.DeepEqual(sortedAnchors(got), sortedAnchors(want)) {
		t.Fatalf("anchors = %v, want %v", got, want)
	}
}

func TestCatalogPayloadAnchorsLowercasesAndDedupes(t *testing.T) {
	t.Parallel()

	got := CatalogPayloadAnchors([]CatalogEntry{
		{RepoID: "repo:a", Aliases: []string{"Payments-Service"}},
		{RepoID: "repo:b", Aliases: []string{"payments-service"}},
	})
	want := []string{"payments-service"}
	if !reflect.DeepEqual(sortedAnchors(got), sortedAnchors(want)) {
		t.Fatalf("anchors = %v, want %v", got, want)
	}
}

func TestCatalogPayloadAnchorsSkipsEmptyAndWhitespace(t *testing.T) {
	t.Parallel()

	got := CatalogPayloadAnchors([]CatalogEntry{
		{RepoID: "repo:a", Aliases: []string{"", "   ", "!!!", "valid-repo"}},
	})
	want := []string{"valid-repo"}
	if !reflect.DeepEqual(sortedAnchors(got), sortedAnchors(want)) {
		t.Fatalf("anchors = %v, want %v", got, want)
	}
}

func TestCatalogPayloadAnchorsKeepsShortTokens(t *testing.T) {
	t.Parallel()

	// Correctness over selectivity: even a 2-char alias must yield an anchor, or
	// the predicate would under-select facts that legitimately match it.
	got := CatalogPayloadAnchors([]CatalogEntry{
		{RepoID: "repo:ab", Aliases: []string{"ab"}},
	})
	want := []string{"ab"}
	if !reflect.DeepEqual(sortedAnchors(got), sortedAnchors(want)) {
		t.Fatalf("anchors = %v, want %v", got, want)
	}
}

func TestCatalogPayloadAnchorsEmptyCatalog(t *testing.T) {
	t.Parallel()

	if got := CatalogPayloadAnchors(nil); got != nil {
		t.Fatalf("anchors = %v, want nil", got)
	}
}

// TestCatalogPayloadAnchorsSupersetOfMatcherTokens proves the superset invariant
// directly: for every alias, some derived anchor must be a substring of one of the
// tokens the matcher reads from that alias. If an alias matched a candidate, all
// its tokens are substrings of that candidate, so that anchor keeps the fact
// selected. Which token it is only decides how many other facts come along.
func TestCatalogPayloadAnchorsSupersetOfMatcherTokens(t *testing.T) {
	t.Parallel()

	aliases := []string{
		"payments-service",
		"team payments service",
		"terraform-modules-aws",
		"infra.config.yaml",
		"orders_api",
		"acme-corporation/svc-api",
		"github.com/acme-corporation/svc-api.git",
	}
	for _, alias := range aliases {
		entry := CatalogEntry{RepoID: "repo:x", Aliases: []string{alias}}
		anchors := CatalogPayloadAnchors([]CatalogEntry{entry})
		tokens := catalogMatchTokens(alias)
		if len(tokens) == 0 {
			t.Fatalf("alias %q has no tokens, so this case proves nothing", alias)
		}
		covered := false
		for _, anchor := range anchors {
			for _, token := range tokens {
				if containsToken(token, anchor) {
					covered = true
				}
			}
		}
		if !covered {
			t.Fatalf("alias %q: no anchor in %v is a substring of a token in %v", alias, anchors, tokens)
		}
	}
}

func containsToken(haystack, needle string) bool {
	return len(needle) > 0 && len(haystack) >= len(needle) &&
		(haystack == needle || stringContains(haystack, needle))
}

func stringContains(haystack, needle string) bool {
	for i := 0; i+len(needle) <= len(haystack); i++ {
		if haystack[i:i+len(needle)] == needle {
			return true
		}
	}
	return false
}

// TestCatalogRepoIDValuesReturnsFullRepoIDValues proves the function that drives
// the $2 arm of the deferred-pass self-exclusion SQL predicate (issue #3659). It
// returns each entry's FULL lowercase repo_id value (Aliases[0]), de-duplicated
// and stable-sorted. Full values (not the longest token) are used because
// cross-repo references name a repo by its full URL/path.
func TestCatalogRepoIDValuesReturnsFullRepoIDValues(t *testing.T) {
	t.Parallel()

	catalog := []CatalogEntry{
		// repo_id is Aliases[0]; name is Aliases[1]
		{RepoID: "github.com/org/payments", Aliases: []string{"github.com/org/payments", "payments-service"}},
		{RepoID: "github.com/org/infra", Aliases: []string{"github.com/org/infra", "infra-repo"}},
		// repo with no secondary alias — only repo_id in aliases
		{RepoID: "repo-only", Aliases: []string{"repo-only"}},
	}

	values := CatalogRepoIDValues(catalog)
	if len(values) == 0 {
		t.Fatal("CatalogRepoIDValues is empty, want full repo_id values")
	}

	wantValues := map[string]bool{
		"github.com/org/payments": true,
		"github.com/org/infra":    true,
		"repo-only":               true,
	}
	for _, v := range values {
		if !wantValues[v] {
			t.Errorf("unexpected repo_id value %q", v)
		}
		delete(wantValues, v)
	}
	if len(wantValues) > 0 {
		t.Errorf("missing repo_id values: %v", wantValues)
	}

	for i := 1; i < len(values); i++ {
		if values[i] <= values[i-1] {
			t.Errorf("values not sorted/de-duped at index %d: %v", i, values)
			break
		}
	}
}

// TestCatalogRepoIDValuesEmptyCatalog returns nil for an empty catalog.
func TestCatalogRepoIDValuesEmptyCatalog(t *testing.T) {
	t.Parallel()

	if values := CatalogRepoIDValues(nil); values != nil {
		t.Fatalf("CatalogRepoIDValues(nil) = %v; want nil", values)
	}
}

// TestCatalogRepoIDValuesExcludesNonRepoIDAliases proves the name/slug aliases
// (Aliases[1:]) do NOT appear in the returned values. Those feed the $1 arm via
// CatalogPayloadAnchors; conflating them would blur the two predicate arms.
func TestCatalogRepoIDValuesExcludesNonRepoIDAliases(t *testing.T) {
	t.Parallel()

	catalog := []CatalogEntry{
		{RepoID: "my-repo-id", Aliases: []string{"my-repo-id", "display-name", "the-slug"}},
	}
	values := CatalogRepoIDValues(catalog)

	for _, v := range values {
		if v == "display-name" || v == "the-slug" {
			t.Errorf("CatalogRepoIDValues contains non-repo_id alias %q", v)
		}
	}
	if len(values) != 1 || values[0] != "my-repo-id" {
		t.Errorf("CatalogRepoIDValues = %v, want [my-repo-id]", values)
	}
}

func TestCatalogReferenceKeyUsesMatcherTokens(t *testing.T) {
	t.Parallel()

	got := CatalogReferenceKey("https://github.com/acme/app-config.git")
	want := "https|github.com|acme|app-config"
	if got != want {
		t.Fatalf("CatalogReferenceKey() = %q, want %q", got, want)
	}
}

func TestCatalogReferenceTokenStreamKeepsBoundaries(t *testing.T) {
	t.Parallel()

	stream := CatalogReferenceTokenStream("uses: github.com/acme/app-config/.github/workflows/deploy.yaml@main")
	if !strings.Contains(stream, "|github.com|acme|app-config|") {
		t.Fatalf("token stream %q missing target repo key", stream)
	}
	if strings.Contains(stream, "|github.com|acme|app|") {
		t.Fatalf("token stream %q must not make prefix repo github.com/acme/app look present", stream)
	}
}

func TestCatalogReferenceTokensFromJSONHandlesNewlinesOversizedAndTypes(t *testing.T) {
	t.Parallel()

	if got, err := CatalogReferenceTokensFromJSON(nil); err != nil || got == nil || len(got) != 0 {
		t.Fatalf("CatalogReferenceTokensFromJSON(nil) = (%#v, %v), want empty non-nil slice", got, err)
	}

	type customMeta struct {
		ServiceName string    `json:"service_name"`
		Observed    time.Time `json:"observed_at"`
	}
	oversizedHex := strings.Repeat("ab", 2048) // 4096 bytes > MaxCatalogReferenceTokenBytes (256)
	payload := map[string]any{
		"repo_id":       "repository:r_01234567",
		"relative_path": "infra/main.tf",
		"content":       "repos:\nlibrary-python-lambda\n\tpayments-cutover-svc.git\nmodule \"x\" { source = \"registry.example.invalid/ns/mod/aws\" }\nblob=" + oversizedHex + " neighbor-svc",
		"raw_json":      json.RawMessage(`{"embedded_repo":"raw-message-svc"}`),
		"meta":          customMeta{ServiceName: "typed-struct-svc", Observed: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)},
		"parsed_file_data": map[string]any{
			"targets": []string{"github.com/example-org/checkout-api.yaml"},
			"nested":  []map[string]any{{"id": 12345}},
		},
	}

	encoded, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	tokens, err := CatalogReferenceTokensFromJSON(encoded)
	if err != nil {
		t.Fatalf("CatalogReferenceTokensFromJSON: %v", err)
	}
	set := make(map[string]struct{}, len(tokens))
	for i, tok := range tokens {
		if len(tok) > MaxCatalogReferenceTokenBytes {
			t.Fatalf("token len %d exceeds MaxCatalogReferenceTokenBytes (%d)", len(tok), MaxCatalogReferenceTokenBytes)
		}
		set[tok] = struct{}{}
		if i > 0 && tokens[i] <= tokens[i-1] {
			t.Fatalf("tokens not strictly sorted/deduplicated at %d: %v", i, tokens)
		}
	}

	for _, want := range []string{
		"r_01234567",
		"library-python-lambda",
		"payments-cutover-svc",
		"aws",
		"checkout-api",
		"12345",
		"neighbor-svc",
		"raw-message-svc",
		"typed-struct-svc",
		"service_name",
	} {
		if _, ok := set[want]; !ok {
			t.Errorf("CatalogReferenceTokensFromJSON missing %q in %v", want, tokens)
		}
	}
	for _, forbidden := range []string{"nlibrary-python-lambda", "tpayments-cutover-svc", "library", oversizedHex} {
		if _, ok := set[forbidden]; ok {
			t.Errorf("CatalogReferenceTokensFromJSON unexpectedly emitted %q", forbidden)
		}
	}

	// Prove every alias that matches the payload has at least one anchor in CatalogReferenceTokensFromJSON.
	for _, entry := range []CatalogEntry{
		{RepoID: "repository:r_01234567", Aliases: []string{"repository:r_01234567"}},
		{RepoID: "repository:r_lpl", Aliases: []string{"library-python-lambda"}},
		{RepoID: "repository:r_chk", Aliases: []string{"example-org/checkout-api"}},
		{RepoID: "repository:r_mod", Aliases: []string{"terraform-modules-aws"}},
		{RepoID: "repository:r_pay", RemoteURL: "https://github.com/example-org/payments-cutover-svc.git"},
	} {
		matched := false
		for _, anchor := range CatalogPayloadAnchors([]CatalogEntry{entry}) {
			if _, ok := set[anchor]; ok {
				matched = true
				break
			}
		}
		if !matched {
			t.Errorf("CatalogPayloadAnchors(%+v) had no token overlap with CatalogReferenceTokensFromJSON %v", entry, tokens)
		}
	}
}
