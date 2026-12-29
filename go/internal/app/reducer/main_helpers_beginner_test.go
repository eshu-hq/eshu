// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"regexp"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// TestRequireAtomicParkDatabase pins the startup assertion: the
// reducer work queue's database must implement db.Beginner because a
// parking Fail commits its retry UPDATE and wait-row INSERTs in one
// transaction. A plain ExecQueryer fails construction instead of failing
// the first deferral at runtime.
func TestRequireAtomicParkDatabase(t *testing.T) {
	t.Parallel()

	issueTicketPattern := regexp.MustCompile(`#[0-9]+`)
	tests := []struct {
		name     string
		database db.ExecQueryer
		wantErr  bool
	}{
		{name: "plain exec queryer rejected", database: &fakeReducerDB{}, wantErr: true},
		{name: "nil database rejected", database: nil, wantErr: true},
		{name: "beginner accepted", database: &fakeReducerTransactionalDB{}},
		{name: "production SQLDB accepted", database: postgres.SQLDB{}},
		{name: "production instrumented DB accepted", database: &postgres.InstrumentedDB{Inner: postgres.SQLDB{}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := requireAtomicParkDatabase(tc.database)
			if tc.wantErr {
				if err == nil || !strings.Contains(err.Error(), "db.Beginner") || !strings.Contains(err.Error(), "park atomically in a single transaction") {
					t.Fatalf("requireAtomicParkDatabase(%T) = %v, want a db.Beginner atomic-park startup error", tc.database, err)
				}
				if issueTicketPattern.MatchString(err.Error()) {
					t.Fatalf("requireAtomicParkDatabase(%T) = %q, must not expose raw issue ticket IDs", tc.database, err.Error())
				}
				return
			}
			if err != nil {
				t.Fatalf("requireAtomicParkDatabase(%T) = %v, want nil", tc.database, err)
			}
		})
	}
}
