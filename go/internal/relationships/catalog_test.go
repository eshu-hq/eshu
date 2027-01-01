// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationships

import (
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu-sdk/factschema"

	repositoryidentity "github.com/eshu-hq/eshu/go/internal/contract/repo/identity"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/testutil/recorded"
)

func TestRepositoryCatalogEntryDerivesRepoIDAndAliases(t *testing.T) {
	t.Parallel()

	entry, ok := RepositoryCatalogEntry(map[string]any{
		"repo_id":   "repo-payments",
		"name":      "payments-service",
		"repo_slug": "acme/payments-service",
	})
	if !ok {
		t.Fatal("RepositoryCatalogEntry returned ok=false for a valid payload")
	}
	if entry.RepoID != "repo-payments" {
		t.Errorf("RepoID = %q, want repo-payments", entry.RepoID)
	}
	// Aliases include RepoID itself first, then name and repo_slug in that
	// order, matching the existing Postgres catalog derivation exactly.
	want := []string{"repo-payments", "payments-service", "acme/payments-service"}
	if !reflect.DeepEqual(entry.Aliases, want) {
		t.Errorf("Aliases = %v, want %v", entry.Aliases, want)
	}
}

func TestRepositoryCatalogEntryFallsBackToGraphIDAndRepoName(t *testing.T) {
	t.Parallel()

	entry, ok := RepositoryCatalogEntry(map[string]any{
		"graph_id":  "repo-fallback",
		"repo_name": "fallback-service",
	})
	if !ok {
		t.Fatal("RepositoryCatalogEntry returned ok=false")
	}
	if entry.RepoID != "repo-fallback" {
		t.Errorf("RepoID = %q, want repo-fallback", entry.RepoID)
	}
	want := []string{"repo-fallback", "fallback-service"}
	if !reflect.DeepEqual(entry.Aliases, want) {
		t.Errorf("Aliases = %v, want %v", entry.Aliases, want)
	}
}

func TestRepositoryCatalogEntryDedupesRepoIDEqualToAlias(t *testing.T) {
	t.Parallel()

	entry, ok := RepositoryCatalogEntry(map[string]any{
		"repo_id": "same-value",
		"name":    "same-value",
	})
	if !ok {
		t.Fatal("RepositoryCatalogEntry returned ok=false")
	}
	if len(entry.Aliases) != 1 || entry.Aliases[0] != "same-value" {
		t.Errorf("Aliases = %v, want [same-value] (deduped against RepoID)", entry.Aliases)
	}
}

func TestRepositoryCatalogEntryRejectsBlankRepoID(t *testing.T) {
	t.Parallel()

	if _, ok := RepositoryCatalogEntry(map[string]any{"unrelated": "value"}); ok {
		t.Fatal("RepositoryCatalogEntry returned ok=true for a payload with no repo_id/graph_id/name")
	}
}

func TestRepositoryCatalogPayloadKeysIsOrderedAndDefensive(t *testing.T) {
	t.Parallel()

	want := []string{"repo_id", "graph_id", "name", "repo_name", "repo_slug", "remote_url"}
	got := RepositoryCatalogPayloadKeys()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("RepositoryCatalogPayloadKeys() = %v, want %v", got, want)
	}
	got[0] = "mutated"
	if again := RepositoryCatalogPayloadKeys(); again[0] != "repo_id" {
		t.Fatalf("RepositoryCatalogPayloadKeys() aliases package state: first key = %q", again[0])
	}
}

// TestRepositoryCatalogEntryReadsExactlyTheDeclaredKeys parses catalog.go and
// requires every key literal RepositoryCatalogEntry hands to
// catalogPayloadString to be a declared payload key, and every declared key to
// be read. The backfill loader projects only the declared keys in SQL, so a
// seventh read that is not declared would silently see an empty value there.
func TestRepositoryCatalogEntryReadsExactlyTheDeclaredKeys(t *testing.T) {
	t.Parallel()

	file, err := parser.ParseFile(token.NewFileSet(), "../contract/relationship/catalog.go", nil, 0)
	if err != nil {
		t.Fatalf("parse ../contract/relationship/catalog.go: %v", err)
	}
	read := map[string]struct{}{}
	ast.Inspect(file, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		ident, ok := call.Fun.(*ast.Ident)
		if !ok || ident.Name != "catalogPayloadString" {
			return true
		}
		for _, arg := range call.Args[1:] {
			lit, ok := arg.(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				t.Errorf("catalogPayloadString key at %v is not a string literal", arg.Pos())
				continue
			}
			key, err := strconv.Unquote(lit.Value)
			if err != nil {
				t.Fatalf("unquote %s: %v", lit.Value, err)
			}
			read[key] = struct{}{}
		}
		return true
	})
	got := make([]string, 0, len(read))
	for key := range read {
		got = append(got, key)
	}
	sort.Strings(got)
	want := RepositoryCatalogPayloadKeys()
	sort.Strings(want)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("keys read by RepositoryCatalogEntry = %v, declared keys = %v", got, want)
	}
}

// TestRepositoryCatalogEntryIgnoresUndeclaredKeys pins the projection
// contract: the entry derives from the declared keys only, so the in-memory
// derivation and a SQL projection of those keys agree on every payload.
func TestRepositoryCatalogEntryIgnoresUndeclaredKeys(t *testing.T) {
	t.Parallel()

	declared := map[string]any{"repo_id": "repo-a", "name": "a", "remote_url": "https://github.com/acme/a.git"}
	wide := map[string]any{"imports_map": map[string]any{"x": "y"}, "path": "/tmp/a", "alias": "ignored"}
	for key, value := range declared {
		wide[key] = value
	}
	wantEntry, wantOK := RepositoryCatalogEntry(declared)
	gotEntry, gotOK := RepositoryCatalogEntry(wide)
	if gotOK != wantOK || !reflect.DeepEqual(gotEntry, wantEntry) {
		t.Fatalf("entry with undeclared keys = %#v/%t, want %#v/%t", gotEntry, gotOK, wantEntry, wantOK)
	}
	if _, ok := RepositoryCatalogEntry(map[string]any{"alias": "only-undeclared", "path": "/x"}); ok {
		t.Fatal("RepositoryCatalogEntry accepted a payload with no declared key")
	}
}

func TestMatchesEntryRequiresAliasBoundary(t *testing.T) {
	t.Parallel()

	entry := CatalogEntry{
		RepoID:  "repo-payments",
		Aliases: []string{"payments", "payments-api"},
	}

	tests := []struct {
		name      string
		candidate string
		want      string
	}{
		{
			name:      "exact alias",
			candidate: "payments",
			want:      "payments",
		},
		{
			name:      "case insensitive exact alias",
			candidate: "PAYMENTS",
			want:      "payments",
		},
		{
			name:      "url path segment",
			candidate: "https://github.com/acme/payments.git",
			want:      "payments",
		},
		{
			name:      "image path segment before tag delimiter",
			candidate: "ghcr.io/acme/payments:2026.06.13",
			want:      "payments",
		},
		{
			name:      "longer true alias wins",
			candidate: "payments-api",
			want:      "payments-api",
		},
		{
			name:      "hyphenated prefix is not a boundary",
			candidate: "company-payments",
			want:      "",
		},
		{
			name:      "hyphenated longer prefix is not a boundary",
			candidate: "company-payments-api",
			want:      "",
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if got := matchesEntry(tt.candidate, entry); got != tt.want {
				t.Fatalf("matchesEntry(%q) = %q, want %q", tt.candidate, got, tt.want)
			}
		})
	}
}

// matchesEntry checks if a candidate string matches any alias of a catalog entry.
// Returns the matched alias or empty string.
func matchesEntry(candidate string, entry CatalogEntry) string {
	matcher := newCatalogMatcher([]CatalogEntry{entry})
	matches := matcher.match(candidate, "")
	if len(matches) == 0 {
		return ""
	}
	return matches[0].alias
}

func TestMatchesEntryPreservesPrivateTerraformRegistryAlias(t *testing.T) {
	t.Parallel()

	entry := CatalogEntry{
		RepoID:  "repo-terraform-modules-aws",
		Aliases: []string{"terraform-modules-aws"},
	}

	got := matchesEntry("registry.example.com/platform/ecs-application/aws", entry)
	if got != "terraform-modules-aws" {
		t.Fatalf("matchesEntry() = %q, want terraform-modules-aws", got)
	}
}

func BenchmarkMatchCatalogLargeCatalog(b *testing.B) {
	catalog := make([]CatalogEntry, 0, 10000)
	for i := 0; i < 9999; i++ {
		catalog = append(catalog, CatalogEntry{
			RepoID: fmt.Sprintf("repo-service-%05d", i),
			Aliases: []string{
				fmt.Sprintf("service-%05d", i),
				fmt.Sprintf("github.com/acme/service-%05d", i),
			},
		})
	}
	catalog = append(catalog, CatalogEntry{
		RepoID:  "repo-payments-api",
		Aliases: []string{"payments-api", "github.com/acme/payments-api"},
	})
	candidates := []string{
		"ghcr.io/acme/service-00017:2026.06.13",
		"git::https://github.com/acme/service-01234.git//deploy?ref=main",
		"https://github.com/acme/payments-api.git",
		"company-payments-api",
		"registry.example.com/platform/ecs-application/aws",
		"unrelated-service",
		"quay.io/acme/service-09876:latest",
		"charts/service-04567",
	}
	matcher := newCatalogMatcher(catalog)

	b.ReportAllocs()
	for b.Loop() {
		seen := make(map[evidenceKey]struct{}, len(candidates))
		for _, candidate := range candidates {
			_ = matchCatalog(
				"repo-source",
				candidate,
				"main.tf",
				EvidenceKindTerraformModuleSource,
				RelUsesModule,
				0.98,
				"benchmark",
				"benchmark",
				matcher,
				seen,
				nil,
			)
		}
	}
}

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

