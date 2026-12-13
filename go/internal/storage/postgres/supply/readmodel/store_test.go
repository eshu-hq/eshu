// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readmodel

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// countingDB records every statement and is deliberately not a db.Beginner.
type countingDB struct{ calls int }

func (c *countingDB) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	c.calls++
	return nil, errors.New("unexpected query")
}

func (c *countingDB) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	c.calls++
	return nil, errors.New("unexpected exec")
}

var testTime = time.Date(2026, 12, 13, 5, 0, 0, 0, time.UTC)

func TestStoreRequiresTransactionalDatabase(t *testing.T) {
	store := NewStore(&countingDB{})
	_, err := store.UpsertCICD(context.Background(), CICDWrite{ScopeID: "s", GenerationID: "g"})
	if !errors.Is(err, ErrTransactionRequired) {
		t.Fatalf("UpsertCICD error = %v, want ErrTransactionRequired", err)
	}
}

// TestStoreRejectsInvalidWritesBeforeTouchingTheDatabase pairs each invalid
// write with the database staying untouched.
func TestStoreRejectsInvalidWritesBeforeTouchingTheDatabase(t *testing.T) {
	ok := Fence{Token: 1, ObservedAt: testTime}
	cases := []struct {
		name string
		run  func(*Store) error
	}{
		{"sbom missing generation", func(s *Store) error {
			_, err := s.ReplaceSBOMComponents(context.Background(), SBOMComponentWrite{ScopeID: "s"})
			return err
		}},
		{"sbom blank component key", func(s *Store) error {
			_, err := s.ReplaceSBOMComponents(context.Background(), SBOMComponentWrite{
				ScopeID: "s", GenerationID: "g",
				Components: []SBOMComponent{{Fence: ok, DocumentID: "d"}},
			})
			return err
		}},
		{"sbom zero observed_at", func(s *Store) error {
			_, err := s.ReplaceSBOMComponents(context.Background(), SBOMComponentWrite{
				ScopeID: "s", GenerationID: "g",
				Components: []SBOMComponent{{Fence: Fence{Token: 1}, DocumentID: "d", ComponentKey: "c"}},
			})
			return err
		}},
		{"alert unknown kind", func(s *Store) error {
			_, err := s.UpsertScanningAlerts(context.Background(), ScanningAlertWrite{
				ScopeID: "s", GenerationID: "g",
				Alerts: []ScanningAlert{{Fence: ok, AlertKind: "dependabot", Provider: "github", RepositoryID: "r", AlertKey: "1"}},
			})
			return err
		}},
		{"alert blank key", func(s *Store) error {
			_, err := s.UpsertScanningAlerts(context.Background(), ScanningAlertWrite{
				ScopeID: "s", GenerationID: "g",
				Deletions: []ScanningAlertDeletion{{Fence: ok, ScanningAlertKey: ScanningAlertKey{AlertKind: AlertKindCodeScanning, Provider: "github", RepositoryID: "r"}}},
			})
			return err
		}},
		{"run blank attempt", func(s *Store) error {
			_, err := s.UpsertCICD(context.Background(), CICDWrite{
				ScopeID: "s", GenerationID: "g",
				Runs: []CICDRun{{Fence: ok, Provider: "github_actions", RunID: "1"}},
			})
			return err
		}},
		{"deployment blank id", func(s *Store) error {
			_, err := s.UpsertCICD(context.Background(), CICDWrite{
				ScopeID: "s", GenerationID: "g",
				Deployments: []CICDDeployment{{Fence: ok, Provider: "github"}},
			})
			return err
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fake := &countingDB{}
			err := tc.run(NewStore(fake))
			if err == nil || errors.Is(err, ErrTransactionRequired) {
				t.Fatalf("error = %v, want a validation error", err)
			}
			if fake.calls != 0 {
				t.Fatalf("database calls = %d, want 0 before validation passes", fake.calls)
			}
		})
	}
	// The positive pair: a valid write passes validation and reaches the
	// transaction check.
	_, err := NewStore(&countingDB{}).UpsertCICD(context.Background(), CICDWrite{
		ScopeID: "s", GenerationID: "g",
		Runs: []CICDRun{{Fence: ok, Provider: "github_actions", RunID: "1", RunAttempt: "1"}},
	})
	if !errors.Is(err, ErrTransactionRequired) {
		t.Fatalf("valid write error = %v, want ErrTransactionRequired", err)
	}
}

