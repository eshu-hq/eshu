// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package maintenance

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/eshu-hq/eshu/go/internal/reducer/maintenance/retention"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	containerimageretention "github.com/eshu-hq/eshu/go/internal/storage/postgres/retention/containerimage"
)

func TestLoadGenerationRetentionContainerImageSupportDeletesStaysOffByDefault(t *testing.T) {
	env := func(values map[string]string) func(string) string {
		return func(key string) string { return values[key] }
	}
	unset := LoadGenerationRetentionConfig(env(nil)).Runner.Policy
	require.False(t, unset.ContainerImageSupportRetentionDeletesEnabled)

	for _, junk := range []string{"ture", "enabled", " ", "2"} {
		policy := LoadGenerationRetentionConfig(env(map[string]string{
			retentionContainerImageSupportDeletesEnabledEnv: junk,
		})).Runner.Policy
		require.False(t, policy.ContainerImageSupportRetentionDeletesEnabled, "%q must leave deletes off", junk)
	}

	on := LoadGenerationRetentionConfig(env(map[string]string{
		retentionContainerImageSupportDeletesEnabledEnv: "true",
	})).Runner.Policy
	require.True(t, on.ContainerImageSupportRetentionDeletesEnabled)
}

func TestGenerationRetentionRunnerForWiresContainerImageSupportSweeper(t *testing.T) {
	cfg := GenerationRetentionConfig{
		Enabled: true,
		Runner:  LoadGenerationRetentionConfig(func(string) string { return "" }).Runner,
	}
	require.Nil(t, GenerationRetentionRunnerFor(&fakeReducerDB{}, nil, cfg, nil, nil).ContainerImageSupportSweeper)
	require.NotNil(t, GenerationRetentionRunnerFor(&fakeReducerBeginnerDB{}, nil, cfg, nil, nil).ContainerImageSupportSweeper)
	require.Equal(t, retention.ContainerImageSupportSkipLockTimeout, containerimageretention.SkipLockTimeout)
}

type containerImageSupportSweepFakeDB struct {
	sets       []string
	begun      int
	statements []string
}

func (d *containerImageSupportSweepFakeDB) Begin(context.Context) (db.Transaction, error) {
	d.begun++
	return &containerImageSupportSweepFakeTx{db: d}, nil
}

type containerImageSupportSweepFakeTx struct {
	db *containerImageSupportSweepFakeDB
}

func (tx *containerImageSupportSweepFakeTx) record(query string) {
	tx.db.statements = append(tx.db.statements, strings.SplitN(query, "\n", 2)[0])
}

func (tx *containerImageSupportSweepFakeTx) QueryContext(_ context.Context, query string, _ ...any) (db.Rows, error) {
	tx.record(query)
	switch {
	case strings.Contains(query, "container image support retention: census"):
		rows := make([][]any, 0, len(tx.db.sets))
		for _, id := range tx.db.sets {
			rows = append(rows, []any{id})
		}
		return &orphanSweepFakeRows{rows: rows}, nil
	case strings.Contains(query, "container image support retention: try-lock"):
		rows := make([][]any, 0, len(tx.db.sets))
		for _, id := range tx.db.sets {
			rows = append(rows, []any{id, true})
		}
		return &orphanSweepFakeRows{rows: rows}, nil
	case strings.Contains(query, "container image support retention: classify"):
		rows := make([][]any, 0, len(tx.db.sets))
		for _, id := range tx.db.sets {
			rows = append(rows, []any{id, true, true})
		}
		return &orphanSweepFakeRows{rows: rows}, nil
	case strings.Contains(query, "container image support retention: settle"):
		return &orphanSweepFakeRows{}, nil
	}
	return nil, fmt.Errorf("unexpected query: %s", query)
}

func (tx *containerImageSupportSweepFakeTx) ExecContext(_ context.Context, query string, _ ...any) (sql.Result, error) {
	tx.record(query)
	if strings.Contains(query, "container image support retention: delete supports") {
		return relationshipSweepFakeResult(9), nil
	}
	if strings.Contains(query, "container image support retention: delete support sets") {
		return relationshipSweepFakeResult(int64(len(tx.db.sets))), nil
	}
	return relationshipSweepFakeResult(0), nil
}

func (*containerImageSupportSweepFakeTx) Commit() error   { return nil }
func (*containerImageSupportSweepFakeTx) Rollback() error { return nil }

func TestContainerImageSupportRetentionSweeperCensusOnlyAndEnabled(t *testing.T) {
	dbOff := &containerImageSupportSweepFakeDB{sets: []string{"aa", "bb"}}
	resOff, err := containerImageSupportRetentionSweeper{database: dbOff}.SweepContainerImageSupports(
		context.Background(),
		retention.ContainerImageSupportSweepRequest{Deadline: 15 * time.Minute},
	)
	require.NoError(t, err)
	require.Equal(t, 1, dbOff.begun)
	require.Equal(t, int64(2), resOff.UnreferencedSets)
	require.Zero(t, resOff.Batches)
	for _, stmt := range dbOff.statements {
		require.NotContains(t, stmt, "delete")
	}

	dbOn := &containerImageSupportSweepFakeDB{sets: []string{"aa", "bb"}}
	resOn, err := containerImageSupportRetentionSweeper{database: dbOn}.SweepContainerImageSupports(
		context.Background(),
		retention.ContainerImageSupportSweepRequest{Deadline: 15 * time.Minute, Deletes: true},
	)
	require.NoError(t, err)
	require.Equal(t, 2, dbOn.begun)
	require.Equal(t, 2, resOn.SetsSwept)
	require.Equal(t, 1, resOn.Batches)
	require.Equal(t, int64(9), resOn.RowsSwept[containerimageretention.SupportsTable])
	require.Equal(t, int64(2), resOn.RowsSwept[containerimageretention.SupportSetsTable])
}