// TestUnconditionalPayloadMarkersSelectContentNotKeyNames is the marker contract.
// Every parsed file carries the argocd_applications and argocd_applicationsets keys,
// mostly null, so a marker that names the key selects every file fact in the fleet.
// A row is selected for what the key holds.
func TestUnconditionalPayloadMarkersSelectContentNotKeyNames(t *testing.T) {
	t.Parallel()

	application := []any{map[string]any{"name": "svc", "source_repo": "https://github.com/acme/svc"}}
	applicationSet := []any{map[string]any{"name": "svc", "generator_source_repos": "https://github.com/acme/cfg"}}
	bucket := func(key string, value any) map[string]any {
		return map[string]any{"repo_id": "repository:r_1", "relative_path": "a.yaml", "parsed_file_data": map[string]any{key: value}}
	}
	content := func(body string) map[string]any {
		return map[string]any{"repo_id": "repository:r_1", "relative_path": "a.yaml", "content": body}
	}

	cases := []struct {
		name    string
		payload map[string]any
		want    bool
	}{
		{"applications holds a row", bucket("argocd_applications", application), true},
		{"applicationsets holds a row", bucket("argocd_applicationsets", applicationSet), true},
		{"flux bucket holds a row", bucket("flux_git_repositories", []any{map[string]any{"name": "s", "url": "https://github.com/acme/my%2Dapp"}}), true},
		{"raw Application kind", content("kind: Application\nmetadata:\n  name: svc\n"), true},
		{"raw ApplicationSet kind", content("kind: ApplicationSet\nmetadata:\n  name: svc\n"), true},
		{"argocd artifact type", map[string]any{"relative_path": "a.yaml", "artifact_type": "argocd", "content": "x"}, true},

		{"applications null", bucket("argocd_applications", nil), false},
		{"applicationsets null", bucket("argocd_applicationsets", nil), false},
		{"applications empty array", bucket("argocd_applications", []any{}), false},
		{"applicationsets empty array", bucket("argocd_applicationsets", []any{}), false},
		{"applications empty object", bucket("argocd_applications", map[string]any{}), false},
		{"applicationsets empty object", bucket("argocd_applicationsets", map[string]any{}), false},
		{"applications empty string", bucket("argocd_applications", ""), false},
		{"applicationsets whitespace string", bucket("argocd_applicationsets", "   "), false},
		{"flux bucket null", bucket("flux_git_repositories", nil), false},
		{"flux bucket empty array", bucket("flux_git_repositories", []any{}), false},
		{"flux bucket empty object", bucket("flux_git_repositories", map[string]any{}), false},
		{"flux key name in prose", content("see flux_git_repositories"), false},
		{"key name in prose", content("see argocd_applications and argocd_applicationsets"), false},
		{"key name in a value", bucket("source", `"argocd_applications": [{"name": "x"}]`), false},
		{"key name in a path", map[string]any{"relative_path": "argocd_applications.yaml", "content": "x"}, false},
		{"other artifact type", map[string]any{"relative_path": "a.tf", "artifact_type": "terraform", "content": "x"}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			envelope := facts.Envelope{ScopeID: "repo:one", Payload: tc.payload}
			if got := payloadMatchesAnchorsSim(t, envelope, UnconditionalPayloadMarkers()); got != tc.want {
				t.Fatalf("selected = %t, want %t for %#v", got, tc.want, tc.payload)
			}
			if tc.want {
				return
			}
			parsed, _ := tc.payload["parsed_file_data"].(map[string]any)
			applications, _ := factschema.DecodeParsedFileDataArgoCDApplications(parsed)
			appSets, _ := factschema.DecodeParsedFileDataArgoCDApplicationSets(parsed)
			gitRepositories, _ := factschema.DecodeParsedFileDataFluxGitRepositories(parsed)
			if len(applications)+len(appSets)+len(gitRepositories) != 0 {
				t.Fatalf("dropped a row the reader can use: %d applications, %d applicationsets, %d git repositories",
					len(applications), len(appSets), len(gitRepositories))
			}
		})
	}
}

// TestUnconditionalPayloadMarkersReturnsACopy holds the claim callers rely on when
// they append to the result: nothing they do to it reaches the shared list.
func TestUnconditionalPayloadMarkersReturnsACopy(t *testing.T) {
	t.Parallel()

	first := UnconditionalPayloadMarkers()
	want := first[0]
	first[0] = "overwritten"
	if got := UnconditionalPayloadMarkers()[0]; got != want {
		t.Fatalf("marker = %q, want %q: a caller's write reached the shared list", got, want)
	}
}

// TestUnconditionalPayloadMarkersFollowParserOutput holds the bucket markers to what the
// parser writes, so the "[{" spelling cannot drift from the real output. A manifest
// fills a bucket and is selected; any other YAML leaves the buckets empty and is not.
func TestUnconditionalPayloadMarkersFollowParserOutput(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name        string
		fixtureFile string
		yaml        string
		want        bool
	}{
		{"application", "catalog_anchor_application.fixture.json", "apiVersion: argoproj.io/v1alpha1\nkind: Application\nmetadata:\n  name: svc\n" +
			"spec:\n  source:\n    repoURL: https://github.com/acme/svc.git\n    path: deploy\n", true},
		{"applicationset", "catalog_anchor_applicationset.fixture.json", "apiVersion: argoproj.io/v1alpha1\nkind: ApplicationSet\nmetadata:\n  name: svc\n" +
			"spec:\n  generators:\n    - git:\n        repoURL: https://github.com/acme/cfg.git\n", true},
		{"flux gitrepository", "catalog_anchor_flux_gitrepository.fixture.json", "apiVersion: source.toolkit.fluxcd.io/v1\nkind: GitRepository\nmetadata:\n  name: svc\n" +
			"  namespace: flux-system\nspec:\n  url: https://github.com/acme/my%2Dapp\n  ref:\n    branch: main\n", true},
		{"other yaml", "catalog_anchor_other_yaml.fixture.json", "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: svc\n", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			parsed := recorded.LoadFile(
				t,
				filepath.Join("testdata", "recorded", tc.fixtureFile),
				[]byte(tc.yaml),
			).Payload
			// Raw source text can hold "kind: Application" too. This test is about
			// the buckets, so only they may decide.
			delete(parsed, "source")
			envelope := facts.Envelope{ScopeID: "repo:one", Payload: map[string]any{"parsed_file_data": parsed}}
			if got := payloadMatchesAnchorsSim(t, envelope, UnconditionalPayloadMarkers()); got != tc.want {
				t.Fatalf("selected = %t, want %t for parser output %#v", got, tc.want, parsed)
			}
		})
	}
}

// TestCatalogPayloadAnchorsCanonicalRepoIDIsDiscriminating is the QA OOM
// regression. A canonical repo id tokenizes to [repository, r_<8-hex>], both 10
// characters, and every content and file payload stores it under "repo_id". The
// id must anchor on its r_ token, or the LIKE ANY predicate matches the fleet.
func TestCatalogPayloadAnchorsCanonicalRepoIDIsDiscriminating(t *testing.T) {
	t.Parallel()

	repoID, err := repositoryidentity.CanonicalRepositoryID("https://github.com/acme/payments", "")
	if err != nil {
		t.Fatalf("CanonicalRepositoryID: %v", err)
	}
	if len(strings.TrimPrefix(repoID, "repository:")) != len("r_9a7e0001") {
		t.Fatalf("canonical repo id %q no longer has the 10-character form this regression pins", repoID)
	}

	got := CatalogPayloadAnchors([]CatalogEntry{{RepoID: repoID, Aliases: []string{repoID}}})
	want := []string{strings.TrimPrefix(repoID, "repository:")}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("anchors = %v, want %v", got, want)
	}
}

// TestCatalogPayloadAnchorsSlugAnchorsOnRepositoryToken is the owner-token
// regression. A slug's owner is shared by most of a fleet and sits in every clone
// path a file row stores, so a slug anchored on its owner selects most of the file
// rows however long the token is. The real catalog derivation is what feeds the
// load, so that is what this runs.
func TestCatalogPayloadAnchorsSlugAnchorsOnRepositoryToken(t *testing.T) {
	t.Parallel()

	entry, ok := RepositoryCatalogEntry(map[string]any{
		"repo_id":   "repository:r_9a7e0001",
		"name":      "svc-api",
		"repo_slug": "acme-corporation/svc-api",
	})
	if !ok {
		t.Fatal("RepositoryCatalogEntry returned ok=false")
	}
	got := CatalogPayloadAnchors([]CatalogEntry{entry})
	want := []string{"r_9a7e0001", "svc-api"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("anchors = %v, want %v", got, want)
	}
}

// TestCatalogPayloadAnchorsTokenSelection covers the boundary lengths around the
// 10-character "repository" token, ids with and without the r_ token, ties, and
// aliases with several tokens. Every alias must still yield an anchor: the
// fleet-wide token is only passed over when another token can stand in for it.
func TestCatalogPayloadAnchorsTokenSelection(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		alias string
		want  []string
	}{
		{name: "9 character id is shorter than the namespace", alias: "repository:r_1234567", want: []string{"r_1234567"}},
		{name: "10 character id ties the namespace", alias: "repository:r_9a7e0001", want: []string{"r_9a7e0001"}},
		{name: "11 character id beats the namespace", alias: "repository:r_9a7e00011", want: []string{"r_9a7e00011"}},
		{name: "id without the r_ token", alias: "repository:abc", want: []string{"abc"}},
		{name: "id without the r_ token at length 10", alias: "repository:abcdefghij", want: []string{"abcdefghij"}},
		{name: "namespace is not first", alias: "r_9a7e0001:repository", want: []string{"r_9a7e0001"}},
		{name: "uppercase id", alias: "Repository:R_9A7E0001", want: []string{"r_9a7e0001"}},
		{name: "several tokens with the namespace", alias: "repository:acme:payments", want: []string{"payments"}},
		{name: "longest wins over a later short token without a slash", alias: "team payments api", want: []string{"payments"}},
		{name: "tie goes to the later token without a slash", alias: "acme shop", want: []string{"shop"}},
		{name: "three way tie goes to the last token without a slash", alias: "aaa bbb ccc", want: []string{"ccc"}},
		{name: "slug takes the last token over a longer owner", alias: "acme-corporation/svc-api", want: []string{"svc-api"}},
		{name: "slug takes the last token on a length tie", alias: "acme/shop", want: []string{"shop"}},
		{name: "path takes its last token however short", alias: "github.com/acme-corporation/svc", want: []string{"svc"}},
		{name: "slug drops a git suffix before picking", alias: "acme-corporation/svc.git", want: []string{"svc"}},
		{name: "slug ignores a trailing slash", alias: "acme-corporation/svc/", want: []string{"svc"}},
		{name: "slug ending in the namespace keeps the owner", alias: "acme-corporation/repository", want: []string{"acme-corporation"}},
		{name: "slug of only the namespace keeps it", alias: "repository/repository", want: []string{"repository"}},
		{name: "alias that is only the namespace keeps it", alias: "repository", want: []string{"repository"}},
		{name: "alias of the namespace twice keeps it", alias: "repository:repository", want: []string{"repository"}},
		{name: "longer token that contains the namespace is kept", alias: "repository-service", want: []string{"repository-service"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got := CatalogPayloadAnchors([]CatalogEntry{{RepoID: "repo:x", Aliases: []string{tt.alias}}})
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("anchors = %v, want %v", got, tt.want)
			}
		})
	}
}