func TestNormalizeSBOMComponentsKeepsFencingWinner(t *testing.T) {
	got, err := normalizeSBOMComponents([]SBOMComponent{
		{Fence: Fence{Token: 7, ObservedAt: testTime}, DocumentID: "d", ComponentKey: "b", PURL: "new"},
		{Fence: Fence{Token: 3, ObservedAt: testTime.Add(time.Hour)}, DocumentID: "d", ComponentKey: "b", PURL: "old"},
		{Fence: Fence{Token: 1, ObservedAt: testTime}, DocumentID: "d", ComponentKey: "a", PURL: "only"},
	}, "g")
	if err != nil {
		t.Fatalf("normalize: %v", err)
	}
	if len(got) != 2 || got[0].ComponentKey != "a" || got[1].PURL != "new" {
		t.Fatalf("normalized = %+v, want sorted keys with the token-7 row for b", got)
	}
}

// TestRowsMatchTableSpecs guards the positional contract between each row
// builder and its UNNEST column list.
func TestRowsMatchTableSpecs(t *testing.T) {
	cases := []struct {
		spec tableSpec
		row  []string
	}{
		{sbomComponentsSpec, sbomComponentRow(SBOMComponentWrite{}, SBOMComponent{})},
		{scanningAlertsSpec, scanningAlertRow(ScanningAlertWrite{}, ScanningAlert{})},
		{cicdRunsSpec, cicdRunRow(CICDWrite{}, CICDRun{})},
		{cicdDeploymentsSpec, cicdDeploymentRow(CICDWrite{}, CICDDeployment{})},
	}
	for _, tc := range cases {
		if len(tc.row) != len(tc.spec.columns) {
			t.Errorf("%s row width = %d, want %d columns", tc.spec.table, len(tc.row), len(tc.spec.columns))
		}
		for i, key := range tc.spec.keys {
			if tc.spec.columns[i].name != key {
				t.Errorf("%s column %d = %q, want key %q first", tc.spec.table, i, tc.spec.columns[i].name, key)
			}
		}
		upsert := tc.spec.upsertSQL()
		if !strings.Contains(upsert, "ON CONFLICT ("+strings.Join(tc.spec.keys, ", ")+")") ||
			!strings.Contains(upsert, "WHERE ((coalesce("+tc.spec.table+".generation_id, '') = EXCLUDED.generation_id") {
			t.Errorf("%s upsert lacks the key conflict target or fencing guard:\n%s", tc.spec.table, upsert)
		}
	}
}

func TestScanningAlertsSpecHasNoRawSecretColumn(t *testing.T) {
	for _, c := range scanningAlertsSpec.columns {
		switch c.name {
		case "secret", "secret_value", "raw_secret", "snippet", "match", "token", "plaintext", "message", "resolution_comment":
			t.Fatalf("security_scanning_alerts_current spec carries raw-secret-shaped column %q", c.name)
		}
	}
}

// TestScanningAlertSupersededAliasRows proves #12784's alias cleanup input:
// every alert canonicalized from a different repository_id yields one
// fenced delete row on its pre-canonicalization key, deduplicated by that key
// keeping the fencing winner and sorted for a stable row-lock order, while an
// alert with no alias, or an alias equal to its own repository_id, yields
// none.
func TestScanningAlertSupersededAliasRows(t *testing.T) {
	alert := func(key, repo, alias string, token int64) ScanningAlert {
		return ScanningAlert{
			Fence: Fence{Token: token, ObservedAt: testTime}, AlertKind: AlertKindCodeScanning, Provider: "github",
			RepositoryID: repo, AlertKey: key, SupersededRepositoryID: alias,
		}
	}
	rows := supersededAliasRows([]ScanningAlert{
		alert("2", "repository:r_1", " security-alert:github:o/api ", 1),
		alert("1", "repository:r_1", "security-alert:github:o/api", 1),
		alert("1", "repository:r_1", "security-alert:github:o/api", 3),
		alert("3", "repository:r_1", "", 1),
		alert("4", "repository:r_1", "repository:r_1", 1),
	}, "g")
	want := [][]string{
		append([]string{AlertKindCodeScanning, "github", "security-alert:github:o/api", "1"}, fenceCells(Fence{Token: 3, ObservedAt: testTime}, "g")...),
		append([]string{AlertKindCodeScanning, "github", "security-alert:github:o/api", "2"}, fenceCells(Fence{Token: 1, ObservedAt: testTime}, "g")...),
	}
	if len(rows) != len(want) {
		t.Fatalf("alias rows = %v, want %v", rows, want)
	}
	for i := range want {
		if strings.Join(rows[i], "|") != strings.Join(want[i], "|") {
			t.Fatalf("alias row %d = %v, want %v", i, rows[i], want[i])
		}
	}
}

