// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	activefacts "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/active"
	factimpact "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/impact"
)

func (f *fakeExecQueryer) BeginReadOnlyRepeatableRead(
	_ context.Context,
) (db.Transaction, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.beginReadOnlyRepeatableReadCalls++
	if f.beginReadOnlyRepeatableReadErr != nil {
		return nil, f.beginReadOnlyRepeatableReadErr
	}
	return &fakeReadOnlyRepeatableReadTransaction{parent: f}, nil
}

type fakeReadOnlyRepeatableReadTransaction struct {
	parent *fakeExecQueryer
}

func (tx *fakeReadOnlyRepeatableReadTransaction) QueryContext(
	ctx context.Context,
	query string,
	args ...any,
) (db.Rows, error) {
	tx.parent.mu.Lock()
	tx.parent.transactionQueryCalls++
	tx.parent.mu.Unlock()
	return tx.parent.QueryContext(ctx, query, args...)
}

func (tx *fakeReadOnlyRepeatableReadTransaction) ExecContext(
	ctx context.Context,
	query string,
	args ...any,
) (sql.Result, error) {
	tx.parent.mu.Lock()
	tx.parent.transactionExecCalls++
	tx.parent.mu.Unlock()
	return tx.parent.ExecContext(ctx, query, args...)
}

func (tx *fakeReadOnlyRepeatableReadTransaction) Commit() error {
	tx.parent.mu.Lock()
	defer tx.parent.mu.Unlock()
	tx.parent.transactionCommitCalls++
	return tx.parent.transactionCommitErr
}

func (tx *fakeReadOnlyRepeatableReadTransaction) Rollback() error {
	tx.parent.mu.Lock()
	defer tx.parent.mu.Unlock()
	tx.parent.transactionRollbackCalls++
	return tx.parent.transactionRollbackErr
}

func TestActiveContainerImageIdentityLoadersUseOneReadSnapshot(t *testing.T) {
	tests := []struct {
		name        string
		responses   []queueFakeRows
		wantQueries int
		load        func(*FactStore) error
	}{
		{
			name:        "CI/CD identity pages",
			responses:   []queueFakeRows{{}},
			wantQueries: 1,
			load: func(store *FactStore) error {
				_, err := store.ListActiveCICDRunCorrelationFacts(
					context.Background(), []string{"sha256:snapshot"}, nil,
				)
				return err
			},
		},
		{
			name:        "SBOM legacy and identity streams",
			responses:   []queueFakeRows{{}, {}},
			wantQueries: 2,
			load: func(store *FactStore) error {
				_, err := store.ListActiveSBOMAttestationAttachmentFacts(
					context.Background(), []string{"sha256:snapshot"},
				)
				return err
			},
		},
		{
			name:        "supply chain branch statements and identity pages",
			responses:   make([]queueFakeRows, supplyChainImpactStatementsFor(factimpact.SubjectDigests)+1),
			wantQueries: supplyChainImpactStatementsFor(factimpact.SubjectDigests) + 1,
			load: func(store *FactStore) error {
				_, _, err := store.ListActiveSupplyChainImpactFacts(
					context.Background(),
					supplychaincore.SupplyChainImpactFactFilter{SubjectDigests: []string{"sha256:snapshot"}},
				)
				return err
			},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			database := &fakeExecQueryer{queryResponses: test.responses}
			if err := test.load(NewFactStore(database)); err != nil {
				t.Fatalf("load active facts: %v", err)
			}
			if database.beginReadOnlyRepeatableReadCalls != 1 {
				t.Fatalf("read-only repeatable-read begins = %d, want 1", database.beginReadOnlyRepeatableReadCalls)
			}
			if database.transactionQueryCalls != test.wantQueries {
				t.Fatalf("transaction queries = %d, want %d", database.transactionQueryCalls, test.wantQueries)
			}
			if database.transactionCommitCalls != 1 || database.transactionRollbackCalls != 0 {
				t.Fatalf(
					"transaction completion = commit:%d rollback:%d, want 1/0",
					database.transactionCommitCalls, database.transactionRollbackCalls,
				)
			}
		})
	}
}

func TestActiveContainerImageIdentityLoaderFailsClosedWithoutReadSnapshot(t *testing.T) {
	inner := &fakeExecQueryer{queryResponses: []queueFakeRows{{}}}
	database := execQueryerWithoutReadSnapshot{ExecQueryer: inner}

	_, err := NewFactStore(database).ListActiveCICDRunCorrelationFacts(
		context.Background(), []string{"sha256:snapshot"}, nil,
	)
	if err == nil || !strings.Contains(err.Error(), "read-only repeatable-read transactions") {
		t.Fatalf("loader error = %v, want missing read-snapshot capability", err)
	}
	if len(inner.queries) != 0 {
		t.Fatalf("queries without snapshot = %d, want 0", len(inner.queries))
	}
}