// TestCatalogPayloadAnchorsTokenIsFromTheAlias proves the superset rule directly
// through the real matcher: when an alias matches a candidate the chosen anchor
// is a substring of that candidate. A chosen token that is not one of the alias's
// own tokens could pass the selection test and still drop the fact.
func TestCatalogPayloadAnchorsTokenIsFromTheAlias(t *testing.T) {
	t.Parallel()

	aliases := []string{
		"repository:r_9a7e0001",
		"repository:r_1234567",
		"repository:r_9a7e00011",
		"repository:acme:payments",
		"acme/shop",
		"acme-corporation/svc-api",
		"acme-corporation/repository",
		"team payments api",
		"repository",
	}
	for _, alias := range aliases {
		t.Run(alias, func(t *testing.T) {
			t.Parallel()

			entry := CatalogEntry{RepoID: "repo:target", Aliases: []string{alias}}
			candidate := "uses " + alias + " for deployment"
			if matchesEntry(candidate, entry) == "" {
				t.Fatalf("precondition: alias %q must match candidate %q", alias, candidate)
			}
			anchors := CatalogPayloadAnchors([]CatalogEntry{entry})
			if len(anchors) == 0 {
				t.Fatalf("alias %q produced no anchor", alias)
			}
			for _, anchor := range anchors {
				if !strings.Contains(strings.ToLower(candidate), anchor) {
					t.Fatalf("anchor %q is not a substring of matched candidate %q", anchor, candidate)
				}
				if !slices.Contains(catalogMatchTokens(alias), anchor) {
					t.Fatalf("anchor %q is not one of the alias tokens %v", anchor, catalogMatchTokens(alias))
				}
			}
		})
	}
}

// TestCatalogPayloadAnchorsDoNotDependOnCatalogOrder keeps the SQL parameter
// stable across catalog reorderings, so the query text and its plan do not churn.
func TestCatalogPayloadAnchorsDoNotDependOnCatalogOrder(t *testing.T) {
	t.Parallel()

	first := CatalogEntry{RepoID: "repository:r_9a7e0001", Aliases: []string{"repository:r_9a7e0001", "payments", "acme/payments"}}
	second := CatalogEntry{RepoID: "repository:r_2e4a0001", Aliases: []string{"repository:r_2e4a0001", "orders", "acme/orders"}}

	forward := CatalogPayloadAnchors([]CatalogEntry{first, second})
	backward := CatalogPayloadAnchors([]CatalogEntry{second, first})
	if !reflect.DeepEqual(forward, backward) {
		t.Fatalf("anchors depend on catalog order: %v vs %v", forward, backward)
	}
	want := []string{"orders", "payments", "r_2e4a0001", "r_9a7e0001"}
	if !reflect.DeepEqual(forward, want) {
		t.Fatalf("anchors = %v, want %v", forward, want)
	}
}

// TestCatalogPayloadAnchorsCoverFluxRemoteURL covers the one extractor that does
// not match through aliases. discoverStructuredFluxEvidence resolves spec.url by
// equality with RemoteURL, so a repository whose aliases share no token with its
// remote still needs an anchor that the Flux fact's own payload contains. The
// generic "repository" anchor hid this: it selected the Flux fact through the
// fact's own repo_id.
func TestCatalogPayloadAnchorsCoverFluxRemoteURL(t *testing.T) {
	t.Parallel()

	spellings := []string{
		"https://github.com/acme/renamed-config",
		"https://github.com/Acme/Renamed-Config.git",
		"ssh://git@github.com/acme/renamed-config.git",
		"git@github.com:acme/renamed-config.git",
	}
	for _, url := range spellings {
		t.Run(url, func(t *testing.T) {
			t.Parallel()

			target := CatalogEntry{
				RepoID:    "repository:r_9a7e0001",
				Aliases:   []string{"repository:r_9a7e0001", "local-checkout-name"},
				RemoteURL: repositoryidentity.NormalizeRemoteURL("https://github.com/acme/renamed-config"),
			}
			envelope := facts.Envelope{
				ScopeID: "git:source",
				Payload: map[string]any{
					"repo_id":       "repository:r_2e4a0001",
					"relative_path": "clusters/prod/source.yaml",
					"parsed_file_data": map[string]any{
						"flux_git_repositories": []any{map[string]any{
							"name": "platform", "namespace": "flux-system", "url": url,
						}},
					},
				},
			}
			catalog := []CatalogEntry{target}
			if len(discoverEvidence(t, []facts.Envelope{envelope}, catalog)) != 1 {
				t.Fatalf("precondition: Flux url %q must resolve to the target", url)
			}
			if !payloadMatchesAnchorsSim(t, envelope, CatalogPayloadAnchors(catalog)) {
				t.Fatalf("Flux fact with url %q is not selected by anchors %v", url, CatalogPayloadAnchors(catalog))
			}
		})
	}
}

// TestCatalogNonRepoIDPayloadAnchorsLeaveOutRemoteURL holds the deferred terms to
// names and slugs. Only Flux resolves through RemoteURL and a marker selects those
// rows, so a remote token here would only add rows to every deferred pass.
func TestCatalogNonRepoIDPayloadAnchorsLeaveOutRemoteURL(t *testing.T) {
	t.Parallel()

	got := CatalogNonRepoIDPayloadAnchors([]CatalogEntry{{
		RepoID:    "repository:r_9a7e0001",
		Aliases:   []string{"repository:r_9a7e0001", "local-checkout-name"},
		RemoteURL: "https://github.com/acme/renamed-config",
	}})
	if want := []string{"local-checkout-name"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("anchors = %v, want %v", got, want)
	}
}

// TestCatalogPayloadAnchorsOmitRepositoryForRealCatalogEntry runs the production
// catalog derivation, so the regression also holds for the alias set a real
// repository fact produces rather than a hand-built entry.
func TestCatalogPayloadAnchorsOmitRepositoryForRealCatalogEntry(t *testing.T) {
	t.Parallel()

	entry, ok := RepositoryCatalogEntry(map[string]any{
		"repo_id":    "repository:r_9a7e0001",
		"name":       "payments",
		"repo_slug":  "acme/payments",
		"remote_url": "https://github.com/acme/payments",
	})
	if !ok {
		t.Fatal("RepositoryCatalogEntry returned ok=false")
	}
	got := CatalogPayloadAnchors([]CatalogEntry{entry})
	want := []string{"payments", "r_9a7e0001"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("anchors = %v, want %v", got, want)
	}
}

// jsonbTextSim renders compact JSON the way Postgres prints jsonb: one space after
// every colon and comma outside a string. The SQL predicate tests that text, so a
// marker spelled for it has to be tested against it; the live proofs in the
// postgres packages pin the spelling on a real server.
func jsonbTextSim(compact []byte) string {
	var text strings.Builder
	inString, escaped := false, false
	for _, char := range string(compact) {
		text.WriteRune(char)
		switch {
		case escaped:
			escaped = false
		case inString && char == '\\':
			escaped = true
		case char == '"':
			inString = !inString
		case !inString && (char == ':' || char == ','):
			text.WriteByte(' ')
		}
	}
	return text.String()
}

// payloadMatchesAnchorsSim mirrors the SQL predicate
// lower(payload::text) LIKE ANY('%anchor%') the scoped fact load uses, by
// marshaling the envelope payload to JSON (the same shape Postgres stores in the
// payload jsonb column), lowercasing it, and testing each anchor as a substring.
// It lets the pure-Go superset and equality tests reproduce exactly which facts
// the database would return for a given anchor set without a live Postgres.
func payloadMatchesAnchorsSim(t *testing.T, envelope facts.Envelope, anchors []string) bool {
	t.Helper()
	raw, err := json.Marshal(envelope.Payload)
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	text := strings.ToLower(jsonbTextSim(raw))
	for _, anchor := range anchors {
		anchor = strings.ToLower(strings.TrimSpace(anchor))
		if anchor == "" {
			continue
		}
		if strings.Contains(text, anchor) {
			return true
		}
	}
	return false
}

// supersetFixture is one extractor's matching content/file/gcp fact plus the
// catalog entry it should match, used to prove the anchor predicate selects it.
type supersetFixture struct {
	name        string
	envelope    facts.Envelope
	catalog     CatalogEntry
	argoCDOnly  bool // selected by ArgoCD marker, not by an alias anchor
	wantsModule bool // private terraform registry: anchor is the provider suffix
}

