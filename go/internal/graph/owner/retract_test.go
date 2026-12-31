// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package owner

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	cloudevidence "github.com/eshu-hq/eshu/go/internal/storage/postgres/cloud/evidence"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/graph/owner"
)

// fakeRetractStore is an in-memory graphNodeOwnerResolver for the #6887
// retract path: it records every LockUIDs and ReleaseOwnedUIDs call against
// the fake transaction and always grants ownership on ResolveOwnedUIDs (the
// write path is not under test here).
type fakeRetractStore struct {
	mu       sync.Mutex
	locked   [][]string
	released [][]string
}

func (f *fakeRetractStore) ResolveOwnedUIDs(
	_ context.Context,
	_ db.ExecQueryer,
	entries []ownerstore.GraphNodeOwnerEntry,
	_ time.Time,
) (map[string]struct{}, int, error) {
	owned := make(map[string]struct{}, len(entries))
	for _, e := range entries {
		owned[e.UID] = struct{}{}
	}
	return owned, 0, nil
}

func (f *fakeRetractStore) LockUIDs(_ context.Context, _ db.ExecQueryer, uids []string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.locked = append(f.locked, slices.Clone(uids))
	return nil
}

func (f *fakeRetractStore) ReleaseOwnedUIDs(_ context.Context, _ db.ExecQueryer, uids []string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.released = append(f.released, slices.Clone(uids))
	return nil
}

// retractDeleter records every delete call in order.
type retractDeleter struct {
	mu    sync.Mutex
	calls [][]string
	err   error
}

func (d *retractDeleter) delete(_ context.Context, uids []string, _ string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.calls = append(d.calls, slices.Clone(uids))
	return d.err
}

// aliveSet returns a nodeLivenessFunc reporting exactly alive as live.
func aliveSet(alive ...string) nodeLivenessFunc {
	set := make(map[string]struct{}, len(alive))
	for _, uid := range alive {
		set[uid] = struct{}{}
	}
	return func(context.Context, db.ExecQueryer, []string) (map[string]struct{}, error) {
		return set, nil
	}
}

func newRetractGate(beginner *fakeChunkBeginner, store *fakeRetractStore) *Gate {
	return &Gate{database: beginner, store: store}
}

// TestGateRetractDeadUIDsDeletesOnlyDead is the #6887 core contract: of the
// candidate uids, the live ones (still admitted in some scope's current
// generation) are never deleted and never released, while the dead ones are
// released from the ledger and deleted under the same per-uid lock.
func TestGateRetractDeadUIDsDeletesOnlyDead(t *testing.T) {
	t.Parallel()

	beginner := &fakeChunkBeginner{}
	store := &fakeRetractStore{}
	deleter := &retractDeleter{}
	gate := newRetractGate(beginner, store)

	retracted, err := gate.RetractDeadUIDs(
		context.Background(), "cloud", []string{"uid-dead", "uid-live"}, "reducer/aws-resources",
		aliveSet("uid-live"), deleter.delete,
	)
	if err != nil {
		t.Fatalf("RetractDeadUIDs returned error: %v", err)
	}
	if retracted != 1 {
		t.Fatalf("retracted = %d, want 1", retracted)
	}
	if len(deleter.calls) != 1 || len(deleter.calls[0]) != 1 || deleter.calls[0][0] != "uid-dead" {
		t.Fatalf("delete calls = %v, want exactly [[uid-dead]]", deleter.calls)
	}
	if len(store.released) != 1 || len(store.released[0]) != 1 || store.released[0][0] != "uid-dead" {
		t.Fatalf("released = %v, want exactly [[uid-dead]]", store.released)
	}
	if beginner.calls() != 1 {
		t.Fatalf("transactions = %d, want 1", beginner.calls())
	}
	if !beginner.txs[0].committed {
		t.Fatal("chunk transaction was not committed")
	}
}

