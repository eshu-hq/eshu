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