// allExtractorSupersetFixtures returns one matching fact per supported extractor
// family. Alias names are generic to keep the public repo free of proprietary
// identifiers.
func allExtractorSupersetFixtures() []supersetFixture {
	return []supersetFixture{
		{
			name: "terraform_content",
			envelope: facts.Envelope{
				ScopeID: "repo:infra",
				Payload: map[string]any{
					"artifact_type": "terraform",
					"relative_path": "main.tf",
					"content":       `app_repo = "payments-service"`,
				},
			},
			catalog: CatalogEntry{RepoID: "repo:payments", Aliases: []string{"payments-service"}},
		},
		{
			name: "terraform_private_registry_module",
			envelope: facts.Envelope{
				ScopeID: "repo:infra",
				Payload: map[string]any{
					"artifact_type": "terraform",
					"relative_path": "modules/net.tf",
					"content":       `module "net" { source = "registry.example.com/org/network/aws" }`,
				},
			},
			catalog:     CatalogEntry{RepoID: "repo:tf-aws", Aliases: []string{"terraform-modules-aws"}},
			wantsModule: true,
		},
		{
			name: "terragrunt",
			envelope: facts.Envelope{
				ScopeID: "repo:infra",
				Payload: map[string]any{
					"relative_path": "terragrunt.hcl",
					"parsed_file_data": map[string]any{
						"terragrunt_config_paths": "../../modules/orders-service",
					},
				},
			},
			catalog: CatalogEntry{RepoID: "repo:orders", Aliases: []string{"orders-service"}},
		},
		{
			// Raw values content emits no evidence (issue #12640), so this
			// fixture carries the structured helm_values bucket the YAML
			// parser emits; the image repository still embeds the catalog
			// alias, keeping the alias-anchor selection contract intact.
			name: "helm_values",
			envelope: facts.Envelope{
				ScopeID: "repo:charts",
				Payload: map[string]any{
					"artifact_type": "helm",
					"relative_path": "values.yaml",
					"parsed_file_data": map[string]any{
						"helm_values": []any{
							map[string]any{
								"name":               "values",
								"image_repositories": "ghcr.io/example/billing-service:1.2.3",
							},
						},
					},
				},
			},
			catalog: CatalogEntry{RepoID: "repo:billing", Aliases: []string{"billing-service"}},
		},
		{
			name: "kustomize",
			envelope: facts.Envelope{
				ScopeID: "repo:overlays",
				Payload: map[string]any{
					"relative_path": "overlays/prod/kustomization.yaml",
					"content":       "resources:\n  - shipping-service\n",
				},
			},
			catalog: CatalogEntry{RepoID: "repo:shipping", Aliases: []string{"shipping-service"}},
		},
		{
			name: "jenkins",
			envelope: facts.Envelope{
				ScopeID: "repo:ci",
				Payload: map[string]any{
					"relative_path": "Jenkinsfile",
					"content":       `library identifier: 'pipeline-library@main'`,
				},
			},
			catalog: CatalogEntry{RepoID: "repo:pipeline-lib", Aliases: []string{"pipeline-library"}},
		},
		{
			name: "dockerfile",
			envelope: facts.Envelope{
				ScopeID: "repo:app",
				Payload: map[string]any{
					"artifact_type": "dockerfile",
					"relative_path": "Dockerfile",
					"parsed_file_data": map[string]any{
						"dockerfile_labels": []any{
							map[string]any{"name": "org.source", "value": "base-image-service"},
						},
					},
				},
			},
			catalog: CatalogEntry{RepoID: "repo:base-image", Aliases: []string{"base-image-service"}},
		},
		{
			name: "docker_compose",
			envelope: facts.Envelope{
				ScopeID: "repo:app",
				Payload: map[string]any{
					"artifact_type": "docker_compose",
					"relative_path": "docker-compose.yaml",
					"content":       "services:\n  web:\n    image: frontend-service\n",
				},
			},
			catalog: CatalogEntry{RepoID: "repo:frontend", Aliases: []string{"frontend-service"}},
		},
		{
			name: "github_actions",
			envelope: facts.Envelope{
				ScopeID: "repo:app",
				Payload: map[string]any{
					"artifact_type": "github_actions_workflow",
					"relative_path": ".github/workflows/ci.yaml",
					"content":       "jobs:\n  build:\n    uses: example/deploy-toolkit/.github/workflows/deploy.yaml@main\n",
				},
			},
			catalog: CatalogEntry{RepoID: "repo:deploy-toolkit", Aliases: []string{"deploy-toolkit"}},
		},
		{
			name: "ansible",
			envelope: facts.Envelope{
				ScopeID: "repo:infra",
				Payload: map[string]any{
					"artifact_type": "ansible",
					"relative_path": "playbook.yaml",
					"content":       "- hosts: all\n  roles:\n    - config-role\n",
				},
			},
			catalog: CatalogEntry{RepoID: "repo:config-role", Aliases: []string{"config-role"}},
		},
		{
			name: "gcp_cloud_relationship",
			envelope: facts.Envelope{
				ScopeID:  "gcp:project:demo",
				FactKind: cloud.GCPCloudRelationshipFactKind,
				Payload: map[string]any{
					"source_full_resource_name": "//run.googleapis.com/projects/demo/services/order-gateway",
					"target_full_resource_name": "//secretmanager.googleapis.com/projects/demo/secrets/payments-service",
					"relationship_type":         "run_service_uses_secret",
					"support_state":             "supported",
				},
			},
			catalog: CatalogEntry{RepoID: "repo:payments", Aliases: []string{"payments-service"}},
		},
		{
			name: "argocd_applicationset",
			envelope: facts.Envelope{
				ScopeID: "repo:control-plane",
				Payload: map[string]any{
					"artifact_type": "argocd",
					"relative_path": "appset.yaml",
					"content": "kind: ApplicationSet\n" +
						"spec:\n" +
						"  generators:\n" +
						"    - git:\n" +
						"        repoURL: config-repo\n" +
						"        files:\n" +
						"          - path: apps/*/config.yaml\n" +
						"  template:\n" +
						"    spec:\n" +
						"      source:\n" +
						"        repoURL: '{{.path.basenameNormalized}}'\n",
				},
			},
			catalog:    CatalogEntry{RepoID: "repo:config", Aliases: []string{"config-repo"}},
			argoCDOnly: true,
		},
		{
			// Crossplane package refs (issue #12641) match by exact owner/name
			// slug or repository name, so the repository name the anchor set
			// derives is always a substring of the package path.
			name: "crossplane_package_install",
			envelope: facts.Envelope{
				ScopeID: "repo:gitops",
				Payload: map[string]any{
					"relative_path": "crossplane/packages.yaml",
					"content": "apiVersion: pkg.crossplane.io/v1\nkind: Configuration\nmetadata:\n  name: platform\n" +
						"spec:\n  package: ghcr.io/example-org/configuration-platform:v1\n",
				},
			},
			catalog: CatalogEntry{
				RepoID:  "repo:configuration-platform",
				Aliases: []string{"repo:configuration-platform", "configuration-platform", "example-org/configuration-platform"},
			},
		},
		{
			// Worst case: only the RemoteURL supplies the owner/name slug.
			name: "crossplane_package_dependency_remote_url_slug",
			envelope: facts.Envelope{
				ScopeID: "repo:configuration-platform",
				Payload: map[string]any{
					"relative_path": "crossplane.yaml",
					"content": "apiVersion: meta.pkg.crossplane.io/v1\nkind: Configuration\nmetadata:\n  name: platform\n" +
						"spec:\n  dependsOn:\n    - provider: ghcr.io/example-org/provider-internal\n",
				},
			},
			catalog: CatalogEntry{
				RepoID:    "repo:provider-internal",
				Aliases:   []string{"repo:provider-internal"},
				RemoteURL: "https://github.com/example-org/provider-internal",
			},
		},
	}
}

// TestCatalogPayloadAnchorsSelectsEveryExtractorFamily proves the anchor
// predicate is a superset: for every extractor family, the matching fact is
// selected by the anchors derived from the scoped catalog (alias-derived for most
// families, the Terraform provider suffix for private-registry modules, and the
// ArgoCD marker for ApplicationSet template synthesis).
func TestCatalogPayloadAnchorsSelectsEveryExtractorFamily(t *testing.T) {
	t.Parallel()

	for _, fixture := range allExtractorSupersetFixtures() {
		t.Run(fixture.name, func(t *testing.T) {
			t.Parallel()

			anchors := CatalogPayloadAnchors([]CatalogEntry{fixture.catalog})
			combined := append(append([]string(nil), anchors...), UnconditionalPayloadMarkers()...)

			if !payloadMatchesAnchorsSim(t, fixture.envelope, combined) {
				t.Fatalf("fixture %q not selected by anchors %v", fixture.name, combined)
			}

			// Confirm the selection mechanism matches the documented contract.
			aliasSelected := payloadMatchesAnchorsSim(t, fixture.envelope, anchors)
			markerSelected := payloadMatchesAnchorsSim(t, fixture.envelope, UnconditionalPayloadMarkers())
			switch {
			case fixture.argoCDOnly:
				if !markerSelected {
					t.Fatalf("argoCD fixture %q must be selected by an ArgoCD marker", fixture.name)
				}
			default:
				if !aliasSelected {
					t.Fatalf("fixture %q must be selected by an alias-derived anchor", fixture.name)
				}
			}
		})
	}
}

// TestScopedFactLoadEqualsFullLoadForScopedCatalog is the central correctness
// gate: discovering evidence over the anchor-scoped fact load against the scoped
// catalog must produce exactly the same evidence as discovering over the full
// fact corpus against the same scoped catalog. A mixed corpus of matching and
// non-matching facts is used so the scoped load genuinely drops facts, yet no
// evidence is lost.
func TestScopedFactLoadEqualsFullLoadForScopedCatalog(t *testing.T) {
	t.Parallel()

	fixtures := allExtractorSupersetFixtures()

	var fullCorpus []facts.Envelope
	var scopedCatalog []CatalogEntry
	for _, fixture := range fixtures {
		fullCorpus = append(fullCorpus, fixture.envelope)
		scopedCatalog = append(scopedCatalog, fixture.catalog)
	}

	// Add noise facts that reference repositories NOT in the scoped catalog, so
	// the anchor predicate has something real to exclude.
	noise := []facts.Envelope{
		{
			ScopeID: "repo:noise-a",
			Payload: map[string]any{
				"artifact_type": "terraform",
				"relative_path": "main.tf",
				"content":       `app_repo = "unrelated-service-one"`,
			},
		},
		{
			ScopeID: "repo:noise-b",
			Payload: map[string]any{
				"artifact_type": "helm",
				"relative_path": "values.yaml",
				"content":       "image:\n  repository: unrelated-service-two\n",
			},
		},
	}
	fullCorpus = append(fullCorpus, noise...)

	anchors := backfillRelationshipAnchorTermsSim(scopedCatalog)

	var scopedLoad []facts.Envelope
	for _, envelope := range fullCorpus {
		if payloadMatchesAnchorsSim(t, envelope, anchors) {
			scopedLoad = append(scopedLoad, envelope)
		}
	}

	// The scoped load must genuinely be smaller than the full corpus, or the test
	// is not exercising exclusion.
	if len(scopedLoad) >= len(fullCorpus) {
		t.Fatalf("scoped load (%d) did not exclude any of the full corpus (%d)", len(scopedLoad), len(fullCorpus))
	}

	fullEvidence := DedupeEvidenceFacts(discoverEvidence(t, fullCorpus, scopedCatalog))
	scopedEvidence := DedupeEvidenceFacts(discoverEvidence(t, scopedLoad, scopedCatalog))

	if !reflect.DeepEqual(canonicalEvidence(fullEvidence), canonicalEvidence(scopedEvidence)) {
		t.Fatalf("scoped evidence != full evidence\nfull:   %v\nscoped: %v",
			canonicalEvidence(fullEvidence), canonicalEvidence(scopedEvidence))
	}
	if len(fullEvidence) == 0 {
		t.Fatal("expected non-empty evidence from the mixed corpus")
	}
}