func TestActiveContainerImageIdentityLoaderRollsBackOnQueryFailure(t *testing.T) {
	database := &fakeExecQueryer{queryResponses: []queueFakeRows{{err: errors.New("query boom")}}}

	_, err := NewFactStore(database).ListActiveCICDRunCorrelationFacts(
		context.Background(), []string{"sha256:snapshot"}, nil,
	)
	if err == nil || !strings.Contains(err.Error(), "query boom") {
		t.Fatalf("loader error = %v, want query failure", err)
	}
	if database.transactionCommitCalls != 0 || database.transactionRollbackCalls != 1 {
		t.Fatalf(
			"transaction completion = commit:%d rollback:%d, want 0/1",
			database.transactionCommitCalls, database.transactionRollbackCalls,
		)
	}
}

func TestActiveContainerImageIdentityLoaderReturnsBeginFailure(t *testing.T) {
	database := &fakeExecQueryer{beginReadOnlyRepeatableReadErr: errors.New("begin boom")}

	_, err := NewFactStore(database).ListActiveCICDRunCorrelationFacts(
		context.Background(), []string{"sha256:snapshot"}, nil,
	)
	if err == nil || !strings.Contains(err.Error(), "begin boom") {
		t.Fatalf("loader error = %v, want begin failure", err)
	}
	if len(database.queries) != 0 || database.transactionCommitCalls != 0 || database.transactionRollbackCalls != 0 {
		t.Fatalf(
			"work after begin failure = queries:%d commit:%d rollback:%d, want 0/0/0",
			len(database.queries), database.transactionCommitCalls, database.transactionRollbackCalls,
		)
	}
}

func TestActiveContainerImageIdentityLoaderRollsBackOnCommitFailure(t *testing.T) {
	row := containerImageIdentitySupportFactRow(
		"repository:snapshot", "sha256:snapshot", 1,
		time.Date(2026, time.August, 1, 12, 0, 0, 0, time.UTC),
	)
	database := &fakeExecQueryer{
		queryResponses:       []queueFakeRows{{rows: [][]any{row}}},
		transactionCommitErr: errors.New("commit boom"),
	}

	loaded, err := NewFactStore(database).ListActiveCICDRunCorrelationFacts(
		context.Background(), []string{"sha256:snapshot"}, nil,
	)
	if err == nil || !strings.Contains(err.Error(), "commit boom") {
		t.Fatalf("loader error = %v, want commit failure", err)
	}
	if database.transactionCommitCalls != 1 || database.transactionRollbackCalls != 1 {
		t.Fatalf(
			"transaction completion = commit:%d rollback:%d, want 1/1",
			database.transactionCommitCalls, database.transactionRollbackCalls,
		)
	}
	if loaded != nil {
		t.Fatalf("loaded rows on failed commit = %d, want nil", len(loaded))
	}
}

func TestSupplyChainIdentityLoaderReturnsNoDataOnCommitFailure(t *testing.T) {
	row := containerImageIdentitySupportFactRow(
		"repository:snapshot", "sha256:snapshot", 1,
		time.Date(2026, time.August, 1, 12, 0, 0, 0, time.UTC),
	)
	// Every branch statement answers empty; the identity page that follows
	// them returns one row the failed commit must discard.
	responses := make([]queueFakeRows, supplyChainImpactStatementsFor(factimpact.SubjectDigests), supplyChainImpactStatementsFor(factimpact.SubjectDigests)+1)
	responses = append(responses, queueFakeRows{rows: [][]any{row}})
	database := &fakeExecQueryer{
		queryResponses:       responses,
		transactionCommitErr: errors.New("commit boom"),
	}

	loaded, truncated, err := NewFactStore(database).ListActiveSupplyChainImpactFacts(
		context.Background(),
		supplychaincore.SupplyChainImpactFactFilter{SubjectDigests: []string{"sha256:snapshot"}},
	)
	if err == nil || !strings.Contains(err.Error(), "commit boom") {
		t.Fatalf("loader error = %v, want commit failure", err)
	}
	if loaded != nil || truncated {
		t.Fatalf("failed-commit result = rows:%d truncated:%t, want nil/false", len(loaded), truncated)
	}
}