// TestScanningAlertDeletionRowsCoverSupersededAlias proves a canonicalized
// tombstone deletes both its canonical key and its pre-canonicalization
// alias key under the same fence, and a tombstone with no distinct alias
// deletes only its own key.
func TestScanningAlertDeletionRowsCoverSupersededAlias(t *testing.T) {
	f := Fence{Token: 2, ObservedAt: testTime}
	key := ScanningAlertKey{AlertKind: AlertKindSecretScanning, Provider: "github", RepositoryID: "repository:r_1", AlertKey: "9"}
	rows, err := scanningAlertDeletionRows([]ScanningAlertDeletion{
		{Fence: f, ScanningAlertKey: key, SupersededRepositoryID: "security-alert:github:o/api"},
		{Fence: f, ScanningAlertKey: key, SupersededRepositoryID: "repository:r_1"},
	}, "g")
	if err != nil {
		t.Fatalf("rows: %v", err)
	}
	cells := fenceCells(f, "g")
	want := []string{
		strings.Join(append([]string{AlertKindSecretScanning, "github", "repository:r_1", "9"}, cells...), "|"),
		strings.Join(append([]string{AlertKindSecretScanning, "github", "security-alert:github:o/api", "9"}, cells...), "|"),
		strings.Join(append([]string{AlertKindSecretScanning, "github", "repository:r_1", "9"}, cells...), "|"),
	}
	if len(rows) != len(want) {
		t.Fatalf("deletion rows = %v, want %v", rows, want)
	}
	for i := range want {
		if got := strings.Join(rows[i], "|"); got != want[i] {
			t.Fatalf("deletion row %d = %q, want %q", i, got, want[i])
		}
	}
}

// emptyRows is a result set with no rows: the scope has no active generation.
type emptyRows struct{}

func (emptyRows) Next() bool        { return false }
func (emptyRows) Scan(...any) error { return nil }
func (emptyRows) Err() error        { return nil }
func (emptyRows) Close() error      { return nil }

// failingTx takes the scope lock, then fails the exec numbered failAt
// (1-based, the lock is 1).
type failingTx struct {
	execs, failAt         int
	err                   error
	committed, rolledBack bool
}

func (tx *failingTx) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	tx.execs++
	if tx.execs == tx.failAt {
		return nil, tx.err
	}
	return driverResult(0), nil
}

func (tx *failingTx) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	return emptyRows{}, nil
}

func (tx *failingTx) Commit() error   { tx.committed = true; return nil }
func (tx *failingTx) Rollback() error { tx.rolledBack = true; return nil }

type failingBeginner struct {
	countingDB
	tx *failingTx
}

func (b *failingBeginner) Begin(context.Context) (db.Transaction, error) { return b.tx, nil }

// TestUpsertScanningAlertsAliasPruneFailureRollsBack proves a failed
// superseded-alias delete fails the whole write with the cause wrapped and
// the step named, and rolls the transaction back so no upsert commits
// without its alias cleanup.
func TestUpsertScanningAlertsAliasPruneFailureRollsBack(t *testing.T) {
	sentinel := errors.New("alias delete failed")
	tx := &failingTx{failAt: 2, err: sentinel}
	_, err := NewStore(&failingBeginner{tx: tx}).UpsertScanningAlerts(context.Background(), ScanningAlertWrite{
		ScopeID: "s", GenerationID: "g",
		Alerts: []ScanningAlert{{
			Fence: Fence{Token: 1, ObservedAt: testTime}, AlertKind: AlertKindCodeScanning, Provider: "github",
			RepositoryID: "repository:r_1", AlertKey: "1", SupersededRepositoryID: "security-alert:github:o/api",
		}},
	})
	if !errors.Is(err, sentinel) || !strings.Contains(err.Error(), "prune superseded scanning alert aliases") {
		t.Fatalf("error = %v, want the alias prune failure wrapped and named", err)
	}
	if tx.committed || !tx.rolledBack || tx.execs != 2 {
		t.Fatalf("tx committed=%v rolledBack=%v execs=%d, want rollback right after the alias delete", tx.committed, tx.rolledBack, tx.execs)
	}
}