// TestGateRetractDeadUIDsSkipsDeleteWhenAllAlive proves the no-over-delete
// direction: every candidate live means no ledger release, no graph delete,
// but the lock-holding transaction still commits.
func TestGateRetractDeadUIDsSkipsDeleteWhenAllAlive(t *testing.T) {
	t.Parallel()

	beginner := &fakeChunkBeginner{}
	store := &fakeRetractStore{}
	deleter := &retractDeleter{}
	gate := newRetractGate(beginner, store)

	retracted, err := gate.RetractDeadUIDs(
		context.Background(), "cloud", []string{"uid-a", "uid-b"}, "reducer/aws-resources",
		aliveSet("uid-a", "uid-b"), deleter.delete,
	)
	if err != nil {
		t.Fatalf("RetractDeadUIDs returned error: %v", err)
	}
	if retracted != 0 {
		t.Fatalf("retracted = %d, want 0", retracted)
	}
	if len(deleter.calls) != 0 {
		t.Fatalf("delete calls = %v, want none", deleter.calls)
	}
	if len(store.released) != 0 {
		t.Fatalf("released = %v, want none", store.released)
	}
	if !beginner.txs[0].committed {
		t.Fatal("lock-holding transaction was not committed")
	}
}

// TestGateRetractDeadUIDsEmptyIsNoOp opens no transaction and deletes nothing.
func TestGateRetractDeadUIDsEmptyIsNoOp(t *testing.T) {
	t.Parallel()

	beginner := &fakeChunkBeginner{}
	store := &fakeRetractStore{}
	deleter := &retractDeleter{}
	gate := newRetractGate(beginner, store)

	retracted, err := gate.RetractDeadUIDs(
		context.Background(), "cloud", nil, "reducer/aws-resources",
		aliveSet(), deleter.delete,
	)
	if err != nil {
		t.Fatalf("RetractDeadUIDs returned error: %v", err)
	}
	if retracted != 0 {
		t.Fatalf("retracted = %d, want 0", retracted)
	}
	if beginner.calls() != 0 {
		t.Fatalf("transactions = %d, want 0", beginner.calls())
	}
	if len(deleter.calls) != 0 {
		t.Fatalf("delete calls = %v, want none", deleter.calls)
	}
}

// TestGateRetractDeadUIDsDeletesInSortedOrder pins determinism: the delete
// batches run in sorted uid order regardless of candidate input order, so
// retries and replays converge on the same statement sequence.
func TestGateRetractDeadUIDsDeletesInSortedOrder(t *testing.T) {
	t.Parallel()

	beginner := &fakeChunkBeginner{}
	store := &fakeRetractStore{}
	deleter := &retractDeleter{}
	gate := newRetractGate(beginner, store)

	uids := []string{"uid-c", "uid-a", "uid-b"}
	if _, err := gate.RetractDeadUIDs(
		context.Background(), "cloud", uids, "reducer/aws-resources",
		aliveSet(), deleter.delete,
	); err != nil {
		t.Fatalf("RetractDeadUIDs returned error: %v", err)
	}
	if len(deleter.calls) != 1 {
		t.Fatalf("delete calls = %v, want 1 sorted batch", deleter.calls)
	}
	want := []string{"uid-a", "uid-b", "uid-c"}
	if !slices.Equal(deleter.calls[0], want) {
		t.Fatalf("delete batch = %v, want sorted %v", deleter.calls[0], want)
	}
	if !slices.Equal(uids, []string{"uid-c", "uid-a", "uid-b"}) {
		t.Fatalf("input slice was mutated: %v", uids)
	}
}

