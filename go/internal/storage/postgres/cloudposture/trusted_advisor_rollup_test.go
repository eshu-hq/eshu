// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudposture

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

func TestTrustedAdvisorStoreCountChecksAndResources(t *testing.T) {
	t.Parallel()

	sentinel := errors.New("ta-rollup-boom")
	totalsRow := [][]any{{
		int64(10), int64(4), int64(3), int64(3),
		int64(25), int64(12), int64(40), int64(2),
	}}

	t.Run("nil and invalid group_by checks", func(t *testing.T) {
		t.Parallel()
		var nilStore *TrustedAdvisorStore
		if _, err := nilStore.CountChecks(context.Background(), TrustedAdvisorCheckFilter{}, "status", 10); err == nil {
			t.Fatal("expected error for nil store CountChecks")
		}
		if _, err := NewTrustedAdvisorStore(nil).CountChecks(context.Background(), TrustedAdvisorCheckFilter{}, "status", 10); err == nil {
			t.Fatal("expected error for nil DB CountChecks")
		}
		if _, err := nilStore.CountResources(context.Background(), TrustedAdvisorResourceFilter{}); err == nil {
			t.Fatal("expected error for nil store CountResources")
		}
		if _, err := NewTrustedAdvisorStore(nil).CountResources(context.Background(), TrustedAdvisorResourceFilter{}); err == nil {
			t.Fatal("expected error for nil DB CountResources")
		}
		stub := &stubDB{}
		if _, err := NewTrustedAdvisorStore(stub).CountChecks(context.Background(), TrustedAdvisorCheckFilter{}, "bad_col", 10); err == nil {
			t.Fatal("expected error for unsupported group_by")
		}
		if len(stub.queryCalls) != 0 {
			t.Fatalf("invalid group_by issued %d queries, want 0", len(stub.queryCalls))
		}
		if NewTrustedAdvisorReader(nil) != nil {
			t.Fatal("expected nil reader for nil queryer")
		}
	})

	t.Run("count checks rollup computes exact totals across all dimensions and truncates groups cleanly", func(t *testing.T) {
		t.Parallel()
		dims := []string{"status", "source", "account_id", "aws_service", "category"}
		for _, dim := range dims {
			stub := &stubDB{
				queryRowsSeq: []db.Rows{
					&stubRows{values: totalsRow},
					&stubRows{values: [][]any{
						{"grp-1", int64(6), int64(15), int64(8), int64(20), int64(1)},
					}},
				},
			}
			got, err := NewTrustedAdvisorStore(stub).CountChecks(context.Background(), TrustedAdvisorCheckFilter{
				ScopeIDs:   []string{"s1"},
				AccountID:  "123456789012",
				Status:     "ERROR",
				Source:     "ta_check",
				AWSService: "ec2",
				Category:   "security",
			}, dim, 1)
			if err != nil {
				t.Fatalf("CountChecks(%s) err = %v", dim, err)
			}
			if got.TotalChecks != 10 || got.ErrorChecks != 4 || got.WarningChecks != 3 || got.OKChecks != 3 ||
				got.TotalErrorResources != 25 || got.TotalWarnResources != 12 || got.TotalOKResources != 40 || got.TotalSuppressed != 2 {
				t.Fatalf("CountChecks(%s) totals corrupted: %+v", dim, got)
			}
			if len(got.Groups) != 1 || got.Groups[0].Key != "grp-1" || got.Truncated {
				t.Fatalf("CountChecks(%s) groups = %+v truncated=%v", dim, got.Groups, got.Truncated)
			}
			if len(stub.queryCalls) != 2 {
				t.Fatalf("CountChecks(%s) calls = %d, want 2", dim, len(stub.queryCalls))
			}
			sqlText := stub.queryCalls[1]
			if !strings.Contains(sqlText, "GROUP BY 1") ||
				!strings.Contains(sqlText, "ORDER BY check_count DESC, error_count DESC, warning_count DESC, group_key ASC") ||
				!strings.Contains(sqlText, "LIMIT $") ||
				!strings.Contains(sqlText, "category = $") {
				t.Fatalf("CountChecks(%s) unexpected SQL:\n%s", dim, sqlText)
			}
		}

		// Truncation when limit < distinct groups preserves exact totals and sets Truncated=true.
		truncStub := &stubDB{
			queryRowsSeq: []db.Rows{
				&stubRows{values: totalsRow},
				&stubRows{values: [][]any{
					{"111111111111", int64(5), int64(10), int64(4), int64(10), int64(1)},
					{"222222222222", int64(3), int64(8), int64(5), int64(15), int64(0)},
				}},
			},
		}
		got, err := NewTrustedAdvisorStore(truncStub).CountChecks(context.Background(), TrustedAdvisorCheckFilter{}, "account_id", 1)
		if err != nil {
			t.Fatalf("CountChecks(account_id, limit=1) err = %v", err)
		}
		if !got.Truncated || len(got.Groups) != 1 || got.Groups[0].Key != "111111111111" {
			t.Fatalf("expected truncated groups len=1, got %+v", got)
		}
		if got.TotalChecks != 10 || got.ErrorChecks != 4 || got.WarningChecks != 3 || got.OKChecks != 3 || got.TotalErrorResources != 25 {
			t.Fatalf("truncated rollup must keep exact totals, got %+v", got)
		}
		rollupArgs := truncStub.queryArgs[1]
		if gotLimit, ok := rollupArgs[len(rollupArgs)-1].(int); !ok || gotLimit != 2 {
			t.Fatalf("rollup LIMIT arg = %v, want 2 (clamped+1)", rollupArgs[len(rollupArgs)-1])
		}
	})

	t.Run("count checks propagates totals and rollup errors with wrapping", func(t *testing.T) {
		t.Parallel()
		// Totals query error on grouped call
		if _, err := NewTrustedAdvisorStore(&stubDB{queryErrSeq: []error{sentinel}}).CountChecks(context.Background(), TrustedAdvisorCheckFilter{}, "account_id", 5); !errors.Is(err, sentinel) {
			t.Fatalf("totals query err = %v, want %v", err, sentinel)
		}
		// Rollup query error
		if _, err := NewTrustedAdvisorStore(&stubDB{
			queryRowsSeq: []db.Rows{&stubRows{values: totalsRow}},
			queryErrSeq:  []error{nil, sentinel},
		}).CountChecks(context.Background(), TrustedAdvisorCheckFilter{}, "account_id", 5); !errors.Is(err, sentinel) {
			t.Fatalf("rollup query err = %v, want %v", err, sentinel)
		}
		// Rollup scan error
		if _, err := NewTrustedAdvisorStore(&stubDB{
			queryRowsSeq: []db.Rows{
				&stubRows{values: totalsRow},
				&stubRows{values: [][]any{{"a", int64(1), int64(0), int64(0), int64(0), int64(0)}}, scanErr: sentinel},
			},
		}).CountChecks(context.Background(), TrustedAdvisorCheckFilter{}, "account_id", 5); !errors.Is(err, sentinel) {
			t.Fatalf("rollup scan err = %v, want %v", err, sentinel)
		}
		// Rollup rows.Err error
		if _, err := NewTrustedAdvisorStore(&stubDB{
			queryRowsSeq: []db.Rows{
				&stubRows{values: totalsRow},
				&stubRows{values: [][]any{{"a", int64(1), int64(0), int64(0), int64(0), int64(0)}}, err: sentinel},
			},
		}).CountChecks(context.Background(), TrustedAdvisorCheckFilter{}, "account_id", 5); !errors.Is(err, sentinel) {
			t.Fatalf("rollup iter err = %v, want %v", err, sentinel)
		}
	})

	t.Run("count checks without group_by returns totals only and propagates errors", func(t *testing.T) {
		t.Parallel()
		if empty, err := NewTrustedAdvisorStore(&stubDB{queryRows: &stubRows{}}).CountChecks(context.Background(), TrustedAdvisorCheckFilter{}, "", 10); err != nil || empty.TotalChecks != 0 {
			t.Fatalf("empty CountChecks = (%+v, %v), want zero and nil", empty, err)
		}
		if _, err := NewTrustedAdvisorStore(&stubDB{queryRows: &stubRows{err: sentinel}}).CountChecks(context.Background(), TrustedAdvisorCheckFilter{}, "", 10); !errors.Is(err, sentinel) {
			t.Fatalf("empty iter err = %v, want %v", err, sentinel)
		}
		if _, err := NewTrustedAdvisorStore(&stubDB{queryRows: &stubRows{values: totalsRow, scanErr: sentinel}}).CountChecks(context.Background(), TrustedAdvisorCheckFilter{}, "", 10); !errors.Is(err, sentinel) {
			t.Fatalf("totals scan err = %v, want %v", err, sentinel)
		}
		if _, err := NewTrustedAdvisorStore(&stubDB{queryRows: &stubRows{values: totalsRow, err: sentinel}}).CountChecks(context.Background(), TrustedAdvisorCheckFilter{}, "", 10); !errors.Is(err, sentinel) {
			t.Fatalf("totals post-scan iter err = %v, want %v", err, sentinel)
		}

		stub := &stubDB{
			queryRows: &stubRows{values: [][]any{{
				int64(7), int64(3), int64(2), int64(2),
				int64(10), int64(4), int64(30), int64(1),
			}}},
		}
		got, err := NewTrustedAdvisorStore(stub).CountChecks(context.Background(), TrustedAdvisorCheckFilter{}, "", 10)
		if err != nil {
			t.Fatalf("CountChecks('') err = %v", err)
		}
		if got.TotalChecks != 7 || got.ErrorChecks != 3 || got.WarningChecks != 2 || got.OKChecks != 2 || got.TotalErrorResources != 10 {
			t.Fatalf("CountChecks('') = %+v", got)
		}
		if len(got.Groups) != 0 {
			t.Fatalf("expected no groups, got %+v", got.Groups)
		}
	})

	t.Run("count resources mirrors filter and propagates errors", func(t *testing.T) {
		t.Parallel()
		if _, err := NewTrustedAdvisorStore(&stubDB{queryErr: sentinel}).CountResources(context.Background(), TrustedAdvisorResourceFilter{}); !errors.Is(err, sentinel) {
			t.Fatalf("err = %v, want %v", err, sentinel)
		}
		if cnt, err := NewTrustedAdvisorStore(&stubDB{queryRows: &stubRows{}}).CountResources(context.Background(), TrustedAdvisorResourceFilter{}); err != nil || cnt != 0 {
			t.Fatalf("empty CountResources = (%d, %v), want (0, nil)", cnt, err)
		}
		if _, err := NewTrustedAdvisorStore(&stubDB{queryRows: &stubRows{err: sentinel}}).CountResources(context.Background(), TrustedAdvisorResourceFilter{}); !errors.Is(err, sentinel) {
			t.Fatalf("empty iter err = %v, want %v", err, sentinel)
		}
		if _, err := NewTrustedAdvisorStore(&stubDB{queryRows: &stubRows{values: [][]any{{int64(1)}}, scanErr: sentinel}}).CountResources(context.Background(), TrustedAdvisorResourceFilter{}); !errors.Is(err, sentinel) {
			t.Fatalf("scan err = %v, want %v", err, sentinel)
		}
		if _, err := NewTrustedAdvisorStore(&stubDB{queryRows: &stubRows{values: [][]any{{int64(1)}}, err: sentinel}}).CountResources(context.Background(), TrustedAdvisorResourceFilter{}); !errors.Is(err, sentinel) {
			t.Fatalf("post-scan iter err = %v, want %v", err, sentinel)
		}

		stub := &stubDB{queryRows: &stubRows{values: [][]any{{int64(42)}}}}
		count, err := NewTrustedAdvisorStore(stub).CountResources(context.Background(), TrustedAdvisorResourceFilter{
			ScopeIDs:        []string{"s1"},
			AccountID:       "123456789012",
			CheckID:         "chk-1",
			Status:          "ERROR",
			IncludeExcluded: false,
		})
		if err != nil || count != 42 {
			t.Fatalf("CountResources() = %d, err=%v", count, err)
		}
		if !strings.Contains(stub.queryCalls[0], "is_excluded = FALSE") {
			t.Fatalf("expected is_excluded = FALSE in SQL:\n%s", stub.queryCalls[0])
		}

		stubInc := &stubDB{queryRows: &stubRows{values: [][]any{{int64(50)}}}}
		countInc, err := NewTrustedAdvisorStore(stubInc).CountResources(context.Background(), TrustedAdvisorResourceFilter{
			IncludeExcluded: true,
		})
		if err != nil || countInc != 50 {
			t.Fatalf("CountResources(IncludeExcluded=true) = %d, err=%v", countInc, err)
		}
		if strings.Contains(stubInc.queryCalls[0], "is_excluded = FALSE") {
			t.Fatalf("unexpected is_excluded = FALSE when IncludeExcluded=true:\n%s", stubInc.queryCalls[0])
		}
	})
}
