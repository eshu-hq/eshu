// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package containerimageretention

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"
)

var whitespace = regexp.MustCompile(`\s+`)

func normalized(statement string) string {
	return strings.ToLower(whitespace.ReplaceAllString(strings.TrimSpace(statement), " "))
}

func allStatements() map[string]string {
	return map[string]string{
		"census":          censusSetsQuery,
		"try lock":        tryLockQuery,
		"classify":        classifyQuery,
		"delete supports": deleteSupportsQuery,
		"delete sets":     deleteSetsQuery,
		"settle":          settleQuery,
	}
}

func TestDeleteStatementsReassertActiveLastAndGracePredicates(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name      string
		statement string
		want      []string
	}{
		{
			name:      "delete supports",
			statement: deleteSupportsQuery,
			want: []string{
				"picked as materialized (",
				"s.created_at < now() - ($2::bigint * interval '1 microsecond')",
				"not exists ( select 1 from container_image_identity_scope_state st where st.active_set_id = s.set_id )",
				"not exists ( select 1 from container_image_identity_scope_state st where st.last_set_id = s.set_id )",
				"limit $3",
				"for update of sup skip locked )",
				"delete from container_image_identity_supports sup using picked p",
			},
		},
		{
			name:      "delete sets",
			statement: deleteSetsQuery,
			want: []string{
				"picked as materialized (",
				"s.created_at < now() - ($2::bigint * interval '1 microsecond')",
				"not exists ( select 1 from container_image_identity_scope_state st where st.active_set_id = s.set_id )",
				"not exists ( select 1 from container_image_identity_scope_state st where st.last_set_id = s.set_id )",
				"not exists ( select 1 from container_image_identity_supports sup where sup.set_id = s.set_id )",
				"for update of s skip locked )",
				"delete from container_image_identity_support_sets s using picked p",
			},
		},
	} {
		stmt := normalized(tc.statement)
		if !strings.HasPrefix(strings.TrimPrefix(stmt, "-- "), "container image support retention:") {
			t.Errorf("%s lacks marker comment: %.60s", tc.name, stmt)
		}
		for _, want := range tc.want {
			if !strings.Contains(stmt, want) {
				t.Errorf("%s missing %q:\n%s", tc.name, want, stmt)
			}
		}
		if strings.Contains(stmt, "returning") {
			t.Errorf("%s returns rows; batch counts rows affected", tc.name)
		}
	}
}

func TestEveryRowLockIsSkipLockedInsideMaterializedCTE(t *testing.T) {
	t.Parallel()

	lockers := map[string]bool{
		"classify":        true,
		"delete supports": true,
		"delete sets":     true,
	}
	for name, statement := range allStatements() {
		text := normalized(statement)
		locks := strings.Count(text, "for update")
		if got := strings.Count(text, "skip locked"); got != locks {
			t.Errorf("%s has %d FOR UPDATE locks and %d SKIP LOCKED: every row lock must skip locked", name, locks, got)
		}
		if strings.Contains(text, "nowait") || strings.Contains(text, "for share") || strings.Contains(text, "for no key update") {
			t.Errorf("%s takes forbidden lock mode", name)
		}
		if lockers[name] {
			if locks == 0 || !strings.Contains(text, "as materialized (") {
				t.Errorf("%s must lock rows FOR UPDATE SKIP LOCKED inside a MATERIALIZED CTE", name)
			}
		} else if locks > 0 {
			t.Errorf("%s must not take row locks", name)
		}
	}
}

func TestRetentionConstantsAndLockClass(t *testing.T) {
	t.Parallel()

	if LockClass != 12152 {
		t.Fatalf("LockClass = %d, want 12152", LockClass)
	}
	if !strings.Contains(tryLockQuery, "pg_try_advisory_xact_lock(12152,") {
		t.Fatalf("tryLockQuery must carry literal advisory lock class 12152:\n%s", tryLockQuery)
	}
	if lockTimeoutSetting != "500ms" {
		t.Fatalf("lockTimeoutSetting = %q, want 500ms", lockTimeoutSetting)
	}
	if BatchRows != 10_000 {
		t.Fatalf("BatchRows = %d, want 10000", BatchRows)
	}
	if DefaultGraceWindow != time.Hour {
		t.Fatalf("DefaultGraceWindow = %v, want 1h", DefaultGraceWindow)
	}
}

func TestLockClassUniqueAcrossModule(t *testing.T) {
	t.Parallel()

	_, selfFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	ownDir := filepath.Dir(selfFile)
	goRoot := filepath.Clean(filepath.Join(ownDir, "..", "..", "..", "..", ".."))
	if _, err := os.Stat(filepath.Join(goRoot, "go.mod")); err != nil {
		t.Fatalf("locate go.mod from %s: %v", ownDir, err)
	}

	advisoryRe := regexp.MustCompile(`pg_(?:try_)?advisory(?:_xact)?_lock(?:_shared)?\s*\(\s*([0-9]+)\s*,`)
	ownHits := 0
	err := filepath.WalkDir(goRoot, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			if d.Name() == "vendor" || d.Name() == "testdata" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".sql") && (!strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go")) {
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for _, match := range advisoryRe.FindAllStringSubmatch(string(raw), -1) {
			if match[1] != "12152" {
				continue
			}
			if filepath.Dir(path) != ownDir {
				t.Errorf("advisory lock class 12152 reused outside retention/containerimage at %s", path)
			} else {
				ownHits++
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk module %s: %v", goRoot, err)
	}
	if ownHits < 1 {
		t.Fatalf("expected at least 1 literal advisory lock site for class 12152 in %s, got %d", ownDir, ownHits)
	}
}