// TestGateRetractDeadUIDsRollsBackOnLivenessError proves fail-closed: a
// live-check failure deletes nothing and rolls the chunk back (no release).
func TestGateRetractDeadUIDsRollsBackOnLivenessError(t *testing.T) {
	t.Parallel()

	beginner := &fakeChunkBeginner{}
	store := &fakeRetractStore{}
	deleter := &retractDeleter{}
	gate := newRetractGate(beginner, store)

	livenessErr := errors.New("liveness probe failed")
	_, err := gate.RetractDeadUIDs(
		context.Background(), "cloud", []string{"uid-x"}, "reducer/aws-resources",
		func(context.Context, db.ExecQueryer, []string) (map[string]struct{}, error) {
			return nil, livenessErr
		}, deleter.delete,
	)
	if !errors.Is(err, livenessErr) {
		t.Fatalf("err = %v, want liveness failure", err)
	}
	if len(deleter.calls) != 0 {
		t.Fatalf("delete calls = %v, want none on liveness error", deleter.calls)
	}
	if len(store.released) != 0 {
		t.Fatalf("released = %v, want none on liveness error", store.released)
	}
	if !beginner.txs[0].rolledBack || beginner.txs[0].committed {
		t.Fatal("chunk transaction must roll back on liveness error")
	}
}

// TestGateRetractDeadUIDsRollsBackOnDeleteError proves the ledger release
// never commits without its graph delete: a delete failure rolls the whole
// chunk (including the release) back so a retry re-proves liveness.
func TestGateRetractDeadUIDsRollsBackOnDeleteError(t *testing.T) {
	t.Parallel()

	beginner := &fakeChunkBeginner{}
	store := &fakeRetractStore{}
	deleter := &retractDeleter{err: errors.New("graph delete failed")}
	gate := newRetractGate(beginner, store)

	if _, err := gate.RetractDeadUIDs(
		context.Background(), "cloud", []string{"uid-x"}, "reducer/aws-resources",
		aliveSet(), deleter.delete,
	); err == nil {
		t.Fatal("RetractDeadUIDs with failing deleter = nil, want error")
	}
	if !beginner.txs[0].rolledBack || beginner.txs[0].committed {
		t.Fatal("chunk transaction must roll back on delete error")
	}
}

// TestGateRetractDeadUIDsSkipsWithoutLedger pins fail-closed: with no ledger
// wired there is no per-uid lock and no in-transaction live-check, so the
// retract issues nothing — the failure mode is today's stale node, never an
// over-delete. Production always wires the ledger.
func TestGateRetractDeadUIDsSkipsWithoutLedger(t *testing.T) {
	t.Parallel()

	deleter := &retractDeleter{}
	var gate *Gate

	retracted, err := gate.RetractDeadUIDs(
		context.Background(), "cloud", []string{"uid-x"}, "reducer/aws-resources",
		aliveSet(), deleter.delete,
	)
	if err != nil {
		t.Fatalf("RetractDeadUIDs returned error: %v", err)
	}
	if retracted != 0 {
		t.Fatalf("retracted = %d, want 0 without ledger", retracted)
	}
	if len(deleter.calls) != 0 {
		t.Fatalf("delete calls = %v, want none without ledger", deleter.calls)
	}

	gate = NewGate(nil)
	retracted, err = gate.RetractDeadUIDs(
		context.Background(), "cloud", []string{"uid-y"}, "reducer/aws-resources",
		aliveSet(), deleter.delete,
	)
	if err != nil {
		t.Fatalf("RetractDeadUIDs returned error: %v", err)
	}
	if retracted != 0 {
		t.Fatalf("retracted = %d, want 0 without database", retracted)
	}
	if len(deleter.calls) != 0 {
		t.Fatalf("delete calls = %v, want none without database", deleter.calls)
	}
}

// TestGateRetractDeadUIDsChunksAtLockChunkSize is the #5007 P2-1 bound for
// the delete path: lockChunkSize+1 candidates open exactly two transactions,
// so no single transaction can exhaust the advisory-lock table.
func TestGateRetractDeadUIDsChunksAtLockChunkSize(t *testing.T) {
	t.Parallel()

	beginner := &fakeChunkBeginner{}
	store := &fakeRetractStore{}
	deleter := &retractDeleter{}
	gate := newRetractGate(beginner, store)

	uids := make([]string, 0, lockChunkSize+1)
	for i := 0; i < lockChunkSize+1; i++ {
		uids = append(uids, fmt.Sprintf("uid-%05d", i))
	}
	retracted, err := gate.RetractDeadUIDs(
		context.Background(), "cloud", uids, "reducer/aws-resources",
		aliveSet(), deleter.delete,
	)
	if err != nil {
		t.Fatalf("RetractDeadUIDs returned error: %v", err)
	}
	if retracted != lockChunkSize+1 {
		t.Fatalf("retracted = %d, want %d", retracted, lockChunkSize+1)
	}
	if beginner.calls() != 2 {
		t.Fatalf("transactions = %d, want 2", beginner.calls())
	}
	for _, tx := range beginner.txs {
		if !tx.committed {
			t.Fatal("every chunk transaction must commit")
		}
	}
}

