// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

import (
	"testing"

	"github.com/jackc/pgx/v5"
)

// TestWithSynchronousCommitOnSetsSessionParameter pins the DSN rewrite the
// winners covering-index proof relies on: every DSN form pgx accepts comes
// back with synchronous_commit=on as a startup parameter, including a
// keyword/value DSN that already sets it to off, and a blank DSN stays blank
// so the proof still skips.
func TestWithSynchronousCommitOnSetsSessionParameter(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		dsn  string
	}{
		{"url without query", "postgres://u:p@127.0.0.1:5432/postgres"},
		{"url with query", "postgresql://u:p@127.0.0.1:5432/postgres?sslmode=disable"},
		{"url already off", "postgres://u:p@127.0.0.1:5432/postgres?sslmode=disable&synchronous_commit=off"},
		{"keyword", "host=127.0.0.1 port=5432 user=u password=p dbname=postgres sslmode=disable"},
		{"keyword already off", "host=127.0.0.1 user=u synchronous_commit=off dbname=postgres"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			config, err := pgx.ParseConfig(withSynchronousCommitOn(t, tc.dsn))
			if err != nil {
				t.Fatalf("pgx.ParseConfig(withSynchronousCommitOn(%q)): %v", tc.dsn, err)
			}
			if got := config.RuntimeParams["synchronous_commit"]; got != "on" {
				t.Fatalf("synchronous_commit runtime param = %q, want %q", got, "on")
			}
			if config.Database != "postgres" || config.User != "u" {
				t.Fatalf("rewrite changed connection target: database=%q user=%q", config.Database, config.User)
			}
		})
	}
	if got := withSynchronousCommitOn(t, "  "); got != "" {
		t.Fatalf("withSynchronousCommitOn(blank) = %q, want empty", got)
	}
}
