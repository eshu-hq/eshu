// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package maintenance

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	supplychainindex "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/chain/index"
	supplyevidence "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/evidence"
)

// TestLegacyVulnIntelRetractAdvisoryLockIDUnique pins the P2 polish lock-ID
// contract: the retraction sweep elects on 10885, distinct from every other
// supports-backfill leadership lock (10880..10884) so two sweeps never elect
// on the same advisory lock.
func TestLegacyVulnIntelRetractAdvisoryLockIDUnique(t *testing.T) {
	t.Parallel()

	for _, other := range []int{
		10880,               // retired supports backfill lock id (#12921)
		10881, 10882, 10883, // retired stable-key/key-presence/owner-scope v1 fill lock ids (#12921)
		assetIndexBackfillLockID,
	} {
		if legacyVulnIntelRetractAdvisoryLockID == other {
			t.Fatalf("legacy vuln-intel retract lock id %d collides with %d", legacyVulnIntelRetractAdvisoryLockID, other)
		}
	}
	if legacyVulnIntelRetractAdvisoryLockID != 10885 {
		t.Fatalf("legacy vuln-intel retract lock id = %d, want 10885", legacyVulnIntelRetractAdvisoryLockID)
	}
}

// TestLegacyVulnIntelRetractEnabled pins the consumer gate: only the
// maintenance runner (consumerAllowed) with vuln-intel cutover enabled runs
// the sweep. Cutover defaults on when unset (#12921); an explicit false or a
// non-maintenance lane keeps the sweep idle.
func TestLegacyVulnIntelRetractEnabled(t *testing.T) {
	t.Parallel()

	cutoverOn := func(string) string { return "true" }
	cutoverOff := func(string) string { return "false" }
	cutoverUnset := func(string) string { return "" }
	for _, tc := range []struct {
		name     string
		consumer bool
		getenv   func(string) string
		want     bool
	}{
		{"maintenance with cutover runs", true, cutoverOn, true},
		{"maintenance with cutover unset runs by default", true, cutoverUnset, true},
		{"cutover disabled is idle", true, cutoverOff, false},
		{"non-maintenance never runs", false, cutoverOn, false},
		{"non-maintenance with cutover unset never runs", false, cutoverUnset, false},
		{"neither runs", false, cutoverOff, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := legacyVulnIntelRetractEnabled(tc.consumer, tc.getenv); got != tc.want {
				t.Fatalf("legacyVulnIntelRetractEnabled(consumer=%v) = %v, want %v", tc.consumer, got, tc.want)
			}
		})
	}
}

// TestStartLegacyVulnIntelRetractDisabledIsNoOp proves a disabled sweep
// costs zero work: the waiter returns without touching the database.
func TestStartLegacyVulnIntelRetractDisabledIsNoOp(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	for _, tc := range []struct {
		name     string
		consumer bool
		getenv   func(string) string
	}{
		{"cutover disabled", true, func(string) string { return "false" }},
		{"non-maintenance", false, func(string) string { return "true" }},
		{"non-maintenance cutover unset", false, func(string) string { return "" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			done := make(chan struct{})
			go func() {
				defer close(done)
				wait := startLegacyVulnIntelRetractIfCutoverEnabled(ctx, tc.consumer, tc.getenv, nil, nil, nil)
				wait()
			}()
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Fatal("disabled retraction sweep waiter did not return, want immediate no-op")
			}
		})
	}
}

var errRetractStepSentinel = errors.New("sentinel step probe failure")

type retractStepFakeRows struct {
	rows    [][]any
	err     error
	scanErr error
	index   int
}

func (r *retractStepFakeRows) Next() bool { return r.index < len(r.rows) }

func (r *retractStepFakeRows) Scan(dest ...any) error {
	if r.scanErr != nil {
		return r.scanErr
	}
	if r.index >= len(r.rows) {
		return errors.New("scan called without row")
	}
	row := r.rows[r.index]
	if len(dest) != len(row) {
		return errors.New("scan destination count mismatch")
	}
	for i := range dest {
		switch target := dest[i].(type) {
		case *string:
			value, ok := row[i].(string)
			if !ok {
				return errors.New("row type is not string")
			}
			*target = value
		case *bool:
			value, ok := row[i].(bool)
			if !ok {
				return errors.New("row type is not bool")
			}
			*target = value
		case *int:
			value, ok := row[i].(int64)
			if !ok {
				return errors.New("row type is not int64 for int target")
			}
			*target = int(value)
		case *int64:
			value, ok := row[i].(int64)
			if !ok {
				return errors.New("row type is not int64")
			}
			*target = value
		case *float64:
			value, ok := row[i].(float64)
			if !ok {
				return errors.New("row type is not float64")
			}
			*target = value
		default:
			return errors.New("unsupported scan target")
		}
	}
	r.index++
	return nil
}

func (r *retractStepFakeRows) Err() error { return r.err }

func (r *retractStepFakeRows) Close() error { return nil }

type retractStepFakeDB struct {
	queries   []string
	responses []retractStepFakeRows
	err       error
}

func (f *retractStepFakeDB) QueryContext(_ context.Context, query string, _ ...any) (db.Rows, error) {
	f.queries = append(f.queries, query)
	if f.err != nil {
		return nil, f.err
	}
	if len(f.responses) == 0 {
		return nil, errors.New("unexpected query: " + query)
	}
	resp := f.responses[0]
	f.responses = f.responses[1:]
	return &resp, nil
}

