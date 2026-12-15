// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package testutil

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/reducer/factwrite"
)

type fatalSentinel struct{ msg string }

type fatalCatchingTB struct {
	testing.TB
}

func (fatalCatchingTB) Helper() {}

func (fatalCatchingTB) Fatalf(format string, args ...any) {
	panic(fatalSentinel{msg: fmt.Sprintf(format, args...)})
}

func expectFatalContaining(t *testing.T, wantSubstr string, fn func(tb testing.TB)) {
	t.Helper()
	var caughtMsg string
	var caught bool
	func() {
		defer func() {
			if r := recover(); r != nil {
				if fs, ok := r.(fatalSentinel); ok {
					caught = true
					caughtMsg = fs.msg
					return
				}
				panic(r)
			}
		}()
		fn(fatalCatchingTB{TB: t})
	}()
	if !caught {
		t.Fatalf("expected Fatalf containing %q, got normal return", wantSubstr)
	}
	if !strings.Contains(caughtMsg, wantSubstr) {
		t.Fatalf("Fatalf message = %q, want substring %q", caughtMsg, wantSubstr)
	}
}

func TestDecodeBatchedFactCallsValidAndWrongArgCount(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.July, 1, 0, 0, 0, 0, time.UTC)
	validArgs := []any{
		[]string{"fact-1"},
		[]string{"scope-1"},
		[]string{"gen-1"},
		[]string{"repository"},
		[]string{"stable-1"},
		[]string{"git"},
		[]string{"observed"},
		[]string{"git"},
		[]string{"source-1"},
		[]*string{nil},
		[]*string{nil},
		[]time.Time{now},
		[]time.Time{now},
		[]bool{false},
		[]string{`{}`},
		[]int64{1},
		[]string{"code"},
	}
	rows := DecodeBatchedFactCalls(t, []ExecCall{{
		Query: factwrite.BatchInsertQuery,
		Args:  validArgs,
	}})
	if len(rows) != 1 || rows[0].DomainFamily != "code" {
		t.Fatalf("decoded rows = %+v, want 1 code row", rows)
	}

	for _, argCount := range []int{16, 18} {
		args := make([]any, argCount)
		expectFatalContaining(t, "want 17", func(tb testing.TB) {
			DecodeBatchedFactCalls(tb, []ExecCall{{
				Query: factwrite.BatchInsertQuery,
				Args:  args,
			}})
		})
	}
}

func TestDecodeBatchedVersionedFactCallsValidAndWrongArgCount(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.July, 1, 0, 0, 0, 0, time.UTC)
	validArgs := []any{
		[]string{"fact-1"},
		[]string{"scope-1"},
		[]string{"gen-1"},
		[]string{"repository"},
		[]string{"stable-1"},
		[]string{"v1"},
		[]string{"git"},
		[]string{"observed"},
		[]string{"git"},
		[]string{"source-1"},
		[]*string{nil},
		[]*string{nil},
		[]time.Time{now},
		[]time.Time{now},
		[]bool{false},
		[]string{`{}`},
		[]int64{1},
		[]string{"code"},
	}
	rows := DecodeBatchedVersionedFactCalls(t, []ExecCall{{
		Query: factwrite.BatchInsertVersionedQuery,
		Args:  validArgs,
	}})
	if len(rows) != 1 || rows[0].DomainFamily != "code" {
		t.Fatalf("decoded versioned rows = %+v, want 1 code row", rows)
	}

	for _, argCount := range []int{17, 19} {
		args := make([]any, argCount)
		expectFatalContaining(t, "want 18", func(tb testing.TB) {
			DecodeBatchedVersionedFactCalls(tb, []ExecCall{{
				Query: factwrite.BatchInsertVersionedQuery,
				Args:  args,
			}})
		})
	}
}
