// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package migrations

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// goldenBootstrapDefinitionsDigest pins BootstrapDefinitions(). It is sha256
// over "Name|Path|sha256(SQL)\n" per definition, in BootstrapDefinitions()
// order. The migration tracker keys applied migrations by path + variant +
// checksum_sha256 (schema_bootstrap_lock.go), so any drift here means an
// existing deployment's bootstrap would try to re-apply or diverge on
// already-applied migrations. A change to this constant must be justified by
// an intentional migration edit, never by a refactor alone.
//
// Wave 2A (v1.0 squash, Option A): the pre-squash 598-file sequence
// (001..559 at base commit 5a383a71e4, archive tag
// archive/pre-v1-migrations-597) was squashed into the three baselines
// 001_baseline.sql / 002_baseline_public_only.sql /
// 003_kubernetes_live_object_ownership_current.sql (renamed from 558).
// The per-migration accretion history that used to live here is preserved
// in git history at the archive tag.
const (
	goldenBootstrapDefinitionsDigest = "e01193cc56e683e6eb6902f277f9606f502628153d1989a52a35882e4f1e95b6"
	goldenBootstrapDefinitionsCount  = 3
)

func TestBootstrapDefinitionsMatchesPreRefactorGolden(t *testing.T) {
	defs := BootstrapDefinitions()
	if len(defs) != goldenBootstrapDefinitionsCount {
		t.Fatalf("BootstrapDefinitions() count = %d, want %d", len(defs), goldenBootstrapDefinitionsCount)
	}
	h := sha256.New()
	for _, def := range defs {
		sqlSum := sha256.Sum256([]byte(def.SQL))
		fmt.Fprintf(h, "%s|%s|%s\n", def.Name, def.Path, hex.EncodeToString(sqlSum[:]))
	}
	got := hex.EncodeToString(h.Sum(nil))
	if got != goldenBootstrapDefinitionsDigest {
		t.Fatalf("BootstrapDefinitions() digest = %s, want %s (Name/Path/SQL/order must stay byte-identical)",
			got, goldenBootstrapDefinitionsDigest)
	}
}

// TestBootstrapDefinitionsHaveUniqueSequenceNumbers keeps recent migrations
// from claiming the same ordering slot after concurrent PRs merge. Older
// migrations intentionally reuse several slots, so the guard starts at 100.
func TestBootstrapDefinitionsHaveUniqueSequenceNumbers(t *testing.T) {
	seen := make(map[int]string)
	for _, def := range BootstrapDefinitions() {
		filename := path.Base(def.Path)
		parts := strings.SplitN(filename, "_", 2)
		if len(parts) != 2 {
			t.Fatalf("migration %q has no sequence prefix", filename)
		}
		sequence, err := strconv.Atoi(parts[0])
		if err != nil || sequence < 100 {
			continue
		}
		if previous, exists := seen[sequence]; exists {
			t.Fatalf("migration sequence %d is shared by %q and %q", sequence, previous, filename)
		}
		seen[sequence] = filename
	}
}

// TestBootstrapDefinitionsExcludesNonSQLFiles guards the embed pattern: only
// *.sql files may become definitions. embed.go itself, doc.go and README.md must
// never appear.
func TestBootstrapDefinitionsExcludesNonSQLFiles(t *testing.T) {
	for _, def := range BootstrapDefinitions() {
		if def.Name == "" {
			t.Fatalf("definition with empty name for path %q", def.Path)
		}
	}
	for _, name := range []string{"embed", "doc", "README", "AGENTS"} {
		for _, def := range BootstrapDefinitions() {
			if def.Name == name {
				t.Fatalf("non-SQL file %q leaked into BootstrapDefinitions()", name)
			}
		}
	}
}

// baselineSQLForTest returns the joined v1 baseline SQL (001+002+003).
func baselineSQLForTest() string {
	var sb strings.Builder
	for _, def := range BootstrapDefinitions() {
		sb.WriteString(def.SQL)
		sb.WriteByte('\n')
	}
	return sb.String()
}

// baselineStatementsForTest returns the non-PublicOnly baseline statements.
func baselineStatementsForTest() []string {
	var out []string
	for _, def := range BootstrapDefinitions() {
		if !def.PublicOnly {
			out = append(out, def.SQL)
		}
	}
	return out
}

// containsSQLForTest is strings.Contains over case/whitespace-normalized
// SQL: baseline dump form differs from migration-era form in type casing
// and line wrapping, which presence assertions should not pin.
func containsSQLForTest(s, substr string) bool {
	normalize := func(x string) string {
		return strings.Join(strings.Fields(strings.ToLower(x)), " ")
	}
	return strings.Contains(normalize(s), normalize(substr))
}

var (
	sqlLineCommentPattern = regexp.MustCompile(`(?m)--[^\n]*$`)
	sqlWhitespacePattern  = regexp.MustCompile(`\s+`)
)