// recordingHandler collects slog records so a test can assert the retract's
// operator warnings without touching the process default logger.
type recordingHandler struct {
	mu      sync.Mutex
	records []slog.Record
}

func (h *recordingHandler) Enabled(context.Context, slog.Level) bool { return true }

func (h *recordingHandler) Handle(_ context.Context, r slog.Record) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.records = append(h.records, r.Clone())
	return nil
}

func (h *recordingHandler) WithAttrs([]slog.Attr) slog.Handler { return h }

func (h *recordingHandler) WithGroup(string) slog.Handler { return h }

// TestGateRetractDeadUIDsLogsGhostOnDeleteError pins the operator signal for
// a failed graph delete: the ledger release rolls back while any earlier
// delete batch stayed gone, so the warning must carry the family and the
// exact uid set to reconcile, and the returned error must be attributable
// to the delete step.
func TestGateRetractDeadUIDsLogsGhostOnDeleteError(t *testing.T) {
	t.Parallel()

	beginner := &fakeChunkBeginner{}
	store := &fakeRetractStore{}
	deleter := &retractDeleter{err: errors.New("graph delete failed")}
	handler := &recordingHandler{}
	gate := newRetractGate(beginner, store)
	gate.Logger = slog.New(handler)

	_, err := gate.RetractDeadUIDs(
		context.Background(), "cloud", []string{"uid-b", "uid-a"}, "reducer/aws-resources",
		aliveSet(), deleter.delete,
	)
	if err == nil {
		t.Fatal("RetractDeadUIDs with failing deleter = nil, want error")
	}
	if !strings.Contains(err.Error(), "graphowner: delete retract nodes for cloud") {
		t.Fatalf("error = %q, want the delete step named", err)
	}
	if !beginner.txs[0].rolledBack || beginner.txs[0].committed {
		t.Fatal("chunk transaction must roll back on delete error")
	}
	handler.mu.Lock()
	defer handler.mu.Unlock()
	if len(handler.records) != 1 || handler.records[0].Level != slog.LevelWarn {
		t.Fatalf("records = %d, want exactly one warning", len(handler.records))
	}
	var family string
	var uids any
	handler.records[0].Attrs(func(a slog.Attr) bool {
		switch a.Key {
		case "family":
			family = a.Value.String()
		case "uids":
			uids = a.Value.Any()
		}
		return true
	})
	if family != "cloud" {
		t.Fatalf("warning family = %q, want cloud", family)
	}
	got, ok := uids.([]string)
	if !ok || !slices.Equal(got, []string{"uid-a", "uid-b"}) {
		t.Fatalf("warning uids = %v, want the sorted dead set [uid-a uid-b]", uids)
	}
}

