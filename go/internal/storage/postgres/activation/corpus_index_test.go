// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package activation_test

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"slices"
	"strings"
	"testing"
)

// seedRecorder is a database/sql connection that runs nothing. It keeps the key
// and flags of every argocd_manifest_scope_index write, so the corpus seeder
// runs its real path without a database.
type seedRecorder struct{ indexWrites [][4]any }

func (r *seedRecorder) Connect(context.Context) (driver.Conn, error) { return r, nil }

func (r *seedRecorder) Driver() driver.Driver { return nil }

func (r *seedRecorder) Prepare(string) (driver.Stmt, error) {
	return nil, errors.New("seedRecorder: only ExecContext is supported")
}

func (r *seedRecorder) Begin() (driver.Tx, error) {
	return nil, errors.New("seedRecorder: transactions are not supported")
}

func (r *seedRecorder) Close() error { return nil }

func (r *seedRecorder) ExecContext(_ context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	if strings.Contains(query, "INSERT INTO argocd_manifest_scope_index") {
		r.indexWrites = append(r.indexWrites, [4]any{args[0].Value, args[1].Value, args[2].Value, args[3].Value})
	}
	return driver.RowsAffected(1), nil
}

// TestCorpusIndexFlagsFollowSeededFact pins that corpus.generation writes its
// generation's argocd_manifest_scope_index row and that corpus.fact upserts the
// flags derived from the fact it seeds. It needs no database.
func TestCorpusIndexFlagsFollowSeededFact(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name, kind, payload   string
		manifest, genericConf bool
	}{
		{name: "terraform", kind: "content", payload: `{"artifact_type":"terraform","relative_path":"main.tf"}`},
		{name: "repository", kind: "repository", payload: `{"repo_id":"r","name":"n"}`},
		{
			name: "argocd yaml", kind: "content",
			payload:  `{"relative_path":"apps/app.yaml","content":"apiVersion: argoproj.io/v1alpha1"}`,
			manifest: true, genericConf: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			recorder := &seedRecorder{}
			database := sql.OpenDB(recorder)
			t.Cleanup(func() { _ = database.Close() })
			c := &corpus{t: t, ctx: context.Background(), db: database}

			c.generation("scope", "generation", 0, true)
			want := [][4]any{{"scope", "generation", false, false}}
			if !slices.Equal(recorder.indexWrites, want) {
				t.Fatalf("index writes after generation() = %v, want %v", recorder.indexWrites, want)
			}

			c.fact("fact", "scope", "generation", tc.kind, tc.payload)
			want = append(want, [4]any{"scope", "generation", tc.manifest, tc.genericConf})
			if !slices.Equal(recorder.indexWrites, want) {
				t.Fatalf("index writes after fact() = %v, want %v", recorder.indexWrites, want)
			}
		})
	}
}