func (f *retractStepFakeDB) ExecContext(_ context.Context, query string, _ ...any) (sql.Result, error) {
	return nil, errors.New("unexpected exec: " + query)
}

// TestRunLegacyVulnIntelRetractStepNotReadyReturnsNil proves the fail-closed
// waiting state: cutover-not-ready logs and returns nil (idle), never an
// error, and deletes nothing.
func TestRunLegacyVulnIntelRetractStepNotReadyReturnsNil(t *testing.T) {
	t.Parallel()

	probeDB := &retractStepFakeDB{responses: []retractStepFakeRows{
		{rows: [][]any{{float64(0)}}},
		{rows: [][]any{{false}}},
	}}
	storeDB := &retractStepFakeDB{responses: []retractStepFakeRows{
		{rows: [][]any{{int64(0)}}},
	}}
	store := supplychainindex.NewStore(storeDB)
	probe := supplyevidence.StableKeyFillProbe{DB: probeDB}
	completed, err := runLegacyVulnIntelRetractStep(context.Background(), store, probe, retractStepLimits(), defaultLegacyVulnIntelRetractConfig(), nil)
	if err != nil {
		t.Fatalf("runLegacyVulnIntelRetractStep() error = %v, want nil waiting state", err)
	}
	if !completed {
		t.Fatal("runLegacyVulnIntelRetractStep() completed = false, want idle-true while cutover is not ready")
	}
	if len(storeDB.queries) == 0 {
		t.Fatal("cutover readiness was never read, want the fail-closed gate to run")
	}
}

// TestRunLegacyVulnIntelRetractStepPausedSkipsWork proves the replica-lag /
// index-build pause: while the probe reports a pause reason the step does no
// retraction work and idles.
func TestRunLegacyVulnIntelRetractStepPausedSkipsWork(t *testing.T) {
	t.Parallel()

	probeDB := &retractStepFakeDB{responses: []retractStepFakeRows{
		{rows: [][]any{{float64(0)}}},
		{rows: [][]any{{true}}},
	}}
	storeDB := &retractStepFakeDB{}
	store := supplychainindex.NewStore(storeDB)
	probe := supplyevidence.StableKeyFillProbe{DB: probeDB}
	completed, err := runLegacyVulnIntelRetractStep(context.Background(), store, probe, retractStepLimits(), defaultLegacyVulnIntelRetractConfig(), nil)
	if err != nil {
		t.Fatalf("runLegacyVulnIntelRetractStep() error = %v, want nil while paused", err)
	}
	if !completed {
		t.Fatal("runLegacyVulnIntelRetractStep() completed = false, want idle-true while paused")
	}
	if len(storeDB.queries) != 0 {
		t.Fatalf("store queries = %d, want 0 while the pause check holds the step back", len(storeDB.queries))
	}
}

// TestRunLegacyVulnIntelRetractStepErrorPropagates proves a readiness probe
// failure is an error, not a silent idle.
func TestRunLegacyVulnIntelRetractStepErrorPropagates(t *testing.T) {
	t.Parallel()

	probeDB := &retractStepFakeDB{responses: []retractStepFakeRows{
		{rows: [][]any{{float64(0)}}},
		{rows: [][]any{{false}}},
	}}
	storeDB := &retractStepFakeDB{err: errRetractStepSentinel}
	store := supplychainindex.NewStore(storeDB)
	probe := supplyevidence.StableKeyFillProbe{DB: probeDB}
	if _, err := runLegacyVulnIntelRetractStep(context.Background(), store, probe, retractStepLimits(), defaultLegacyVulnIntelRetractConfig(), nil); !errors.Is(err, errRetractStepSentinel) {
		t.Fatalf("error = %v, want wrapped %v", err, errRetractStepSentinel)
	}
}

// TestLegacyVulnIntelRetractWaitAfterStep pins the P1 #4 spin fix: a lost
// advisory-lock election (!ran), a completed sweep, and any error all idle
// on cfg.Poll; only a leader with remaining work fast-polls.
func TestLegacyVulnIntelRetractWaitAfterStep(t *testing.T) {
	t.Parallel()

	cfg := defaultLegacyVulnIntelRetractConfig()
	for _, tc := range []struct {
		name      string
		ran       bool
		completed bool
		err       error
		want      time.Duration
	}{
		{"lost election idles", false, false, nil, cfg.Poll},
		{"lost election with work idles", false, false, errors.New("boom"), cfg.Poll},
		{"completed sweep idles", true, true, nil, cfg.Poll},
		{"not-ready idle", true, true, nil, cfg.Poll},
		{"step error idles", true, false, errors.New("boom"), cfg.Poll},
		{"leader with work fast-polls", true, false, nil, supportsBackfillFastPoll},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := legacyVulnIntelRetractWaitAfterStep(cfg, tc.ran, tc.completed, tc.err); got != tc.want {
				t.Fatalf("wait = %v, want %v", got, tc.want)
			}
		})
	}
	if got := legacyVulnIntelRetractWaitAfterStep(cfg, false, false, nil); got < cfg.Poll {
		t.Fatalf("lost-election wait = %v, want >= idle poll %v", got, cfg.Poll)
	}
}
