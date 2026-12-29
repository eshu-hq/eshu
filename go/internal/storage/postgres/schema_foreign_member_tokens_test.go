// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"strings"
	"testing"
)

// foreignMemberTokensBodySHA256 pins the body of the shipped token function
// (#10643 PR 2, function v4; #10643 (retired evidence record)). The
// body is never altered after release: a change is a new versioned function,
// a new index, and a new migration, proven again with the F1 shape matrix and
// a whole-fixture identity scan. Do not update this digest to make a test
// pass.
const foreignMemberTokensBodySHA256 = "db39c3bcbd8aaec6f4be881b0773b0c616556a3376b8bc40a235ed6bf1849363"

// foreignMemberTokensBody returns the text between the function's dollar
// quotes, exactly what PostgreSQL stores in pg_proc.prosrc.
func foreignMemberTokensBody(t *testing.T, ddl string) string {
	t.Helper()
	start := strings.Index(ddl, "AS $$")
	end := strings.LastIndex(ddl, "$$;")
	if start < 0 || end <= start {
		t.Fatalf("token function DDL has no $$ body:\n%s", ddl)
	}
	return ddl[start+len("AS $$") : end]
}

// migrationSQLByName returns the embedded migration named name, or fails.
func migrationSQLByName(t *testing.T, name string) (path, sql string) {
	t.Helper()
	for _, def := range BootstrapDefinitions() {
		if def.Name == name {
			return def.Path, def.SQL
		}
	}
	t.Fatalf("no embedded migration named %q", name)
	return "", ""
}

// TestForeignMemberTokensFunctionIsTheFrozenV4 pins the function's name,
// signature, attributes and body digest.
func TestForeignMemberTokensFunctionIsTheFrozenV4(t *testing.T) {
	t.Parallel()

	ddl := supplyChainImpactForeignMemberTokensFunctionSQL
	header := "CREATE OR REPLACE FUNCTION " + SupplyChainImpactForeignMemberTokensFunction +
		"(p_fact_id text, p_payload jsonb) RETURNS text[]\nLANGUAGE sql IMMUTABLE STRICT PARALLEL SAFE AS $$"
	if !strings.HasPrefix(strings.TrimSpace(ddl), header) {
		t.Fatalf("token function DDL does not open with %q:\n%s", header, ddl)
	}
	// The Go lookup tokens (HolderMemberTokens) bucket by the same alphabet.
	if want := "strpos('" + holderMemberTokenAlphabet + "', right(p_fact_id, 1))"; strings.Count(ddl, want) != 3 {
		t.Fatalf("token function DDL must bucket with %q in each of its 3 branches", want)
	}
	// Arbiter ruling 10643m: every branch tokenizes a string only up to
	// HolderMemberTokenMaxBytes bytes, so no stored value can make a GIN
	// entry exceed its 2,712-byte limit and fail the finding insert.
	limit := strconv.Itoa(HolderMemberTokenMaxBytes)
	for _, guard := range []string{
		"AND octet_length(e #>> '{}') <= " + limit + "\n",
		"WHERE octet_length(k) <= " + limit + "\n",
		"CASE WHEN octet_length(z.s) <= " + limit + "\n",
	} {
		if strings.Count(ddl, guard) != 1 {
			t.Fatalf("token function DDL must carry the length guard %q once", guard)
		}
	}
	if strings.Count(ddl, "octet_length(") != 3 {
		t.Fatalf("token function DDL must hold exactly 3 octet_length guards, one per branch")
	}
	sum := sha256.Sum256([]byte(foreignMemberTokensBody(t, ddl)))
	if got := hex.EncodeToString(sum[:]); got != foreignMemberTokensBodySHA256 {
		t.Fatalf("token function body sha256 = %s, want the frozen v4 %s", got, foreignMemberTokensBodySHA256)
	}
}