func TestActiveContainerImageIdentityLoaderJoinsRollbackFailure(t *testing.T) {
	database := &fakeExecQueryer{
		queryResponses:         []queueFakeRows{{err: errors.New("query boom")}},
		transactionRollbackErr: errors.New("rollback boom"),
	}

	_, err := NewFactStore(database).ListActiveCICDRunCorrelationFacts(
		context.Background(), []string{"sha256:snapshot"}, nil,
	)
	if err == nil || !strings.Contains(err.Error(), "query boom") ||
		!strings.Contains(err.Error(), "rollback boom") {
		t.Fatalf("loader error = %v, want joined query and rollback failures", err)
	}
}

func TestActiveContainerImageIdentityLoaderIgnoresAlreadyRolledBackCleanup(t *testing.T) {
	database := &fakeExecQueryer{
		queryResponses:         []queueFakeRows{{err: errors.New("query boom")}},
		transactionRollbackErr: sql.ErrTxDone,
	}

	_, err := NewFactStore(database).ListActiveCICDRunCorrelationFacts(
		context.Background(), []string{"sha256:snapshot"}, nil,
	)
	if err == nil || !strings.Contains(err.Error(), "query boom") {
		t.Fatalf("loader error = %v, want query failure", err)
	}
	if strings.Contains(err.Error(), sql.ErrTxDone.Error()) {
		t.Fatalf("loader error = %v, must not report database/sql auto-rollback as a second failure", err)
	}
}

func TestSBOMReadSnapshotRollsBackOnCrossStreamCollision(t *testing.T) {
	row := containerImageIdentitySupportFactRow(
		"repository:snapshot", "sha256:snapshot", 1,
		time.Date(2026, time.August, 1, 12, 0, 0, 0, time.UTC),
	)
	database := &fakeExecQueryer{queryResponses: []queueFakeRows{
		{rows: [][]any{row}},
		{rows: [][]any{row}},
	}}

	_, err := NewFactStore(database).ListActiveSBOMAttestationAttachmentFacts(
		context.Background(), []string{"sha256:snapshot"},
	)
	if err == nil || !strings.Contains(err.Error(), "duplicate fact ID") {
		t.Fatalf("loader error = %v, want cross-stream duplicate rejection", err)
	}
	if database.transactionCommitCalls != 0 || database.transactionRollbackCalls != 1 {
		t.Fatalf(
			"transaction completion = commit:%d rollback:%d, want 0/1",
			database.transactionCommitCalls, database.transactionRollbackCalls,
		)
	}
}

func TestActiveContainerImageIdentityEmptyFilterDoesNotBeginSnapshot(t *testing.T) {
	database := &fakeExecQueryer{}

	loaded, err := NewFactStore(database).ListActiveCICDRunCorrelationFacts(
		context.Background(), []string{"", "  "}, nil,
	)
	if err != nil {
		t.Fatalf("empty-filter load: %v", err)
	}
	if len(loaded) != 0 || database.beginReadOnlyRepeatableReadCalls != 0 || len(database.queries) != 0 {
		t.Fatalf(
			"empty-filter work = rows:%d begin:%d queries:%d, want 0/0/0",
			len(loaded), database.beginReadOnlyRepeatableReadCalls, len(database.queries),
		)
	}
}

// supplyChainImpactStatementsFor counts the catalog statements a filter with
// only param non-empty issues.
func supplyChainImpactStatementsFor(param factimpact.Param) int {
	count := 0
	for _, branch := range factimpact.Branches() {
		if slices.Contains(branch.RunWhen, param) {
			count++
		}
	}
	return count
}

type execQueryerWithoutReadSnapshot struct {
	db.ExecQueryer
}

var _ db.ExecQueryer = execQueryerWithoutReadSnapshot{}

func containerImageIdentitySupportFactRow(
	scopeID string,
	digest string,
	supportNumber int,
	observedAt time.Time,
) []any {
	factID := activefacts.ContainerImageIdentitySupportFactIDPrefix +
		hex.EncodeToString([]byte(scopeID)) + ":" +
		hex.EncodeToString([]byte(digest)) + ":" +
		fmt.Sprintf("%064x", supportNumber)
	return []any{
		factID,
		scopeID,
		"generation:cursor",
		"reducer_container_image_identity",
		"stable:" + factID,
		"1.0.0",
		"git",
		int64(1),
		"inferred",
		"git",
		"intent:cursor",
		"",
		"",
		observedAt,
		false,
		[]byte(`{"digest":"` + digest + `"}`),
	}
}