// TestCloudResourceRetracterRefusesBeforeLockingWhenAdmissionUndrained pins
// the pre-lock fence: a refusal returns the sentinel-wrapping error before
// LockUIDs is ever called, using one short rolled-back transaction and no
// delete, so a routine multi-scope race costs one index probe and no lock
// churn on the write path.
func TestCloudResourceRetracterRefusesBeforeLockingWhenAdmissionUndrained(t *testing.T) {
	t.Parallel()

	beginner := &fakeChunkBeginner{}
	store := &fakeRetractStore{}
	deleter := &retractDeleter{}
	gate := newRetractGate(beginner, store)
	retracter := &CloudResourceRetracter{
		gate:        gate,
		deleteNodes: deleter.delete,
		requireDrained: func(context.Context, db.ExecQueryer, cloudevidence.CloudAdmissionDrainFilter) error {
			return fmt.Errorf("%w: scope-b/gen-2=pending", reducercontract.ErrCloudAdmissionUndrained)
		},
	}

	retracted, err := retracter.RetractDeadCloudResourceNodes(
		context.Background(), []string{"uid-a", "uid-b"}, "reducer/aws-resources")
	if !errors.Is(err, reducercontract.ErrCloudAdmissionUndrained) {
		t.Fatalf("err = %v, want the undrained sentinel", err)
	}
	if retracted != 0 {
		t.Fatalf("retracted = %d, want 0", retracted)
	}
	if len(store.locked) != 0 {
		t.Fatalf("LockUIDs calls = %v, want none before the fence passes", store.locked)
	}
	if len(deleter.calls) != 0 {
		t.Fatalf("delete calls = %v, want none", deleter.calls)
	}
	if beginner.calls() != 1 || !beginner.txs[0].rolledBack || beginner.txs[0].committed {
		t.Fatalf("fence transaction: calls=%d txs=%+v, want one rolled-back transaction", beginner.calls(), beginner.txs)
	}
}

type pendingCloudAdmissionRow struct {
	provider     string
	scopeID      string
	generationID string
	status       string
}

type fakeAdmissionQueryRows struct {
	rows [][]any
	idx  int
}

func (r *fakeAdmissionQueryRows) Next() bool {
	if r.idx >= len(r.rows) {
		return false
	}
	r.idx++
	return true
}

func (r *fakeAdmissionQueryRows) Scan(dest ...any) error {
	row := r.rows[r.idx-1]
	for i := range dest {
		ptr, ok := dest[i].(*string)
		if !ok {
			return fmt.Errorf("unexpected scan dest %T", dest[i])
		}
		*ptr = row[i].(string)
	}
	return nil
}

func (r *fakeAdmissionQueryRows) Err() error   { return nil }
func (r *fakeAdmissionQueryRows) Close() error { return nil }

type fakeAdmissionFenceTx struct {
	pending    []pendingCloudAdmissionRow
	aliveUIDs  map[string]struct{}
	queries    []string
	queryArgs  [][]any
	committed  bool
	rolledBack bool
}

func (tx *fakeAdmissionFenceTx) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return nil, nil
}

func (tx *fakeAdmissionFenceTx) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	tx.queries = append(tx.queries, query)
	tx.queryArgs = append(tx.queryArgs, slices.Clone(args))

	filterMatches := func(row pendingCloudAdmissionRow, provider, scopePrefix string) bool {
		if provider != "" && row.provider != provider {
			return false
		}
		if scopePrefix != "" && row.scopeID != scopePrefix && !strings.HasPrefix(row.scopeID, scopePrefix+":") {
			return false
		}
		return true
	}

	// Pre-lock admission-drain probe vs in-transaction fenced liveness probe.
	if strings.Contains(query, "'undrained' AS kind") {
		var provider, scopePrefix string
		if len(args) >= 2 {
			provider, _ = args[1].(string)
		}
		if len(args) >= 3 {
			scopePrefix, _ = args[2].(string)
		}
		var out [][]any
		for _, row := range tx.pending {
			if filterMatches(row, provider, scopePrefix) {
				out = append(out, []any{"undrained", fmt.Sprintf("%s/%s=%s", row.scopeID, row.generationID, row.status)})
			}
		}
		if uids, ok := args[0].([]string); ok {
			for _, uid := range uids {
				if _, live := tx.aliveUIDs[uid]; live {
					out = append(out, []any{"alive", uid})
				}
			}
		}
		return &fakeAdmissionQueryRows{rows: out}, nil
	}

	var provider, scopePrefix string
	if len(args) >= 1 {
		provider, _ = args[0].(string)
	}
	if len(args) >= 2 {
		scopePrefix, _ = args[1].(string)
	}
	var out [][]any
	for _, row := range tx.pending {
		if filterMatches(row, provider, scopePrefix) {
			out = append(out, []any{fmt.Sprintf("%s/%s=%s", row.scopeID, row.generationID, row.status)})
		}
	}
	return &fakeAdmissionQueryRows{rows: out}, nil
}

