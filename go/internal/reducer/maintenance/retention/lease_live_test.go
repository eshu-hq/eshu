// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package retention_test

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #10792: two-worker live PostgreSQL partition lease contention, release, and before/after IO pacing proof for GenerationRetentionRunner
//eshu:readiness:env ESHU_POSTGRES_DSN

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/stretchr/testify/require"

	"github.com/eshu-hq/eshu/go/internal/reducer/maintenance/retention"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	intentsstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/intents"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

type liveBlockingPruner struct {
	fn func(context.Context, retention.Policy) (retention.Result, error)
}

func (p *liveBlockingPruner) PruneSupersededGenerations(
	ctx context.Context,
	policy retention.Policy,
) (retention.Result, error) {
	return p.fn(ctx, policy)
}

func TestGenerationRetentionRunnerPartitionLeaseLivePostgres(t *testing.T) {
	dsn := os.Getenv("ESHU_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("ESHU_POSTGRES_DSN not set; skipping live Postgres retention lease proof")
	}

	db := postgresproof.OpenIsolatedSchema(t, dsn, "retention_lease", func(ctx context.Context, schemaDB *sql.DB) error {
		if _, err := schemaDB.ExecContext(ctx, intentsstore.SharedIntentSchemaSQL()); err != nil {
			return fmt.Errorf("apply shared intent schema: %w", err)
		}
		return nil
	})

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	var schemaName string
	require.NoError(t, db.QueryRowContext(ctx, `SELECT current_schema()`).Scan(&schemaName))
	require.NotEqual(t, "public", schemaName, "retention lease proof must run in an isolated schema, not public")

	leaseStore := intentsstore.NewSharedIntentStore(postgres.SQLDB{DB: db})

	entered := make(chan struct{})
	proceed := make(chan struct{})
	var active atomic.Int32
	var maxActive atomic.Int32
	var runsB atomic.Int32
	var (
		logMuB  sync.Mutex
		logBufB bytes.Buffer
	)

	runnerA := &retention.Runner{
		Pruner: &liveBlockingPruner{
			fn: func(_ context.Context, _ retention.Policy) (retention.Result, error) {
				cur := active.Add(1)
				for {
					prev := maxActive.Load()
					if cur <= prev || maxActive.CompareAndSwap(prev, cur) {
						break
					}
				}
				defer active.Add(-1)
				close(entered)
				<-proceed
				return retention.Result{
					GenerationsPruned: 1,
					RowsPruned:        map[string]int64{"scope_generations": 1},
				}, nil
			},
		},
		LeaseManager: leaseStore,
		Config: retention.Config{
			PollInterval: time.Hour,
			LeaseOwner:   "live-test-general:1",
			LeaseTTL:     5 * time.Minute,
		},
	}

	runnerB := &retention.Runner{
		Pruner: &liveBlockingPruner{
			fn: func(_ context.Context, _ retention.Policy) (retention.Result, error) {
				runsB.Add(1)
				return retention.Result{
					GenerationsPruned: 1,
					RowsPruned:        map[string]int64{"scope_generations": 1},
				}, nil
			},
		},
		LeaseManager: leaseStore,
		Config: retention.Config{
			PollInterval: time.Hour,
			LeaseOwner:   "live-test-vulnerability:2",
			LeaseTTL:     5 * time.Minute,
		},
		Logger: slog.New(slog.NewTextHandler(&lockedWriter{mu: &logMuB, w: &logBufB}, nil)),
	}

	type outcome struct {
		res retention.Result
		err error
	}
	doneA := make(chan outcome, 1)
	go func() {
		res, runErr := runnerA.RunOnce(ctx)
		doneA <- outcome{res: res, err: runErr}
	}()

	<-entered

	// Verify the live Postgres lease row is held by runnerA.
	var heldOwner sql.NullString
	err := db.QueryRowContext(
		ctx,
		`SELECT lease_owner FROM shared_projection_partition_leases
		 WHERE projection_domain = 'generation_retention' AND partition_id = 0 AND partition_count = 1`,
	).Scan(&heldOwner)
	require.NoError(t, err)
	require.True(t, heldOwner.Valid)
	require.Equal(t, "live-test-general:1", heldOwner.String)

	// Runner B must observe contention and skip without invoking its pruner.
	resB, errB := runnerB.RunOnce(ctx)
	require.NoError(t, errB)
	require.False(t, resB.LeaseAcquired)
	require.Equal(t, int32(0), runsB.Load())
	// The skip is asserted here, with runnerA parked inside its pruner, because
	// this is the only point where contention is certain. The free-running bench
	// below holds the lease too briefly to guarantee that the runners collide.
	logMuB.Lock()
	skipLines := strings.Count(logBufB.String(), "generation retention partition lease held by another owner")
	logMuB.Unlock()
	require.Equal(t, 1, skipLines, "runner B must log exactly one lease contention skip")

	// Release runnerA and confirm Postgres lease is cleared on exit.
	close(proceed)
	outA := <-doneA
	require.NoError(t, outA.err)
	require.True(t, outA.res.LeaseAcquired)
	require.Equal(t, int32(1), maxActive.Load())

	// Runner B must now acquire the released lease and execute.
	resB2, errB2 := runnerB.RunOnce(ctx)
	require.NoError(t, errB2)
	require.True(t, resB2.LeaseAcquired)
	require.Equal(t, int32(1), runsB.Load())

	// After Runner B finishes, lease must be released again.
	var afterOwner sql.NullString
	err = db.QueryRowContext(
		ctx,
		`SELECT lease_owner FROM shared_projection_partition_leases
		 WHERE projection_domain = 'generation_retention' AND partition_id = 0 AND partition_count = 1`,
	).Scan(&afterOwner)
	require.NoError(t, err)
	require.False(t, afterOwner.Valid, "lease_owner should be NULL after clean release")

	t.Run("before_vs_after_io_and_concurrency", func(t *testing.T) {
		runRetentionBeforeAfterLivePostgres(t, dsn, db)
	})
}