// TestCorpusWideAnchorScopedLoadEqualsFullLoad is the issue #3569 accuracy gate:
// the corpus-wide deferred backfill scopes its source-fact DB load to the
// content-anchor predicate derived from the FULL catalog (every repository is an
// eligible target), then discovers evidence over the loaded facts against that
// same full catalog. The result must equal discovering over the entire fact
// corpus against the full catalog. The fixture corpus mixes every extractor
// family's matching fact with noise facts that reference no catalog repo, so the
// anchor predicate genuinely drops facts while preserving all evidence.
func TestCorpusWideAnchorScopedLoadEqualsFullLoad(t *testing.T) {
	t.Parallel()

	fixtures := allExtractorSupersetFixtures()

	var fullCorpus []facts.Envelope
	var fullCatalog []CatalogEntry
	for _, fixture := range fixtures {
		fullCorpus = append(fullCorpus, fixture.envelope)
		fullCatalog = append(fullCatalog, fixture.catalog)
	}

	// Noise facts reference repositories absent from the catalog, so the anchor
	// predicate has facts to legitimately exclude.
	noise := []facts.Envelope{
		{
			ScopeID: "repo:noise-a",
			Payload: map[string]any{
				"artifact_type": "terraform",
				"relative_path": "main.tf",
				"content":       `app_repo = "absent-service-alpha"`,
			},
		},
		{
			ScopeID: "repo:noise-b",
			Payload: map[string]any{
				"artifact_type": "helm",
				"relative_path": "values.yaml",
				"content":       "image:\n  repository: absent-service-beta\n",
			},
		},
	}
	fullCorpus = append(fullCorpus, noise...)

	// Anchors are derived from the WHOLE catalog, mirroring the deferred backfill
	// (no new-repo scoping: every repository is an eligible target).
	anchors := backfillRelationshipAnchorTermsSim(fullCatalog)

	var scopedLoad []facts.Envelope
	for _, envelope := range fullCorpus {
		if payloadMatchesAnchorsSim(t, envelope, anchors) {
			scopedLoad = append(scopedLoad, envelope)
		}
	}

	if len(scopedLoad) >= len(fullCorpus) {
		t.Fatalf("corpus-wide scoped load (%d) did not exclude any noise from the full corpus (%d)", len(scopedLoad), len(fullCorpus))
	}

	fullEvidence := DedupeEvidenceFacts(discoverEvidence(t, fullCorpus, fullCatalog))
	scopedEvidence := DedupeEvidenceFacts(discoverEvidence(t, scopedLoad, fullCatalog))

	if !reflect.DeepEqual(canonicalEvidence(fullEvidence), canonicalEvidence(scopedEvidence)) {
		t.Fatalf("corpus-wide scoped evidence != full evidence\nfull:   %v\nscoped: %v",
			canonicalEvidence(fullEvidence), canonicalEvidence(scopedEvidence))
	}
	if len(fullEvidence) == 0 {
		t.Fatal("expected non-empty evidence from the mixed corpus")
	}
}

// backfillRelationshipAnchorTermsSim mirrors the postgres-package
// backfillRelationshipAnchorTerms: alias-derived anchors plus the ArgoCD markers.
func backfillRelationshipAnchorTermsSim(catalog []CatalogEntry) []string {
	anchors := CatalogPayloadAnchors(catalog)
	if len(anchors) == 0 {
		return nil
	}
	return append(append([]string(nil), anchors...), UnconditionalPayloadMarkers()...)
}

// canonicalEvidence returns a stable, comparable projection of evidence facts
// (kind, source, target, entity) so order differences do not fail the equality
// assertion.
func canonicalEvidence(evidence []EvidenceFact) []string {
	keys := make([]string, 0, len(evidence))
	for _, fact := range evidence {
		keys = append(keys, strings.Join([]string{
			string(fact.EvidenceKind),
			fact.SourceRepoID,
			fact.TargetRepoID,
			fact.TargetEntityID,
		}, "|"))
	}
	sort.Strings(keys)
	return keys
}

