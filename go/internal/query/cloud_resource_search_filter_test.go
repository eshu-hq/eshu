// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
	ownerstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/graph/owner"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/migrations"
)

type recordedSQLCall struct {
	query string
	args  []any
}

// stampGateQueuedResult answers the #12444 origin-inputs marker probe
// (graph_node_owner_backfill_state EXISTS) that SummarizeCloudResources runs
// once per request before choosing the origin-stamped or stamped summary
// builder. Queued-connector summary tests must place it in their FIFO
// responses at the probe's position (first on the grouped path).
func stampGateQueuedResult(complete bool) queuedSQLResult {
	return queuedSQLResult{cols: []string{"exists"}, rows: [][]driver.Value{{complete}}}
}

// isStampGateProbe reports whether query is the origin-inputs marker probe,
// for recording-connector respond funcs that route on query text.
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
			migrations.CloudResourceOwnerAttrsTextSQL("owner."),
			`jsonb_each_text(owner.winning_row->'attributes')`,
			`strpos(lower(COALESCE(owner.winning_row->>'name', '')), lower(`,
			`strpos(lower(owner.uid), lower(`,
			`strpos(lower(COALESCE(owner.winning_row->>'arn', '')), lower(`,
			`strpos(lower(COALESCE(owner.winning_row->>'resource_type', '')), lower(`,
			`strpos(lower(COALESCE(owner.winning_row->>'service_name', '')), lower(`,
			`strpos(lower(COALESCE(owner.winning_row->>'service_kind', '')), lower(`,
			`strpos(lower(COALESCE(owner.winning_row->>'region', '')), lower(`,
			`strpos(lower(COALESCE(owner.winning_row->>'account_id', '')), lower(`,
			`strpos(lower(COALESCE(owner.winning_row->>'state', '')), lower(`,
			`strpos(lower(attr.v), lower(`,
		} {
			if !strings.Contains(tc.sql, want) {
				t.Errorf("%s SQL missing %q:\n%s", tc.name, want, tc.sql)
			}
		}
		if got := strings.Count(tc.sql, "strpos("); got != 10 {
			t.Errorf("%s strpos( count = %d, want 10 (9 scalar + 1 allowlisted attribute value):\n%s", tc.name, got, tc.sql)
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

func TestCloudResourceAttributeFilterSQLAndValidation(t *testing.T) {
	t.Parallel()

	listSQL, listArgs := buildCloudResourceIdentityListQueryWithMatches(CloudResourceListPageFilter{
		AccountID:       "123456789012",
		ServiceKind:     "lambda",
		Attributes:      map[string]any{"runtime": "nodejs26.x"},
		AttributePrefix: map[string]string{"vpc_id": "vpc-prod"},
		Limit:           51,
		AllScopes:       true,
	}, cloudResourceFactMatches{})
	sumSQL, sumArgs := buildCloudResourceSummaryQueryWithMatches(CloudResourceSummaryFilter{
		GroupBy:         "resource_type",
		AccountID:       "123456789012",
		ServiceKind:     "lambda",
		Attributes:      map[string]any{"runtime": "nodejs26.x"},
		AttributePrefix: map[string]string{"vpc_id": "vpc-prod"},
		Limit:           100,
		AllScopes:       true,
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
			migrations.CloudResourceOwnerAttrsPartialWhereSQL("owner."),
			"owner.winning_row->'attributes' @> $",
			"::jsonb",
			migrations.CloudResourceOwnerAttrsTextSQL("owner.") + " LIKE $",
			"lower(COALESCE(owner.winning_row->'attributes'->>$",
		} {
			if !strings.Contains(tc.sql, want) {
				t.Errorf("%s SQL missing %q:\n%s", tc.name, want, tc.sql)
			}
		}
		var sawJSON, sawPrefixKey, sawPrefixLike bool
		for _, a := range tc.args {
			if s, ok := a.(string); ok {
				if s == `{"runtime":"nodejs26.x"}` {
					sawJSON = true
				}
				if s == "vpc_id" {
					sawPrefixKey = true
				}
				if s == "vpc-prod%" {
					sawPrefixLike = true
				}
			}
		}
		if !sawJSON || !sawPrefixKey || !sawPrefixLike {
			t.Errorf("%s args missing expected bindings: %#v", tc.name, tc.args)
		}
	}

	// Validation: allowlisted keys succeed, secret/unlisted keys fail closed.
	if _, err := decodeAllowlistedAttributeExactFilter(`{"runtime":"nodejs26.x","multi_az":true}`); err != nil {
		t.Fatalf("expected valid allowlisted attributes to pass, got %v", err)
	}
	for _, bad := range []string{
		`not-json`,
		`{"environment":"secret"}`,
		`{"tags":"prod"}`,
		`{"runtime":123}`,
		`{"runtime":""}`,
		`{"multi_az":"true"}`,
	} {
		if _, err := decodeAllowlistedAttributeExactFilter(bad); err == nil {
			t.Errorf("decodeAllowlistedAttributeExactFilter(%s) = nil, want error", bad)
		}
	}
	if _, err := decodeAllowlistedAttributePrefixFilter(`{"runtime":"nodejs26"}`); err != nil {
		t.Fatalf("expected valid attribute_prefix to pass, got %v", err)
	}
	for _, bad := range []string{
		`not-json`,
		`{"environment":"sec"}`,
		`{"runtime":""}`,
		`{"runtime":true}`,
	} {
		if _, err := decodeAllowlistedAttributePrefixFilter(bad); err == nil {
			t.Errorf("decodeAllowlistedAttributePrefixFilter(%s) = nil, want error", bad)
		}
	}
}

func TestStampedGroupSummaryHoistsAttributeFiltersAboveCOALESCE(t *testing.T) {
	t.Parallel()

	withAttrsSQL, _ := buildCloudResourceSummaryOriginStampedQueryWithMatches(CloudResourceSummaryFilter{
		GroupBy:         "management_origin",
		AccountID:       "123456789012",
		Attributes:      map[string]any{"runtime": "nodejs26.x"},
		AttributePrefix: map[string]string{"vpc_id": "vpc-prod"},
		Limit:           50,
		AllScopes:       true,
	}, cloudResourceFactMatches{})

	coalesceIdx := strings.Index(withAttrsSQL, "AND COALESCE((owner.winning_row->>'account_id'")
	if coalesceIdx < 0 {
		t.Fatalf("expected non-attribute caller filter inside COALESCE, got:\n%s", withAttrsSQL)
	}
	beforeCoalesce := withAttrsSQL[:coalesceIdx]
	for _, want := range []string{
		migrations.CloudResourceOwnerAttrsPartialWhereSQL("owner."),
		"owner.winning_row->'attributes' @> $",
		migrations.CloudResourceOwnerAttrsTextSQL("owner.") + " LIKE $",
	} {
		if !strings.Contains(beforeCoalesce, want) {
			t.Errorf("expected %q hoisted as top-level AND before COALESCE, got:\n%s", want, withAttrsSQL)
		}
	}

	withoutAttrsSQL, _ := buildCloudResourceSummaryOriginStampedQueryWithMatches(CloudResourceSummaryFilter{
		GroupBy:   "management_origin",
		AccountID: "123456789012",
		Limit:     50,
		AllScopes: true,
	}, cloudResourceFactMatches{})
	if strings.Contains(withoutAttrsSQL, "winning_row ? 'attributes'") {
		t.Fatalf("stamped group summary without attribute filters must not add attributes partial predicate:\n%s", withoutAttrsSQL)
	}
}

// TestCloudResourceStampedPathsUnconditionalLivenessProbesOriginOnly pins the
// #12922 retirement contract: owner-row liveness is unconditionally stamped
// (no cloud_resource_owner_stamps:v1 probe), while cloudResourceStampedPaths
// still probes cloud_resource_origin_inputs:v1 and fails closed on probe error.
func TestCloudResourceStampedPathsUnconditionalLivenessProbesOriginOnly(t *testing.T) {
	t.Parallel()

	for _, originComplete := range []bool{false, true} {
		var calls []recordedSQLCall
		db := sql.OpenDB(&recordingSQLConnector{
			calls: &calls,
			respond: func(_ string, _ []any) queuedSQLResult {
				return stampGateQueuedResult(originComplete)
			},
		})
		t.Cleanup(func() { _ = db.Close() })

		store := NewPostgresCloudResourceListStore(db)
		stamped, originStamped, err := store.cloudResourceStampedPaths(context.Background())
		if err != nil {
			t.Fatalf("originComplete=%v: cloudResourceStampedPaths() error = %v", originComplete, err)
		}
		if !stamped || originStamped != originComplete {
			t.Fatalf("originComplete=%v: got (stamped=%v, originStamped=%v), want (true, %v)", originComplete, stamped, originStamped, originComplete)
		}
		if len(calls) != 1 {
			t.Fatalf("originComplete=%v: executed %d SQL queries, want exactly 1 origin-inputs probe", originComplete, len(calls))
		}
		if len(calls[0].args) != 1 || calls[0].args[0] != ownerstore.CloudResourceOriginInputsKey {
			t.Fatalf("originComplete=%v: probe args = %v, want [%s]", originComplete, calls[0].args, ownerstore.CloudResourceOriginInputsKey)
		}
	}

	probeErr := errors.New("origin probe failed")
	errReader := &fake.ExecQueryer{QueryResponses: []fake.Rows{{FailWith: probeErr}}}

	stamped, originStamped, err := NewPostgresCloudResourceListStoreWithReadStore(errReader).cloudResourceStampedPaths(context.Background())
	if !errors.Is(err, probeErr) || stamped || originStamped {
		t.Fatalf("probe error: got (%v, %v, %v), want (false, false, wrapped %v)", stamped, originStamped, err, probeErr)
	}
}
