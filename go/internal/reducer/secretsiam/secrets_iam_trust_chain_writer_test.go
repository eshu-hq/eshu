// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package secretsiam

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

// fakeSecretsIAMExecer records every single-row insert the writer issues. It is
// a local copy of the reducer root's workload-identity exec double: Go test
// files do not export unexported symbols across a package boundary, so the
// family cannot reuse the root's.
type fakeSecretsIAMExecer struct {
	execs []fakeSecretsIAMExecCall
}

// fakeSecretsIAMExecCall is one recorded ExecContext call.
type fakeSecretsIAMExecCall struct {
	query string
	args  []any
}

func (f *fakeSecretsIAMExecer) ExecContext(
	_ context.Context,
	query string,
	args ...any,
) (sql.Result, error) {
	f.execs = append(f.execs, fakeSecretsIAMExecCall{query: query, args: args})
	return fakeSecretsIAMResult{}, nil
}

// fakeSecretsIAMResult is the minimal sql.Result the double returns.
type fakeSecretsIAMResult struct{}

func (fakeSecretsIAMResult) LastInsertId() (int64, error) { return 0, nil }
func (fakeSecretsIAMResult) RowsAffected() (int64, error) { return 1, nil }

func TestPostgresSecretsIAMTrustChainWriterKeysFactsByScopeGeneration(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.June, 2, 12, 0, 0, 0, time.UTC)
	db := &fakeSecretsIAMExecer{}
	writer := PostgresSecretsIAMTrustChainWriter{
		DB:  db,
		Now: func() time.Time { return now },
	}

	for _, write := range []SecretsIAMTrustChainWrite{
		secretsIAMTrustChainWriteForScope("scope-a", "generation-a"),
		secretsIAMTrustChainWriteForScope("scope-b", "generation-b"),
	} {
		if _, err := writer.WriteSecretsIAMTrustChainReadModels(context.Background(), write); err != nil {
			t.Fatalf("WriteSecretsIAMTrustChainReadModels() error = %v, want nil", err)
		}
	}
	if got, want := len(db.execs), 2; got != want {
		t.Fatalf("ExecContext calls = %d, want %d", got, want)
	}
	if db.execs[0].args[0] == db.execs[1].args[0] {
		t.Fatalf("fact_id collided across scope/generation: %v", db.execs[0].args[0])
	}
	if db.execs[0].args[4] == db.execs[1].args[4] {
		t.Fatalf("stable_fact_key collided across scope/generation: %v", db.execs[0].args[4])
	}
}

func TestPostgresSecretsIAMTrustChainWriterRejectsUnmappedFactKind(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.June, 2, 12, 0, 0, 0, time.UTC)
	db := &fakeSecretsIAMExecer{}
	writer := PostgresSecretsIAMTrustChainWriter{DB: db}
	err := writer.writePayload(
		context.Background(),
		now,
		secretsIAMTrustChainWriteForScope("scope-a", "generation-a"),
		"unmapped_secrets_iam_kind",
		"model-1",
		map[string]any{"k": "v"},
	)
	if !errors.Is(err, facts.ErrUnknownFactDomainFamily) {
		t.Fatalf("writePayload() error = %v, want %v", err, facts.ErrUnknownFactDomainFamily)
	}
	if len(db.execs) != 0 {
		t.Fatalf("ExecContext calls = %d, want 0", len(db.execs))
	}
}

func secretsIAMTrustChainWriteForScope(scopeID, generationID string) SecretsIAMTrustChainWrite {
	return SecretsIAMTrustChainWrite{
		IntentID:     "intent-" + scopeID,
		ScopeID:      scopeID,
		GenerationID: generationID,
		SourceSystem: "secrets_iam_posture",
		Models: SecretsIAMTrustChainReadModels{
			IdentityTrustChains: []SecretsIAMIdentityTrustChain{{
				ChainID:               "identity_trust_chain:same-model",
				State:                 SecretsIAMTrustChainStateExact,
				Confidence:            "exact",
				ServiceAccountJoinKey: "sha256:service-account",
				WorkloadObjectID:      "workload-object",
				IAMRoleFingerprint:    "sha256:iam-role",
				VaultRoleJoinKey:      "sha256:vault-role",
				EvidenceFactIDs:       []string{"fact-1"},
			}},
		},
	}
}