// likeMetacharEscape mirrors the production $2 escape chain the deferred query
// applies to each catalog repo_id value before the LIKE substring test:
//
//	replace(replace(replace(value, '\', '\\'), '%', '\%'), '_', '\_')
//
// (ingestion_backfill_deferred_facts.go). Combined with `ESCAPE '\'`, it forces
// the LIKE metacharacters `%` and `_` and the escape char `\` in a repo_id to be
// matched as LITERALS instead of wildcards, so a repo_id like "repo_app" matches
// only the literal "repo_app" — never the wildcard expansion "repoXapp".
func likeMetacharEscape(value string) string {
	value = strings.ReplaceAll(value, `\`, `\\`)
	value = strings.ReplaceAll(value, `%`, `\%`)
	value = strings.ReplaceAll(value, `_`, `\_`)
	return value
}

// likeMatchEscaped evaluates the production `text LIKE '%' || pattern || '%'
// ESCAPE '\'` predicate where pattern is an already-escaped repo_id value. It
// models true SQL LIKE semantics by compiling the bracketed pattern to a regexp:
// an UNescaped `%` becomes `.*`, an UNescaped `_` becomes `.`, and a `\`-prefixed
// metacharacter (`\%`, `\_`, `\\`) becomes that literal. Modeling the wildcards
// faithfully is what makes the escape load-bearing in the proof below: feed it an
// UNescaped repo_id and `repo_app` widens to match `repoxapp`; feed it the
// likeMetacharEscape output and it collapses back to a literal substring test.
func likeMatchEscaped(text, escapedPattern string) bool {
	return compileLikePattern(escapedPattern).FindStringIndex(text) != nil
}

// compileLikePattern translates a `\`-escaped LIKE pattern, bracketed by the two
// implicit `%` substring wildcards, into a regexp under SQL `ESCAPE '\'` rules:
// `\x` is the literal x, a bare `%` is `.*`, a bare `_` is `.`, and every other
// char is quoted. `(?s)` lets `.` span the newlines a JSON payload blob may carry.
func compileLikePattern(escapedPattern string) *regexp.Regexp {
	var b strings.Builder
	b.WriteString("(?s)") // substring match: no anchors, '%' brackets are implicit
	for i := 0; i < len(escapedPattern); i++ {
		c := escapedPattern[i]
		if c == '\\' && i+1 < len(escapedPattern) {
			b.WriteString(regexp.QuoteMeta(string(escapedPattern[i+1])))
			i++
			continue
		}
		switch c {
		case '%':
			b.WriteString(".*")
		case '_':
			b.WriteString(".")
		default:
			b.WriteString(regexp.QuoteMeta(string(c)))
		}
	}
	return regexp.MustCompile(b.String())
}

// deferredLikeSupersetSim reproduces the issue #3710 LIKE-substring SQL predicate
// of listDeferredScopedRelationshipFactRecordsQuery in pure Go. It is the
// production form: the $2 repo_id arm is a substring test against the
// metacharacter-ESCAPED value (lower(payload::text) LIKE '%' || escape(value) ||
// '%' ESCAPE '\') with NO token-boundary constraint, so it selects a strict
// SUPERSET of the boundary-regex sim (deferredSelfExclusionSim). The only
// refinement that turns that superset back into correct evidence is the in-memory
// catalogMatcher, exercised here through DiscoverEvidence.
//
// A fact is selected iff:
//
//	lower(payload::text) LIKE ANY($1 non-repo_id anchors)
//	OR EXISTS rid IN $2 repo_id values: rid <> own_repo_id AND payload CONTAINS rid
//
// The $1 arm is unchanged from the regex sim; only the $2 arm widens from a
// boundary-delimited match to a plain (escaped) substring match. The escape keeps
// a repo_id's own `%`/`_`/`\` literal, so the substring widening is purely the
// loss of token boundaries — never a wildcard expansion of metacharacters.
func deferredLikeSupersetSim(
	t *testing.T,
	envelope facts.Envelope,
	nonRepoIDAnchors, repoIDValues []string,
) bool {
	t.Helper()
	raw, err := json.Marshal(envelope.Payload)
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	text := strings.ToLower(string(raw))

	for _, anchor := range nonRepoIDAnchors {
		anchor = strings.ToLower(strings.TrimSpace(anchor))
		if anchor != "" && strings.Contains(text, anchor) {
			return true
		}
	}

	// $2 arm: EXISTS a catalog repo_id value that is NOT the row's own and appears
	// anywhere in the payload as an escaped LIKE substring (mirrors the production
	// SQL `lower(payload::text) LIKE '%' || escape(value) || '%' ESCAPE '\'`). No
	// boundary check: this is the deliberate over-select the matcher refines. The
	// escape chain keeps the value's own `%`/`_`/`\` literal.
	ownRepoID, _ := envelope.Payload["repo_id"].(string)
	ownRepoID = strings.ToLower(strings.TrimSpace(ownRepoID))
	for _, value := range repoIDValues {
		value = strings.ToLower(strings.TrimSpace(value))
		if value == "" || value == ownRepoID {
			continue
		}
		if likeMatchEscaped(text, likeMetacharEscape(value)) {
			return true
		}
	}
	return false
}

// TestDeferredLikeSupersetMatcherRefinesToBoundaryEvidence is the issue #3710
// truth-equivalence gate. The deferred fact-LOAD SQL was changed from a
// per-row boundary regex to a plain LIKE substring on the repo_id ($2) arm. The
// LIKE form is a filter on the per-scope-bounded candidate set, not an indexed
// probe; it selects a strict superset of the regex form, so correctness now
// depends entirely on the in-memory catalogMatcher (catalog_matcher.go) refining
// that superset back to the boundary-safe whole-token evidence set.
//
// The gate proves, over every #3668 case plus a substring-but-not-boundary case:
//
//  1. Superset: every fact the regex sim selects, the LIKE sim also selects.
//  2. Truth-equivalence: DiscoverEvidence over the LIKE-selected load equals
//     DiscoverEvidence over the full corpus — no edge added, none dropped.
//  3. The substring-but-not-boundary fact is selected by LIKE, NOT by the regex,
//     and produces ZERO evidence, proving the matcher DROPS the over-select.
func TestDeferredLikeSupersetMatcherRefinesToBoundaryEvidence(t *testing.T) {
	t.Parallel()

	type likeCase struct {
		name string
		// envelope is one source fact.
		envelope facts.Envelope
		// catalog is the full catalog the fact is discovered against.
		catalog []CatalogEntry
		// likeSelected is whether the LIKE-superset SQL must select the fact.
		likeSelected bool
		// regexSelected is whether the older boundary-regex SQL selected the fact.
		regexSelected bool
		// substringOnly marks the LIKE-but-not-regex over-select case the matcher
		// must drop to zero evidence.
		substringOnly bool
	}

	cases := []likeCase{
		{
			// #3668 cross-repo: references another repo's repo_id verbatim — selected
			// by both forms, produces a real edge.
			name: "cross_repo_by_repo_id",
			envelope: facts.Envelope{
				ScopeID: "scope:app",
				Payload: map[string]any{
					"repo_id":       "repo-app",
					"artifact_type": "github_actions_workflow",
					"relative_path": ".github/workflows/ci.yaml",
					"content":       "uses: org/deploy-toolkit/.github/workflows/deploy.yaml@main",
				},
			},
			catalog: []CatalogEntry{
				{RepoID: "repo-app", Aliases: []string{"repo-app", "edge-app"}},
				{RepoID: "deploy-toolkit", Aliases: []string{"deploy-toolkit"}},
			},
			likeSelected:  true,
			regexSelected: true,
		},
		{
			// #3668 prefix collision: own repo_id is a prefix of the target repo_id;
			// references the target by full value — both forms select, real edge.
			name: "prefix_collision_full_target",
			envelope: facts.Envelope{
				ScopeID: "scope:app",
				Payload: map[string]any{
					"repo_id":       "github.com/org/app",
					"artifact_type": "terraform",
					"relative_path": "main.tf",
					"content":       `app_repo = "github.com/org/app-config"`,
				},
			},
			catalog: []CatalogEntry{
				{RepoID: "github.com/org/app-config", Aliases: []string{"github.com/org/app-config"}},
				{RepoID: "github.com/org/app", Aliases: []string{"github.com/org/app", "edge-app"}},
			},
			likeSelected:  true,
			regexSelected: true,
		},
		{
			// #3668 self-match: references ONLY its own repo_id — neither form selects,
			// no evidence either way.
			name: "pure_self_match",
			envelope: facts.Envelope{
				ScopeID: "scope:orders",
				Payload: map[string]any{
					"repo_id":       "repo-orders",
					"artifact_type": "terraform",
					"relative_path": "main.tf",
					"content":       `tags = { repo = "repo-orders" }`,
				},
			},
			catalog: []CatalogEntry{
				{RepoID: "repo-orders", Aliases: []string{"repo-orders", "order-gateway"}},
			},
			likeSelected:  false,
			regexSelected: false,
		},
		{
			// #3668 no-match: references no catalog token at all — neither form
			// selects, no evidence.
			name: "no_match",
			envelope: facts.Envelope{
				ScopeID: "scope:alpha",
				Payload: map[string]any{
					"repo_id":       "repo-alpha",
					"artifact_type": "terraform",
					"relative_path": "main.tf",
					"content":       `locals { setting = "value" }`,
				},
			},
			catalog: []CatalogEntry{
				{RepoID: "repo-alpha", Aliases: []string{"repo-alpha", "gamma"}},
				{RepoID: "repo-beta", Aliases: []string{"repo-beta", "delta"}},
			},
			likeSelected:  false,
			regexSelected: false,
		},
		{
			// THE substring-but-not-boundary case (issue #3710). The target repo_id
			// "repo-fleet-1" appears in the payload only as an interior substring of a
			// LARGER token "repo-fleet-15" (no token boundary). The boundary regex
			// REJECTS it; the LIKE substring SELECTS it (the over-select); the matcher
			// DROPS it because "repo-fleet-1" != the whole token "repo-fleet-15", so
			// the final evidence is empty — identical to full-corpus discovery.
			name: "substring_not_boundary_over_select",
			envelope: facts.Envelope{
				ScopeID: "scope:src",
				Payload: map[string]any{
					"repo_id":       "repo-src",
					"artifact_type": "terraform",
					"relative_path": "main.tf",
					"content":       `dependency = "repo-fleet-15"`,
				},
			},
			catalog: []CatalogEntry{
				{RepoID: "repo-src", Aliases: []string{"repo-src", "edge-src"}},
				{RepoID: "repo-fleet-1", Aliases: []string{"repo-fleet-1"}},
			},
			likeSelected:  true,
			regexSelected: false,
			substringOnly: true,
		},
		{
			// THE metacharacter case (issue #3710): the target repo_id "repo_app"
			// carries a LIKE wildcard char (`_`). Production escapes it to
			// "repo\_app" ESCAPE '\', so the substring match is on the LITERAL
			// "repo_app". The source fact references it verbatim as a whole token, so
			// the escaped LIKE selects it, the boundary regex selects it (`_` is a
			// token char), and the matcher refines to a real cross-repo edge. This
			// proves a metachar repo_id is NOT wrongly DROPPED. The companion
			// no-wildcard-expansion assertion (below the loop) proves it is NOT
			// wrongly WIDENED to "repoXapp".
			name: "metachar_repo_id_underscore_literal",
			envelope: facts.Envelope{
				ScopeID: "scope:src",
				Payload: map[string]any{
					"repo_id":       "repo-src",
					"artifact_type": "terraform",
					"relative_path": "main.tf",
					"content":       `dependency = "repo_app"`,
				},
			},
			catalog: []CatalogEntry{
				{RepoID: "repo-src", Aliases: []string{"repo-src", "edge-src"}},
				{RepoID: "repo_app", Aliases: []string{"repo_app"}},
			},
			likeSelected:  true,
			regexSelected: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			nonRepoID := nonRepoIDAnchorsSim(tc.catalog)
			repoIDValues := CatalogRepoIDValues(tc.catalog)

			likeSelected := deferredLikeSupersetSim(t, tc.envelope, nonRepoID, repoIDValues)
			regexSelected := deferredSelfExclusionSim(t, tc.envelope, nonRepoID, repoIDValues)

			if likeSelected != tc.likeSelected {
				t.Fatalf("LIKE-superset selection = %v, want %v", likeSelected, tc.likeSelected)
			}
			if regexSelected != tc.regexSelected {
				t.Fatalf("boundary-regex selection = %v, want %v", regexSelected, tc.regexSelected)
			}

			// Superset invariant: LIKE selects everything the regex selected.
			if regexSelected && !likeSelected {
				t.Fatalf("LIKE form dropped a fact the boundary regex selected; not a superset")
			}

			// Truth-equivalence: evidence from the LIKE-selected load equals evidence
			// from the full corpus. The full corpus here is the single fact, so the
			// LIKE-selected load is either that fact or empty.
			fullEvidence := DedupeEvidenceFacts(discoverEvidence(t, []facts.Envelope{tc.envelope}, tc.catalog))

			var likeLoad []facts.Envelope
			if likeSelected {
				likeLoad = []facts.Envelope{tc.envelope}
			}
			likeEvidence := DedupeEvidenceFacts(discoverEvidence(t, likeLoad, tc.catalog))

			if !reflect.DeepEqual(canonicalEvidence(fullEvidence), canonicalEvidence(likeEvidence)) {
				t.Fatalf("LIKE-selected evidence != full-corpus evidence\nfull: %v\nlike: %v",
					canonicalEvidence(fullEvidence), canonicalEvidence(likeEvidence))
			}

			if tc.substringOnly {
				if !likeSelected || regexSelected {
					t.Fatalf("substring-only case must be LIKE-selected and regex-rejected, got like=%v regex=%v",
						likeSelected, regexSelected)
				}
				if len(likeEvidence) != 0 {
					t.Fatalf("matcher did not drop the substring-only over-select; evidence=%v",
						canonicalEvidence(likeEvidence))
				}
			}
		})
	}

	// No-wildcard-expansion proof (issue #3710). The metachar case above shows an
	// escaped repo_id matches its literal; this asserts the escape is load-bearing
	// — the `%`/`_`/`\` in a repo_id are matched literally, never as wildcards. A
	// raw (unescaped) LIKE for "repo_app" would treat `_` as a single-char wildcard
	// and select a payload containing "repoxapp"; the production escape must reject
	// it. Likewise "repo%svc" must match only the literal, not the `%`-spanning
	// "repo-anything-svc", and a backslash repo_id must match its own literal.
	metacharProofs := []struct {
		name        string
		repoID      string
		payloadText string
		wantMatch   bool
	}{
		{"underscore_literal_hit", "repo_app", `dependency = "repo_app"`, true},
		{"underscore_no_wildcard_expand", "repo_app", `dependency = "repoxapp"`, false},
		{"percent_literal_hit", "repo%svc", `dependency = "repo%svc"`, true},
		{"percent_no_wildcard_expand", "repo%svc", `dependency = "repo-anything-svc"`, false},
		{"backslash_literal_hit", `repo\svc`, `dependency = "repo\svc"`, true},
	}
	for _, mp := range metacharProofs {
		t.Run("escape/"+mp.name, func(t *testing.T) {
			t.Parallel()
			text := strings.ToLower(mp.payloadText)
			escaped := likeMetacharEscape(strings.ToLower(mp.repoID))
			if got := likeMatchEscaped(text, escaped); got != mp.wantMatch {
				t.Fatalf("escaped LIKE for repo_id %q over %q = %v, want %v (escape pattern %q)",
					mp.repoID, mp.payloadText, got, mp.wantMatch, escaped)
			}
			// Cross-check that the bug this escape prevents is real: a raw, UNescaped
			// LIKE pattern would treat `_`/`%` as wildcards. Model that with a regexp
			// translation and confirm it DOES match the would-be over-select, proving
			// the escape is the only thing keeping the match literal.
			if !mp.wantMatch {
				if !rawLikeWouldMatch(strings.ToLower(mp.repoID), text) {
					t.Fatalf("raw unescaped LIKE for %q did not over-match %q; the metachar case is not exercising wildcard expansion",
						mp.repoID, mp.payloadText)
				}
			}
		})
	}
}

// rawLikeWouldMatch models the BUGGY unescaped `text LIKE '%' || value || '%'`
// where the value's own `%`/`_` act as SQL wildcards. It feeds the UNescaped value
// straight to the same LIKE compiler the production sim uses post-escape, so the
// only difference from likeMatchEscaped(text, likeMetacharEscape(value)) is the
// missing escape pass. It exists to prove, by contrast, that the production escape
// chain is load-bearing: the raw form over-matches exactly the payloads the
// escaped form correctly rejects.
func rawLikeWouldMatch(value, text string) bool {
	return likeMatchEscaped(text, value)
}

// deferredSelfExclusionSim reproduces the ORIGINAL #3659 boundary-regex SQL
// predicate of listDeferredScopedRelationshipFactRecordsQuery in pure Go. It is
// retained as the reference for the regex form so the LIKE-superset proof
// (TestDeferredLikeSupersetMatcherRefinesToBoundaryEvidence) can show the new
// LIKE form selects a strict superset of what the regex form selected.
//
// A fact is selected iff:
//
//	lower(payload::text) LIKE ANY($1 non-repo_id anchors)
//	OR EXISTS rid IN $2 repo_id values: rid <> own_repo_id AND payload contains rid
//	  at a token boundary
//
// nonRepoIDAnchors is CatalogPayloadAnchors over each entry's NON-first aliases
// (name/slug) plus the ArgoCD markers — mirroring backfillNonRepoIDAnchorTerms.
// repoIDValues is CatalogRepoIDValues over the full catalog (full repo_id
// strings). The $2 arm is the self-aware EXISTS test: it matches a catalog
// repo_id that is NOT the row's own, so a target repo_id that merely CONTAINS
// the source repo_id as a substring is still matched (no blind replace()
// corruption that the prior implementation suffered).
//
// NOTE: production SQL now uses the LIKE-substring form modeled by
// deferredLikeSupersetSim (issue #3710). This regex sim stays as the narrower
// reference set; the matcher refines both forms to the identical evidence.
func deferredSelfExclusionSim(
	t *testing.T,
	envelope facts.Envelope,
	nonRepoIDAnchors, repoIDValues []string,
) bool {
	t.Helper()
	raw, err := json.Marshal(envelope.Payload)
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	text := strings.ToLower(string(raw))

	for _, anchor := range nonRepoIDAnchors {
		anchor = strings.ToLower(strings.TrimSpace(anchor))
		if anchor != "" && strings.Contains(text, anchor) {
			return true
		}
	}

	// $2 arm: EXISTS a catalog repo_id value that is NOT the row's own and
	// appears in the payload as a TOKEN-BOUNDARY-delimited substring (mirrors the
	// SQL `~ (^|[^a-z0-9._-])value($|[^a-z0-9._-])` test). Boundary matching is
	// required so repo_id "repo-fleet-1" does not spuriously match
	// "repo-fleet-15", matching the in-memory catalogMatcher's whole-token
	// semantics while still matching a distinct longer repo_id referenced verbatim.
	ownRepoID, _ := envelope.Payload["repo_id"].(string)
	ownRepoID = strings.ToLower(strings.TrimSpace(ownRepoID))
	for _, value := range repoIDValues {
		value = strings.ToLower(strings.TrimSpace(value))
		if value == "" || value == ownRepoID {
			continue
		}
		if containsRepoIDAtBoundary(text, value) {
			return true
		}
	}
	return false
}

// isRepoIDTokenChar reports whether r is part of a catalog match token (mirrors
// isCatalogTokenChar and the SQL [a-z0-9._-] boundary class).
func isRepoIDTokenChar(r byte) bool {
	return (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') ||
		r == '.' || r == '_' || r == '-'
}

// containsRepoIDAtBoundary reports whether value occurs in text delimited by a
// non-token char (or string start/end) on both sides — the Go mirror of the
// boundary regex the deferred query uses for the repo_id arm.
func containsRepoIDAtBoundary(text, value string) bool {
	if value == "" {
		return false
	}
	from := 0
	for {
		idx := strings.Index(text[from:], value)
		if idx < 0 {
			return false
		}
		start := from + idx
		end := start + len(value)
		leftOK := start == 0 || !isRepoIDTokenChar(text[start-1])
		rightOK := end == len(text) || !isRepoIDTokenChar(text[end])
		if leftOK && rightOK {
			return true
		}
		from = start + 1
	}
}

// nonRepoIDAnchorsSim builds the deferred $1 anchors the way
// backfillNonRepoIDAnchorTerms in the postgres package does.
func nonRepoIDAnchorsSim(catalog []CatalogEntry) []string {
	anchors := CatalogNonRepoIDPayloadAnchors(catalog)
	if len(anchors) == 0 {
		return nil
	}
	return append(anchors, UnconditionalPayloadMarkers()...)
}

// representativeDeferredFixture is a content/file fact whose payload carries its
// own repo_id (the realistic shape the #3655 benchmark omitted), plus the
// catalog entry the source repo references. repo_id is Aliases[0]; the
// human-facing name/slug follow.
type representativeDeferredFixture struct {
	name              string
	envelope          facts.Envelope
	sourceCatalog     CatalogEntry // the SOURCE repo's own catalog entry (self)
	targetCatalog     CatalogEntry // the repo the fact references (cross-repo)
	crossRepoByRepoID bool         // the reference is the target's repo_id (not name)
}

// representativeDeferredFixtures returns fixtures whose payloads DO carry
// repo_id, so self-matches genuinely fire. Some reference the target by name,
// one references the target by the target's repo_id (proving cross-repo repo_id
// references survive the self-exclusion). Identifiers are generic.
func representativeDeferredFixtures() []representativeDeferredFixture {
	// Repo_ids are this system's realistic "repo-<name>" / "repository:r_<id>"
	// shape (surveyed from the fact corpus), where the human-facing name is NOT
	// a substring of the repo_id, so a fact's own name does not self-match the
	// $1 (non-repo_id) arm — the only self-match channel is the repo_id field.
	return []representativeDeferredFixture{
		{
			name: "terraform_app_repo_by_name",
			envelope: facts.Envelope{
				ScopeID: "scope:infra",
				Payload: map[string]any{
					"repo_id":       "repo-infra",
					"artifact_type": "terraform",
					"relative_path": "main.tf",
					"content":       `app_repo = "payments-service"`,
				},
			},
			sourceCatalog: CatalogEntry{RepoID: "repo-infra", Aliases: []string{"repo-infra", "platform-infra"}},
			targetCatalog: CatalogEntry{RepoID: "repo-payments", Aliases: []string{"repo-payments", "payments-service"}},
		},
		{
			// Raw values content emits no evidence (issue #12640), so this
			// fixture carries the structured helm_values bucket; the image
			// repository still embeds the target alias, keeping the
			// cross-repo reference genuine.
			name: "helm_values_by_name",
			envelope: facts.Envelope{
				ScopeID: "scope:charts",
				Payload: map[string]any{
					"repo_id":       "repo-charts",
					"artifact_type": "helm",
					"relative_path": "values.yaml",
					"parsed_file_data": map[string]any{
						"helm_values": []any{
							map[string]any{
								"name":               "values",
								"image_repositories": "ghcr.io/example/billing-service:1.2.3",
							},
						},
					},
				},
			},
			sourceCatalog: CatalogEntry{RepoID: "repo-charts", Aliases: []string{"repo-charts", "helm-charts"}},
			targetCatalog: CatalogEntry{RepoID: "repo-billing", Aliases: []string{"repo-billing", "billing-service"}},
		},
		{
			name: "github_actions_reusable_by_repo_id",
			envelope: facts.Envelope{
				ScopeID: "scope:app",
				Payload: map[string]any{
					"repo_id":       "repo-app",
					"artifact_type": "github_actions_workflow",
					"relative_path": ".github/workflows/ci.yaml",
					// References the TARGET repo by its repo_id (deploy-toolkit), the
					// legitimate cross-repo repo_id reference the self-exclusion must
					// NOT drop. The repo_id is the verbatim org/deploy-toolkit ref the
					// reusable-workflow extractor resolves to the target.
					"content": "jobs:\n  build:\n    uses: org/deploy-toolkit/.github/workflows/deploy.yaml@main\n",
				},
			},
			sourceCatalog:     CatalogEntry{RepoID: "repo-app", Aliases: []string{"repo-app", "edge-app"}},
			targetCatalog:     CatalogEntry{RepoID: "deploy-toolkit", Aliases: []string{"deploy-toolkit"}},
			crossRepoByRepoID: true,
		},
		{
			name: "overlapping_repo_id_prefix_reference",
			envelope: facts.Envelope{
				ScopeID: "scope:app",
				Payload: map[string]any{
					"repo_id":       "github.com/org/app",
					"artifact_type": "github_actions_workflow",
					"relative_path": ".github/workflows/deploy.yaml",
					"content":       "uses: github.com/org/app-config/.github/workflows/deploy.yaml@main",
				},
			},
			sourceCatalog:     CatalogEntry{RepoID: "github.com/org/app", Aliases: []string{"github.com/org/app", "app"}},
			targetCatalog:     CatalogEntry{RepoID: "github.com/org/app-config", Aliases: []string{"github.com/org/app-config"}},
			crossRepoByRepoID: true,
		},
	}
}

// TestDeferredSelfExclusionTruthEquivalence is the issue #3659 eshu-correlation-
// truth gate. Over a representative corpus where every payload carries its own
// repo_id, discovering evidence over the deferred self-exclusion fact load must
// produce EXACTLY the same evidence as discovering over the entire fact corpus —
// no cross-repo edge dropped. The self-exclusion only removes facts whose sole
// match is their own repo_id, which the in-memory matcher already skips, so the
// emitted evidence is unchanged.
func TestDeferredSelfExclusionTruthEquivalence(t *testing.T) {
	t.Parallel()

	fixtures := representativeDeferredFixtures()

	var fullCorpus []facts.Envelope
	var fullCatalog []CatalogEntry
	seenRepo := make(map[string]bool)
	addCatalog := func(entry CatalogEntry) {
		if seenRepo[entry.RepoID] {
			return
		}
		seenRepo[entry.RepoID] = true
		fullCatalog = append(fullCatalog, entry)
	}
	for _, fixture := range fixtures {
		fullCorpus = append(fullCorpus, fixture.envelope)
		addCatalog(fixture.sourceCatalog)
		addCatalog(fixture.targetCatalog)
	}

	// Add a self-referential noise fact: its content references ONLY its own
	// repo_id, so it self-matches the repo_id anchor and must be excluded by the
	// deferred predicate while producing no evidence in the full load. The name
	// (secret-store) is deliberately NOT a substring of the repo_id (repo-vault)
	// so the only self-match channel is the repo_id field.
	fullCorpus = append(fullCorpus, facts.Envelope{
		ScopeID: "scope:vault",
		Payload: map[string]any{
			"repo_id":       "repo-vault",
			"artifact_type": "terraform",
			"relative_path": "main.tf",
			// References only its own repo_id; no other catalog token present.
			"content": `source = "repo-vault//modules/local"`,
		},
	})
	addCatalog(CatalogEntry{RepoID: "repo-vault", Aliases: []string{"repo-vault", "secret-store"}})

	nonRepoID := nonRepoIDAnchorsSim(fullCatalog)
	repoIDValues := CatalogRepoIDValues(fullCatalog)

	var scopedLoad []facts.Envelope
	for _, envelope := range fullCorpus {
		if deferredSelfExclusionSim(t, envelope, nonRepoID, repoIDValues) {
			scopedLoad = append(scopedLoad, envelope)
		}
	}

	// Real scoping: the self-only fact must be dropped, so the scoped load is
	// strictly smaller than the full corpus.
	if len(scopedLoad) >= len(fullCorpus) {
		t.Fatalf("deferred scoped load (%d) did not exclude the self-only fact from the corpus (%d)", len(scopedLoad), len(fullCorpus))
	}

	fullEvidence := DedupeEvidenceFacts(discoverEvidence(t, fullCorpus, fullCatalog))
	scopedEvidence := DedupeEvidenceFacts(discoverEvidence(t, scopedLoad, fullCatalog))

	if !reflect.DeepEqual(canonicalEvidence(fullEvidence), canonicalEvidence(scopedEvidence)) {
		t.Fatalf("deferred scoped evidence != full evidence\nfull:   %v\nscoped: %v",
			canonicalEvidence(fullEvidence), canonicalEvidence(scopedEvidence))
	}
	if len(fullEvidence) == 0 {
		t.Fatal("expected non-empty evidence from the representative corpus")
	}
}

// TestDeferredSelfExclusionKeepsCrossRepoRepoIDReference proves the documented
// superset guarantee: a fact that references ANOTHER repo's repo_id (not the
// fact's own) survives the self-exclusion and is loaded. This is the cross-repo
// edge the issue warns must not be dropped.
func TestDeferredSelfExclusionKeepsCrossRepoRepoIDReference(t *testing.T) {
	t.Parallel()

	var crossFixture representativeDeferredFixture
	for _, fixture := range representativeDeferredFixtures() {
		if fixture.crossRepoByRepoID {
			crossFixture = fixture
			break
		}
	}
	if crossFixture.name == "" {
		t.Fatal("no cross-repo-by-repo_id fixture defined")
	}

	catalog := []CatalogEntry{crossFixture.sourceCatalog, crossFixture.targetCatalog}
	nonRepoID := nonRepoIDAnchorsSim(catalog)
	repoIDValues := CatalogRepoIDValues(catalog)

	if !deferredSelfExclusionSim(t, crossFixture.envelope, nonRepoID, repoIDValues) {
		t.Fatalf("cross-repo repo_id reference %q was dropped by the self-exclusion predicate", crossFixture.name)
	}

	// And it must actually produce a cross-repo edge under discovery.
	evidence := DedupeEvidenceFacts(discoverEvidence(t, []facts.Envelope{crossFixture.envelope}, catalog))
	found := false
	for _, fact := range evidence {
		if fact.TargetRepoID == crossFixture.targetCatalog.RepoID && fact.SourceRepoID == crossFixture.sourceCatalog.RepoID {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected a %s -> %s cross-repo edge, got %v",
			crossFixture.sourceCatalog.RepoID, crossFixture.targetCatalog.RepoID, canonicalEvidence(evidence))
	}
}

// TestDeferredSelfExclusionExcludesPureSelfMatch proves a fact whose ONLY
// matching anchor is its own repo_id is excluded by the deferred predicate (the
// scope-bounding win), and that excluding it drops no evidence (the in-memory
// matcher skips the self-match anyway).
func TestDeferredSelfExclusionExcludesPureSelfMatch(t *testing.T) {
	t.Parallel()

	// repo_id "repo-orders"; name "order-gateway" is NOT a substring of the
	// repo_id, so the only self-match channel is the repo_id field.
	selfEnvelope := facts.Envelope{
		ScopeID: "scope:orders",
		Payload: map[string]any{
			"repo_id":       "repo-orders",
			"artifact_type": "terraform",
			"relative_path": "main.tf",
			"content":       `tags = { repo = "repo-orders" }`,
		},
	}
	catalog := []CatalogEntry{
		{RepoID: "repo-orders", Aliases: []string{"repo-orders", "order-gateway"}},
	}

	nonRepoID := nonRepoIDAnchorsSim(catalog)
	repoIDValues := CatalogRepoIDValues(catalog)

	if deferredSelfExclusionSim(t, selfEnvelope, nonRepoID, repoIDValues) {
		t.Fatal("pure self-match fact was loaded; the self-exclusion predicate is not bounding the load")
	}

	// Truth-equivalence: discovering over the self-fact produces no evidence,
	// so excluding it loses nothing.
	evidence := DedupeEvidenceFacts(discoverEvidence(t, []facts.Envelope{selfEnvelope}, catalog))
	if len(evidence) != 0 {
		t.Fatalf("pure self-match fact produced evidence %v; self-exclusion would have dropped it", canonicalEvidence(evidence))
	}
}

// TestDeferredSelfExclusionKeepsPrefixCollidingTargetRepoID is the regression
// gate for the PR #3668 P2 bot finding: when a fact's OWN repo_id is a
// PREFIX/substring of ANOTHER repo's repo_id, the deferred self-exclusion must
// still load the fact when it references that longer repo_id by its full value.
//
// The earlier blind-replace implementation
// (replace(payload, own_repo_id, "")) corrupted the target reference: stripping
// "github.com/org/app" from "github.com/org/app-config" left "-config", so the
// "%github.com/org/app-config%" term never matched and the cross-repo edge was
// dropped — a truth-equivalence violation, because full-corpus DiscoverEvidence
// only skips the EXACT self entry. The EXISTS(value <> own) test compares whole
// repo_id values, so the longer repo_id is a distinct value and still matches.
func TestDeferredSelfExclusionKeepsPrefixCollidingTargetRepoID(t *testing.T) {
	t.Parallel()

	// Source repo_id is a strict prefix of the target repo_id.
	sourceRepoID := "github.com/org/app"
	targetRepoID := "github.com/org/app-config"

	// Source references the target ONLY by the target's full repo_id, not by any
	// name/slug alias.
	envelope := facts.Envelope{
		ScopeID: "scope:app",
		Payload: map[string]any{
			"repo_id":       sourceRepoID,
			"artifact_type": "terraform",
			"relative_path": "main.tf",
			"content":       `app_repo = "github.com/org/app-config"`,
		},
	}
	catalog := []CatalogEntry{
		// Target has only its repo_id alias, so the $1 (name/slug) arm cannot
		// cover it — the load relies entirely on the $2 repo_id arm.
		{RepoID: targetRepoID, Aliases: []string{targetRepoID}},
		{RepoID: sourceRepoID, Aliases: []string{sourceRepoID, "edge-app"}},
	}

	nonRepoID := nonRepoIDAnchorsSim(catalog)
	repoIDValues := CatalogRepoIDValues(catalog)

	// The deferred predicate MUST load this fact — the target repo_id
	// (github.com/org/app-config) is a distinct value from the source repo_id
	// (github.com/org/app) and is a literal substring of the payload.
	if !deferredSelfExclusionSim(t, envelope, nonRepoID, repoIDValues) {
		t.Fatalf("prefix-colliding cross-repo reference %q -> %q was DROPPED by the self-exclusion predicate; the blind-replace truth-equivalence bug is present",
			sourceRepoID, targetRepoID)
	}

	// Truth-equivalence: full-corpus discovery DOES match the edge, so the
	// deferred load must not have dropped it.
	fullEvidence := DedupeEvidenceFacts(discoverEvidence(t, []facts.Envelope{envelope}, catalog))
	foundTarget := false
	for _, fact := range fullEvidence {
		if fact.TargetRepoID == targetRepoID && fact.SourceRepoID == sourceRepoID {
			foundTarget = true
			break
		}
	}
	if !foundTarget {
		t.Fatalf("full-corpus discovery did not produce the %s -> %s edge, fixture is not exercising the bug; evidence=%v",
			sourceRepoID, targetRepoID, canonicalEvidence(fullEvidence))
	}

	// And the source fact's OWN repo_id (the prefix) must NOT be the reason it
	// loads: a fact that references ONLY its own prefix repo_id is still excluded.
	selfOnly := facts.Envelope{
		ScopeID: "scope:app",
		Payload: map[string]any{
			"repo_id":       sourceRepoID,
			"artifact_type": "terraform",
			"relative_path": "main.tf",
			"content":       `tags = { repo = "github.com/org/app" }`,
		},
	}
	if deferredSelfExclusionSim(t, selfOnly, nonRepoID, repoIDValues) {
		t.Fatal("a fact referencing only its own prefix repo_id was loaded; the self-exclusion is over-loading")
	}
}
