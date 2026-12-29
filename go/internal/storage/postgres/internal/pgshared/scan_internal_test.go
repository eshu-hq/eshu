// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pgshared

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
)

// TestScanOptionalSingleTextFoundFlag pins the found flag on every return
// path: ResolveScopeGenerationCommittedLSN treats (found, non-empty) as the
// only signal to skip the primary-tip fallback, so a flipped flag on an
// error or empty path must not slip through.
func TestScanOptionalSingleTextFoundFlag(t *testing.T) {
	boom := errors.New("boom")
	tests := []struct {
		name      string
		responses []fake.Rows
		wantValue string
		wantFound bool
		wantErr   error
	}{
		{name: "ErrNoRows is not found", responses: []fake.Rows{{FailWith: sql.ErrNoRows}}},
		{name: "query error is not found", responses: []fake.Rows{{FailWith: boom}}, wantErr: boom},
		{name: "empty result is not found", responses: []fake.Rows{{}}},
		{name: "iteration error before any row is not found", responses: []fake.Rows{{IterErr: boom}}, wantErr: boom},
		{name: "scan error is not found", responses: []fake.Rows{{Data: [][]any{{42}}}}, wantErr: nil},
		{
			name:      "iteration error after a row is not found",
			responses: []fake.Rows{{Data: [][]any{{sql.NullString{String: "0/X", Valid: true}}}, IterErr: boom}},
			wantErr:   boom,
		},
		{
			name:      "a row is found and trimmed",
			responses: []fake.Rows{{Data: [][]any{{sql.NullString{String: " 0/X ", Valid: true}}}}},
			wantValue: "0/X",
			wantFound: true,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			database := &fake.ExecQueryer{QueryResponses: tc.responses}
			value, found, err := scanOptionalSingleText(context.Background(), database, "SELECT lsn")
			if found != tc.wantFound {
				t.Fatalf("found = %v, want %v", found, tc.wantFound)
			}
			if value != tc.wantValue {
				t.Fatalf("value = %q, want %q", value, tc.wantValue)
			}
			if tc.wantErr != nil && !errors.Is(err, tc.wantErr) {
				t.Fatalf("err = %v, want %v", err, tc.wantErr)
			}
			if tc.name == "scan error is not found" && err == nil {
				t.Fatal("err = nil, want the scan error")
			}
			if tc.wantErr == nil && tc.name != "scan error is not found" && err != nil {
				t.Fatalf("err = %v, want nil", err)
			}
		})
	}
}

func TestScanSingleTextDiscardsFound(t *testing.T) {
	database := &fake.ExecQueryer{QueryResponses: []fake.Rows{
		{Data: [][]any{{sql.NullString{String: "0/Y", Valid: true}}}},
	}}
	value, err := scanSingleText(context.Background(), database, "SELECT lsn")
	if err != nil || value != "0/Y" {
		t.Fatalf("value=%q err=%v, want 0/Y", value, err)
	}
}
