// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package secrets

import (
	"context"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
)

// TestDecodeTrustChainRowPreservesExactInt64 proves a numeric
// workload_object_id above 2^53 renders exactly through StringVal instead
// of the float64 scientific form a plain json.Unmarshal produces.
func TestDecodeTrustChainRowPreservesExactInt64(t *testing.T) {
	t.Parallel()

	row, err := decodeSecretsIAMIdentityTrustChainRow(
		"fact-1",
		[]byte(`{"state":"complete","workload_object_id":9007199254740993}`),
		"role", "mount", nil,
	)
	if err != nil {
		t.Fatalf("decodeSecretsIAMIdentityTrustChainRow() error = %v", err)
	}
	if row.WorkloadObjectID != "9007199254740993" {
		t.Fatalf("WorkloadObjectID = %q, want %q", row.WorkloadObjectID, "9007199254740993")
	}
}

// exactSecretsQueryer serves one canned result set to a db.Queryer port.
type exactSecretsQueryer struct {
	rows *fake.Rows
}

func (q exactSecretsQueryer) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	return q.rows, nil
}

// TestListSecretAccessPathsPreservesExactInt64 proves a numeric chain_id
// above 2^53 renders exactly through StringVal instead of the float64
// scientific form a plain json.Unmarshal produces.
func TestListSecretAccessPathsPreservesExactInt64(t *testing.T) {
	t.Parallel()

	rows := &fake.Rows{Data: [][]any{{
		"fact-1", []byte(`{"chain_id":9007199254740993,"state":"complete"}`), "", "", "", "", "",
	}}}
	store := PostgresIAMSecretAccessPathStore{reader: exactSecretsQueryer{rows: rows}}
	out, err := store.ListSecretsIAMSecretAccessPaths(
		context.Background(), IAMSecretAccessPathFilter{ScopeID: "scope-1", Limit: 10},
	)
	if err != nil {
		t.Fatalf("ListSecretsIAMSecretAccessPaths() error = %v", err)
	}
	if len(out) != 1 || out[0].ChainID != "9007199254740993" {
		t.Fatalf("rows = %+v, want one row with exact chain_id digits", out)
	}
}

// TestListPrivilegePostureObservationsPreservesExactInt64 proves a numeric
// subject_fingerprint above 2^53 renders exactly through StringVal.
func TestListPrivilegePostureObservationsPreservesExactInt64(t *testing.T) {
	t.Parallel()

	rows := &fake.Rows{Data: [][]any{{
		"fact-1", []byte(`{"subject_fingerprint":9007199254740993,"state":"partial"}`),
	}}}
	store := PostgresIAMPrivilegePostureObservationStore{reader: exactSecretsQueryer{rows: rows}}
	out, err := store.ListSecretsIAMPrivilegePostureObservations(
		context.Background(), IAMPrivilegePostureObservationFilter{ScopeID: "scope-1", Limit: 10},
	)
	if err != nil {
		t.Fatalf("ListSecretsIAMPrivilegePostureObservations() error = %v", err)
	}
	if len(out) != 1 || out[0].SubjectFingerprint != "9007199254740993" {
		t.Fatalf("rows = %+v, want one row with exact subject_fingerprint digits", out)
	}
}

// TestListPostureGapsPreservesExactInt64 proves a numeric
// service_account_join_key above 2^53 renders exactly through StringVal.
func TestListPostureGapsPreservesExactInt64(t *testing.T) {
	t.Parallel()

	rows := &fake.Rows{Data: [][]any{{
		"fact-1", []byte(`{"service_account_join_key":9007199254740993,"state":"partial"}`),
	}}}
	store := PostgresIAMPostureGapStore{reader: exactSecretsQueryer{rows: rows}}
	out, err := store.ListSecretsIAMPostureGaps(
		context.Background(), IAMPostureGapFilter{ScopeID: "scope-1", Limit: 10},
	)
	if err != nil {
		t.Fatalf("ListSecretsIAMPostureGaps() error = %v", err)
	}
	if len(out) != 1 || out[0].ServiceAccountJoinKey != "9007199254740993" {
		t.Fatalf("rows = %+v, want one row with exact service_account_join_key digits", out)
	}
}
