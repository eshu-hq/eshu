// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationship

import (
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/relationships"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
)

// TestRestrictedFenceSQLReusesMaterializedBlockingCTE pins the #13039 shape:
// blocking is computed once in a MATERIALIZED CTE using
// incompleteScopeRelationshipGenerationsPredicate, and fence derives complete
// via NOT EXISTS (SELECT 1 FROM blocking) without repeating the incomplete
// scope predicate or re-scanning ingestion_scopes. Both the plain and
// fingerprinted statements must share this exact single-evaluation shape.
func TestRestrictedFenceSQLReusesMaterializedBlockingCTE(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name      string
		query     string
		fragments []string
	}{
		{
			name:  "plain",
			query: listResolvedByReposWithRestrictedFenceSQL,
			fragments: []string{
				"blocking AS MATERIALIZED (",
				"fence AS MATERIALIZED (",
				"SELECT NOT EXISTS (SELECT 1 FROM blocking) AS complete,",
				"(SELECT COALESCE(array_agg(scope_id ORDER BY scope_id), '{}') FROM blocking) AS blocking",
				"SELECT fence.complete, fence.blocking,",
			},
		},
		{
			name:  "fingerprinted",
			query: listResolvedByReposWithRestrictedFenceAndFingerprintSQL,
			fragments: []string{
				"blocking AS MATERIALIZED (",
				"fence AS MATERIALIZED (",
				"SELECT NOT EXISTS (SELECT 1 FROM blocking) AS complete,",
				"(SELECT COALESCE(array_agg(scope_id ORDER BY scope_id), '{}') FROM blocking) AS blocking",
				"SELECT fence.complete, fence.blocking, input_fingerprint.value,",
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := strings.Count(tc.query, ";"); got != 0 {
				t.Fatalf("%s query has %d statement separators, want 0", tc.name, got)
			}
			if got := strings.Count(tc.query, incompleteScopeRelationshipGenerationsPredicate); got != 1 {
				t.Fatalf("%s query embeds incompleteScopeRelationshipGenerationsPredicate %d times, want 1 (inside blocking CTE only)", tc.name, got)
			}
			if got := strings.Count(tc.query, "FROM ingestion_scopes AS s"); got != 1 {
				t.Fatalf("%s query scans ingestion_scopes %d times, want 1 (inside blocking CTE only)", tc.name, got)
			}
			for _, frag := range tc.fragments {
				if !strings.Contains(tc.query, frag) {
					t.Errorf("%s query missing %q:\n%s", tc.name, frag, tc.query)
				}
			}
		})
	}
}

func TestScanRestrictedFencedResolvedRows(t *testing.T) {
	t.Parallel()

	t.Run("empty_result_errors", func(t *testing.T) {
		t.Parallel()
		_, _, complete, err := scanRestrictedFencedResolvedRows(&restrictedFenceFakeRows{}, nil)
		if !errors.Is(err, errCorpusFencedResolvedNoRows) || complete {
			t.Fatalf("scan(empty) = (complete=%v, err=%v), want (false, errCorpusFencedResolvedNoRows)", complete, err)
		}
	})

	t.Run("complete_zero_blocking_with_rows", func(t *testing.T) {
		t.Parallel()
		var fp string
		rows := &restrictedFenceFakeRows{rows: [][]any{{
			true,
			array.StringArray{},
			"fp-1",
			sql.NullString{String: "repo-b", Valid: true},
			sql.NullString{String: "repo-a", Valid: true},
			sql.NullString{String: "repo-b", Valid: true},
			sql.NullString{String: "repo-a", Valid: true},
			sql.NullString{String: string(relationships.RelDeploysFrom), Valid: true},
			0.95, 2, "argo", string(relationships.ResolutionSourceInferred), []byte(`{"k":"v"}`),
		}}}
		got, blocking, complete, err := scanRestrictedFencedResolvedRows(rows, &fp)
		if err != nil || !complete || len(blocking) != 0 || fp != "fp-1" || len(got) != 1 {
			t.Fatalf("scan = (len=%d, blocking=%v, complete=%v, fp=%q, err=%v)", len(got), blocking, complete, fp, err)
		}
		if got[0].SourceRepoID != "repo-b" || got[0].TargetRepoID != "repo-a" || got[0].Details["k"] != "v" {
			t.Fatalf("row = %#v, want repo-b -> repo-a with details", got[0])
		}
	})

	t.Run("complete_zero_blocking_null_filler", func(t *testing.T) {
		t.Parallel()
		rows := &restrictedFenceFakeRows{rows: [][]any{{
			true,
			array.StringArray{},
			sql.NullString{},
			sql.NullString{},
			sql.NullString{},
			sql.NullString{},
			sql.NullString{},
			0.0, 0, "", "", []byte(nil),
		}}}
		got, blocking, complete, err := scanRestrictedFencedResolvedRows(rows, nil)
		if err != nil || !complete || len(blocking) != 0 || len(got) != 0 {
			t.Fatalf("scan(filler) = (len=%d, blocking=%v, complete=%v, err=%v), want (0, [], true, nil)", len(got), blocking, complete, err)
		}
	})

	t.Run("incomplete_with_blocking_scopes", func(t *testing.T) {
		t.Parallel()
		rows := &restrictedFenceFakeRows{rows: [][]any{{
			false,
			array.StringArray{"scope-busy", "scope-producer"},
			sql.NullString{},
			sql.NullString{},
			sql.NullString{},
			sql.NullString{},
			sql.NullString{},
			0.0, 0, "", "", []byte(nil),
		}}}
		got, blocking, complete, err := scanRestrictedFencedResolvedRows(rows, nil)
		if err != nil || complete || got != nil || !slices.Equal(blocking, []string{"scope-busy", "scope-producer"}) {
			t.Fatalf("scan(blocked) = (rows=%v, blocking=%v, complete=%v, err=%v)", got, blocking, complete, err)
		}
	})
}

type restrictedFenceFakeRows struct {
	rows [][]any
	idx  int
}

func (r *restrictedFenceFakeRows) Next() bool {
	if r.idx >= len(r.rows) {
		return false
	}
	r.idx++
	return true
}

func (r *restrictedFenceFakeRows) Scan(dest ...any) error {
	row := r.rows[r.idx-1]
	if len(dest) != len(row) {
		return fmt.Errorf("scan dest len %d != row len %d", len(dest), len(row))
	}
	for i := range dest {
		switch target := dest[i].(type) {
		case *bool:
			*target = row[i].(bool)
		case *array.StringArray:
			*target = slices.Clone(row[i].(array.StringArray))
		case *string:
			*target = row[i].(string)
		case *sql.NullString:
			*target = row[i].(sql.NullString)
		case *float64:
			*target = row[i].(float64)
		case *int:
			*target = row[i].(int)
		case *[]byte:
			*target = row[i].([]byte)
		default:
			return fmt.Errorf("unsupported dest %T", dest[i])
		}
	}
	return nil
}

func (r *restrictedFenceFakeRows) Err() error   { return nil }
func (r *restrictedFenceFakeRows) Close() error { return nil }
