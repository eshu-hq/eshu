// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package fanout_test

import (
	"slices"
	"strconv"
	"strings"
	"testing"

	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	supplyfanout "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/fanout"
)

// memberTokenBuckets is the bucket count the SQL token function can emit:
// strpos over the 16 lower-case hex digits gives 1 to 16, and 0 for any
// other last character of the fact id.
const memberTokenBuckets = 17

// TestHolderMemberTokensPartitionTheBuckets proves the lookup tokens of a
// ranged read cover every (bucket, id) pair exactly once over its statements,
// for the shipped 16 ranges and for other counts, so the token arms partition
// the foreign rows whatever the range count. With 16 statements, statement 1
// carries buckets 0 and 1 and statement k carries bucket k.
func TestHolderMemberTokensPartitionTheBuckets(t *testing.T) {
	t.Parallel()

	ids := []string{"GHSA-aaaa-bbbb-cccc", "GHSA:colon:id", "2:X"}
	for _, statements := range []int{len(supplychaincore.HolderKeyRanges()), 1, 3, 17, 40} {
		seen := map[string]int{}
		for i := 0; i < statements; i++ {
			for _, token := range supplyfanout.HolderMemberTokens(ids, i, statements) {
				seen[token]++
			}
		}
		for bucket := 0; bucket < memberTokenBuckets; bucket++ {
			for _, id := range ids {
				token := strconv.Itoa(bucket) + ":" + id
				if seen[token] != 1 {
					t.Fatalf("statements=%d: token %q carried by %d statements, want exactly 1", statements, token, seen[token])
				}
				delete(seen, token)
			}
		}
		if len(seen) != 0 {
			t.Fatalf("statements=%d: unexpected tokens %v", statements, seen)
		}
	}

	ranges := len(supplychaincore.HolderKeyRanges())
	first := supplyfanout.HolderMemberTokens([]string{"X"}, 0, ranges)
	slices.Sort(first)
	if want := []string{"0:X", "1:X"}; !slices.Equal(first, want) {
		t.Fatalf("statement 1 tokens = %v, want %v (bucket 0 rides in statement 1)", first, want)
	}
	for i := 1; i < ranges; i++ {
		got := supplyfanout.HolderMemberTokens([]string{"X"}, i, ranges)
		if want := []string{strconv.Itoa(i+1) + ":X"}; !slices.Equal(got, want) {
			t.Fatalf("statement %d tokens = %v, want %v", i+1, got, want)
		}
	}
	if got := supplyfanout.HolderMemberTokens(nil, 0, ranges); len(got) != 0 {
		t.Fatalf("no lookup ids gave tokens %v, want none", got)
	}
}

// keyRangeTokenArm returns the token arm predicate the shipped statement must
// carry, with its parameter.
func keyRangeTokenArm(param string) string {
	return postgres.SupplyChainImpactForeignMemberTokensFunction + "(support.fact_id, support.payload) && " + param + "::text[]"
}

// TestHolderKeyRangeStatementsCarryTheTokenArm derives the arm structure
// from the shipped statement constants (#10643): the bounded statement carries
// only the foreign-member token bucket arm ($1), while the open statement
// carries the WITH RECURSIVE loose index scan cve_pairs + advisory_pairs once
// ($1) plus its foreign-member token bucket arm ($3). Neither carries a
// fact_id bound (the bucket partitions tokens, and loose index scan jumps
// directly across distinct (scope_id, generation_id) pairs).
func TestHolderKeyRangeStatementsCarryTheTokenArm(t *testing.T) {
	t.Parallel()

	bounded := supplyfanout.FindSupplyChainImpactHolderKeyRangeQuery
	if !strings.Contains(bounded, keyRangeTokenArm("$1")) {
		t.Fatalf("bounded statement lacks %q:\n%s", keyRangeTokenArm("$1"), bounded)
	}
	for _, banned := range []string{"support.fact_id >=", "support.fact_id <", "cve_pairs", "advisory_pairs", "advisory_group_members"} {
		if strings.Contains(bounded, banned) {
			t.Fatalf("bounded statement carries unexpected %q:\n%s", banned, bounded)
		}
	}

	open := supplyfanout.FindSupplyChainImpactHolderOpenKeyRangeQuery
	for _, want := range []string{
		"WITH RECURSIVE",
		"cve_pairs(cve_id, scope_id, generation_id)",
		"advisory_pairs(advisory_id, scope_id, generation_id)",
		keyRangeTokenArm("$3"),
	} {
		if !strings.Contains(open, want) {
			t.Fatalf("open statement lacks %q:\n%s", want, open)
		}
	}
	for _, banned := range []string{"support.fact_id >=", "support.fact_id <", "advisory_group_members"} {
		if strings.Contains(open, banned) {
			t.Fatalf("open statement carries unexpected %q:\n%s", banned, open)
		}
	}
}

// TestHolderLookupExceedsTokenBytesCountsBytes is the reader half of arbiter
// ruling 10643m: a lookup set falls back to the shipped statement exactly when
// one of its ids is over HolderMemberTokenMaxBytes bytes, the bound the token
// function applies with octet_length. Bytes, not characters: 512 two-byte
// characters fit, 513 do not, and 256 four-byte characters fit.
func TestHolderLookupExceedsTokenBytesCountsBytes(t *testing.T) {
	t.Parallel()

	ascii := strings.Repeat("a", supplyfanout.HolderMemberTokenMaxBytes)
	for _, tc := range []struct {
		name string
		ids  []string
		want bool
	}{
		{"none", nil, false},
		{"short alias", []string{"GHSA-aaaa-bbbb-cccc"}, false},
		{"1,024 ASCII bytes", []string{ascii}, false},
		{"1,025 ASCII bytes", []string{ascii + "a"}, true},
		{"512 two-byte characters (1,024 bytes)", []string{strings.Repeat("é", 512)}, false},
		{"513 two-byte characters (1,026 bytes)", []string{strings.Repeat("é", 513)}, true},
		{"256 four-byte characters (1,024 bytes)", []string{strings.Repeat("𝄞", 256)}, false},
		{"1,024 two-byte characters (2,048 bytes)", []string{strings.Repeat("é", 1024)}, true},
		{"mixed: one long id among short ones", []string{"CVE-2026-1", ascii + "a", "GHSA-x"}, true},
	} {
		if got := supplyfanout.HolderLookupExceedsTokenBytes(tc.ids); got != tc.want {
			t.Fatalf("%s: HolderLookupExceedsTokenBytes = %t, want %t", tc.name, got, tc.want)
		}
	}
}