func (tx *fakeAdmissionFenceTx) Commit() error   { tx.committed = true; return nil }
func (tx *fakeAdmissionFenceTx) Rollback() error { tx.rolledBack = true; return nil }

type fakeAdmissionFenceBeginner struct {
	mu        sync.Mutex
	pending   []pendingCloudAdmissionRow
	aliveUIDs map[string]struct{}
	txs       []*fakeAdmissionFenceTx
}

func (b *fakeAdmissionFenceBeginner) Begin(context.Context) (db.Transaction, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	tx := &fakeAdmissionFenceTx{
		pending:   b.pending,
		aliveUIDs: b.aliveUIDs,
	}
	b.txs = append(b.txs, tx)
	return tx, nil
}

// TestCloudResourceRetracterScopesAdmissionDrainByProvider proves that
// cloudflare_resource_materialization completes dead-node retraction even when
// unrelated AWS cloud_inventory_admission generations are pending, while still
// deferring with ErrCloudAdmissionUndrained when an active Cloudflare
// admission generation is undrained.
func TestCloudResourceRetracterScopesAdmissionDrainByProvider(t *testing.T) {
	t.Parallel()

	t.Run("cloudflare_unblocked_by_pending_aws_admission", func(t *testing.T) {
		t.Parallel()

		beginner := &fakeAdmissionFenceBeginner{
			pending: []pendingCloudAdmissionRow{
				{provider: "aws", scopeID: "aws:111122223333:us-east-1:ecr", generationID: "gen-aws-1", status: "pending"},
				{provider: "aws", scopeID: "aws:222233334444:us-east-1:core", generationID: "gen-aws-2", status: "pending"},
			},
			aliveUIDs: map[string]struct{}{"cloud_resource:cf-live": {}},
		}
		store := &fakeRetractStore{}
		deleter := &retractDeleter{}
		gate := &Gate{database: beginner, store: store}
		retracter := NewCloudResourceRetracter(gate, deleter.delete)

		retracted, err := retracter.RetractDeadCloudResourceNodes(
			context.Background(),
			[]string{"cloud_resource:cf-dead", "cloud_resource:cf-live"},
			"reducer/cloudflare-resource",
		)
		if err != nil {
			t.Fatalf("RetractDeadCloudResourceNodes(cloudflare) error = %v, want nil despite pending AWS admissions", err)
		}
		if retracted != 1 {
			t.Fatalf("retracted = %d, want 1", retracted)
		}
		if len(deleter.calls) != 1 || !slices.Equal(deleter.calls[0], []string{"cloud_resource:cf-dead"}) {
			t.Fatalf("delete calls = %v, want [[cloud_resource:cf-dead]]", deleter.calls)
		}
		if len(store.released) != 1 || !slices.Equal(store.released[0], []string{"cloud_resource:cf-dead"}) {
			t.Fatalf("released = %v, want [[cloud_resource:cf-dead]]", store.released)
		}
	})

	t.Run("cloudflare_still_defers_when_cloudflare_admission_pending", func(t *testing.T) {
		t.Parallel()

		beginner := &fakeAdmissionFenceBeginner{
			pending: []pendingCloudAdmissionRow{
				{provider: "aws", scopeID: "aws:111122223333:us-east-1:ecr", generationID: "gen-aws-1", status: "pending"},
				{provider: "cloudflare", scopeID: "cloudflare:acct-1:global", generationID: "gen-cf-2", status: "pending"},
			},
		}
		store := &fakeRetractStore{}
		deleter := &retractDeleter{}
		gate := &Gate{database: beginner, store: store}
		retracter := NewCloudResourceRetracter(gate, deleter.delete)

		retracted, err := retracter.RetractDeadCloudResourceNodes(
			context.Background(),
			[]string{"cloud_resource:cf-dead"},
			"reducer/cloudflare-resource",
		)
		if !errors.Is(err, reducercontract.ErrCloudAdmissionUndrained) {
			t.Fatalf("RetractDeadCloudResourceNodes(cloudflare) error = %v, want ErrCloudAdmissionUndrained", err)
		}
		if !strings.Contains(err.Error(), "cloudflare:acct-1:global") {
			t.Fatalf("error %q should name the pending cloudflare scope", err)
		}
		if strings.Contains(err.Error(), "aws:111122223333") {
			t.Fatalf("error %q must not cite unrelated pending AWS scope", err)
		}
		if retracted != 0 || len(store.locked) != 0 || len(deleter.calls) != 0 {
			t.Fatalf("got retracted=%d locked=%v deleted=%v, want all zero on deferral", retracted, store.locked, deleter.calls)
		}
	})

	t.Run("aws_account_unblocked_by_other_aws_account_and_blocked_by_own_account", func(t *testing.T) {
		t.Parallel()

		beginner := &fakeAdmissionFenceBeginner{
			pending: []pendingCloudAdmissionRow{
				{provider: "aws", scopeID: "aws:222233334444:us-east-1:ecr", generationID: "gen-aws-b", status: "pending"},
			},
		}
		store := &fakeRetractStore{}
		deleter := &retractDeleter{}
		gate := &Gate{database: beginner, store: store}
		retracter := NewCloudResourceRetracter(gate, deleter.delete)

		retracted, err := retracter.RetractDeadCloudResourceNodesForScope(
			context.Background(),
			"aws:111122223333:us-east-1:core",
			[]string{"cloud_resource:aws-a-dead"},
			"reducer/aws-resources",
		)
		if err != nil {
			t.Fatalf("RetractDeadCloudResourceNodesForScope(account-a) error = %v, want nil when only account-b is pending", err)
		}
		if retracted != 1 || len(deleter.calls) != 1 || !slices.Equal(deleter.calls[0], []string{"cloud_resource:aws-a-dead"}) {
			t.Fatalf("account-a retract = (%d, %v), want (1, [[cloud_resource:aws-a-dead]])", retracted, deleter.calls)
		}

		// Same-account sibling scope pending must still block account-a.
		beginner.pending = append(beginner.pending, pendingCloudAdmissionRow{
			provider: "aws", scopeID: "aws:111122223333:us-east-1:ecr", generationID: "gen-aws-a-ecr", status: "running",
		})
		retracted, err = retracter.RetractDeadCloudResourceNodesForScope(
			context.Background(),
			"aws:111122223333:us-east-1:core",
			[]string{"cloud_resource:aws-a-dead-2"},
			"reducer/aws-resources",
		)
		if !errors.Is(err, reducercontract.ErrCloudAdmissionUndrained) {
			t.Fatalf("RetractDeadCloudResourceNodesForScope(same-account pending) error = %v, want ErrCloudAdmissionUndrained", err)
		}
		if retracted != 0 || !strings.Contains(err.Error(), "aws:111122223333:us-east-1:ecr") {
			t.Fatalf("got retracted=%d err=%v, want 0 and same-account scope named", retracted, err)
		}
	})

	t.Run("unknown_provider_fails_closed_globally", func(t *testing.T) {
		t.Parallel()

		beginner := &fakeAdmissionFenceBeginner{
			pending: []pendingCloudAdmissionRow{
				{provider: "aws", scopeID: "aws:111122223333:us-east-1:ecr", generationID: "gen-aws-1", status: "pending"},
			},
		}
		store := &fakeRetractStore{}
		deleter := &retractDeleter{}
		gate := &Gate{database: beginner, store: store}
		retracter := NewCloudResourceRetracter(gate, deleter.delete)

		retracted, err := retracter.RetractDeadCloudResourceNodes(
			context.Background(),
			[]string{"cloud_resource:unknown-dead"},
			"reducer/custom-cloud",
		)
		if !errors.Is(err, reducercontract.ErrCloudAdmissionUndrained) || retracted != 0 {
			t.Fatalf("unknown provider retract = (%d, %v), want (0, ErrCloudAdmissionUndrained)", retracted, err)
		}
	})
}
