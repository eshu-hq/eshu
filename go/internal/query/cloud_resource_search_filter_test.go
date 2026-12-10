// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"database/sql/driver"
	"io"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/migrations"
)

type recordedSQLCall struct {
	query string
	args  []any
}

// stampGateQueuedResult answers the #12438 stamp-marker probe
// (graph_node_owner_backfill_state EXISTS) that SummarizeCloudResources runs
// once per request before choosing the stamped or legacy summary builder.
// Queued-connector summary tests must place it in their FIFO responses at
// the probe's position (first on the grouped path, after the repo-match
// reads on the owning-repo path).
func stampGateQueuedResult(complete bool) queuedSQLResult {
	return queuedSQLResult{cols: []string{"exists"}, rows: [][]driver.Value{{complete}}}
}

// isStampGateProbe reports whether query is the stamp-marker probe, for
// recording-connector respond funcs that route on query text.
func isStampGateProbe(query string) bool {
	return strings.Contains(query, "graph_node_owner_backfill_state")
}

type recordingSQLConnector struct {
	calls   *[]recordedSQLCall
	respond func(query string, args []any) queuedSQLResult
}

func (c *recordingSQLConnector) Connect(context.Context) (driver.Conn, error) {
	return &recordingSQLConn{calls: c.calls, respond: c.respond}, nil
}

func (c *recordingSQLConnector) Driver() driver.Driver { return nil }

type recordingSQLConn struct {
	calls   *[]recordedSQLCall
	respond func(query string, args []any) queuedSQLResult
}

func (c *recordingSQLConn) Prepare(string) (driver.Stmt, error)      { return nil, nil }
func (c *recordingSQLConn) Close() error                             { return nil }
func (c *recordingSQLConn) Begin() (driver.Tx, error)                { return nil, nil }
func (c *recordingSQLConn) CheckNamedValue(*driver.NamedValue) error { return nil }

func (c *recordingSQLConn) QueryContext(_ context.Context, query string, named []driver.NamedValue) (driver.Rows, error) {
	args := make([]any, len(named))
	for i, nv := range named {
		args[i] = nv.Value
	}
	*c.calls = append(*c.calls, recordedSQLCall{query: query, args: args})
	if c.respond == nil {
		return &queuedSQLRows{}, nil
	}
	res := c.respond(query, args)
	return &queuedSQLRows{cols: res.cols, rows: res.rows}, nil
}

func TestCloudResourceQueryFilterLikePrefilterAndEscaping(t *testing.T) {
	t.Parallel()

	rawQuery := `100%_Prod\Box`
	wantLikeArg := `%100\%\_prod\\box%`

	listSQL, listArgs := buildCloudResourceIdentityListQueryWithMatches(CloudResourceListPageFilter{
		Query:     rawQuery,
		Limit:     10,
		AllScopes: true,
	}, cloudResourceFactMatches{})
	sumSQL, sumArgs := buildCloudResourceSummaryQueryWithMatches(CloudResourceSummaryFilter{
		GroupBy:   "resource_type",
		Query:     rawQuery,
		Limit:     10,
		AllScopes: true,
	}, cloudResourceFactMatches{})

	for _, tc := range []struct {
		name string
		sql  string
		args []any
	}{
		{"list", listSQL, listArgs},
		{"summary", sumSQL, sumArgs},
	} {
		for _, want := range []string{
			`LIKE $`,
			`ESCAPE '\'`,
			migrations.CloudResourceOwnerSearchPartialWhereSQL("owner."),
			migrations.CloudResourceOwnerSearchTextSQL("owner."),
			`strpos(lower(COALESCE(owner.winning_row->>'name', '')), lower(`,
			`strpos(lower(owner.uid), lower(`,
			`strpos(lower(COALESCE(owner.winning_row->>'arn', '')), lower(`,
			`strpos(lower(COALESCE(owner.winning_row->>'resource_type', '')), lower(`,
			`strpos(lower(COALESCE(owner.winning_row->>'service_name', '')), lower(`,
			`strpos(lower(COALESCE(owner.winning_row->>'service_kind', '')), lower(`,
			`strpos(lower(COALESCE(owner.winning_row->>'region', '')), lower(`,
			`strpos(lower(COALESCE(owner.winning_row->>'account_id', '')), lower(`,
			`strpos(lower(COALESCE(owner.winning_row->>'state', '')), lower(`,
		} {
			if !strings.Contains(tc.sql, want) {
				t.Errorf("%s SQL missing %q:\n%s", tc.name, want, tc.sql)
			}
		}
		if got := strings.Count(tc.sql, "strpos("); got != 9 {
			t.Errorf("%s strpos( count = %d, want 9:\n%s", tc.name, got, tc.sql)
		}
		likeIdx := strings.Index(tc.sql, `ESCAPE '\'`)
		strposIdx := strings.Index(tc.sql, `strpos(`)
		if likeIdx < 0 || strposIdx < 0 || likeIdx > strposIdx {
			t.Errorf("%s LIKE prefilter must precede exact strpos check:\n%s", tc.name, tc.sql)
		}
		var sawLike, sawRaw bool
		for _, a := range tc.args {
			if s, ok := a.(string); ok {
				if s == wantLikeArg {
					sawLike = true
				}
				if s == rawQuery {
					sawRaw = true
				}
			}
		}
		if !sawLike || !sawRaw {
			t.Errorf("%s args = %#v, want escaped LIKE %q and raw %q", tc.name, tc.args, wantLikeArg, rawQuery)
		}
	}
	_ = io.EOF
}
