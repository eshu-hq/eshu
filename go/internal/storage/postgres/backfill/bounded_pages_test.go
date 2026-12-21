// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package backfill

import (
	"context"
	"database/sql"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// This file proves issue #11460: the corpus-wide relationship-backfill reads
// must never hold one unbounded snapshot for the whole load. A 3h37m
// anchor-scoped read with no timeout stalled a production migration whose
// concurrent index build waited for the loader's old snapshot. The tests pin
// the replacement contract: keyset-bounded pages, each page its own short
// transaction carrying SET LOCAL statement_timeout and a path-distinct
// application_name, closed before the next page begins, with timeouts failing
// loudly through ErrRelationshipFactLoadBudgetExceeded.

// fakeSnapshotRegistry models the backend-snapshot state a concurrent
// CREATE INDEX CONCURRENTLY build observes: every open page transaction is a
// snapshot the build must wait out.
type fakeSnapshotRegistry struct {
	mu     sync.Mutex
	open   map[*fakeBackfillPageTx]time.Time
	events []string
}

func newFakeSnapshotRegistry() *fakeSnapshotRegistry {
	return &fakeSnapshotRegistry{open: make(map[*fakeBackfillPageTx]time.Time)}
}

func (r *fakeSnapshotRegistry) begin(tx *fakeBackfillPageTx) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.open[tx] = time.Now()
	r.events = append(r.events, "open")
}

func (r *fakeSnapshotRegistry) end(tx *fakeBackfillPageTx, outcome string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.open, tx)
	r.events = append(r.events, outcome)
}

// openCount reports how many page transactions are open right now.
func (r *fakeSnapshotRegistry) openCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.open)
}

// checkpoint captures the transactions open right now.
func (r *fakeSnapshotRegistry) checkpoint() map[*fakeBackfillPageTx]struct{} {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make(map[*fakeBackfillPageTx]struct{}, len(r.open))
	for tx := range r.open {
		out[tx] = struct{}{}
	}
	return out
}

// waitForDrain blocks until every checkpointed transaction closes, the way a
// concurrent build's "waiting for old snapshots" phase does. It returns false
// on timeout: the snapshots never drained, so the build stalls.
func (r *fakeSnapshotRegistry) waitForDrain(checkpoint map[*fakeBackfillPageTx]struct{}, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for {
		r.mu.Lock()
		drained := true
		for tx := range checkpoint {
			if _, ok := r.open[tx]; ok {
				drained = false
				break
			}
		}
		r.mu.Unlock()
		if drained {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// fakePageConnProvider is a PageConnProvider whose scripted row pages are
// shared across every page transaction, in query order. It also answers the
// version-1 fallback probe with zero missing rows without consuming a page,
// mirroring the fakeExecQueryer contract.
type fakePageConnProvider struct {
	mu              sync.Mutex
	pages           []queueFakeRows
	queryErrs       map[int]error
	queryCount      int
	maxQueries      int
	conns           []*fakeBackfillPageConn
	txns            []*fakeBackfillPageTx
	registry        *fakeSnapshotRegistry
	querySleep      time.Duration
	blockFirstQuery chan struct{}
	entered         chan struct{}
	enteredOnce     sync.Once
	openErr         error
}

func (p *fakePageConnProvider) OpenBackfillPageConn(context.Context) (PageConn, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.openErr != nil {
		return nil, p.openErr
	}
	conn := &fakeBackfillPageConn{provider: p}
	p.conns = append(p.conns, conn)
	return conn, nil
}

// QueryContext answers only the version-1 fallback probe, which the partition
// loader issues on the handle itself outside the page transaction.
func (p *fakePageConnProvider) QueryContext(
	_ context.Context, query string, _ ...any,
) (db.Rows, error) {
	if query == DeferredRelationshipKeyFallbackProbeSQL {
		return &queueFakeRows{rows: [][]any{{int64(0)}}}, nil
	}
	return nil, errors.New("fakePageConnProvider answers only the fallback probe")
}

type fakeBackfillPageConn struct {
	provider *fakePageConnProvider
	closed   bool
}

func (c *fakeBackfillPageConn) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return nil, errors.New("fakeBackfillPageConn runs queries only inside a page transaction")
}

func (c *fakeBackfillPageConn) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	return nil, errors.New("fakeBackfillPageConn runs queries only inside a page transaction")
}

func (c *fakeBackfillPageConn) Begin(context.Context) (db.Transaction, error) {
	tx := &fakeBackfillPageTx{provider: c.provider}
	c.provider.mu.Lock()
	c.provider.txns = append(c.provider.txns, tx)
	c.provider.mu.Unlock()
	if c.provider.registry != nil {
		c.provider.registry.begin(tx)
	}
	return tx, nil
}

func (c *fakeBackfillPageConn) Close() error {
	c.closed = true
	return nil
}

type fakeBackfillPageTx struct {
	provider  *fakePageConnProvider
	mu        sync.Mutex
	execs     []fakeExecCall
	queries   []fakeQueryCall
	committed bool
	ended     bool
}

func (tx *fakeBackfillPageTx) end(outcome string) {
	tx.mu.Lock()
	already := tx.ended
	tx.ended = true
	if outcome == "commit" {
		tx.committed = true
	}
	tx.mu.Unlock()
	if already {
		return
	}
	if tx.provider.registry != nil {
		tx.provider.registry.end(tx, outcome)
	}
}

func (tx *fakeBackfillPageTx) ExecContext(
	_ context.Context, query string, args ...any,
) (sql.Result, error) {
	tx.mu.Lock()
	defer tx.mu.Unlock()
	tx.execs = append(tx.execs, fakeExecCall{query: query, args: args})
	return fakeResult{}, nil
}

func (tx *fakeBackfillPageTx) QueryContext(
	ctx context.Context, query string, args ...any,
) (db.Rows, error) {
	p := tx.provider
	p.mu.Lock()
	index := p.queryCount
	p.queryCount++
	maxQueries := p.maxQueries
	err, hasErr := p.queryErrs[index]
	block := p.blockFirstQuery
	sleep := p.querySleep
	p.mu.Unlock()

	if maxQueries > 0 && index >= maxQueries {
		return nil, errors.New("fakePageConnProvider exceeded maxQueries")
	}

	if ctxErr := ctx.Err(); ctxErr != nil {
		return nil, ctxErr
	}
	if block != nil {
		p.enteredOnce.Do(func() { close(p.entered) })
		select {
		case <-block:
		case <-time.After(30 * time.Second):
			return nil, errors.New("fakeBackfillPageTx: first query block never released")
		}
	}
	if sleep > 0 {
		time.Sleep(sleep)
	}
	if hasErr {
		return nil, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	tx.mu.Lock()
	tx.queries = append(tx.queries, fakeQueryCall{query: query, args: args})
	tx.mu.Unlock()
	if len(p.pages) == 0 {
		return &queueFakeRows{}, nil
	}
	page := p.pages[0]
	p.pages = p.pages[1:]
	return &page, nil
}

func (tx *fakeBackfillPageTx) Commit() error {
	tx.end("commit")
	return nil
}

func (tx *fakeBackfillPageTx) Rollback() error {
	tx.end("rollback")
	return nil
}

// scriptAnchorPage builds one scripted result page of content rows sharing one
// observed_at, so the keyset cursor advances on fact_id alone.
func scriptAnchorPage(payload string, ids ...string) queueFakeRows {
	rows := make([][]any, 0, len(ids))
	for _, id := range ids {
		rows = append(rows, contentFactRow(id, "scope-1", "gen-1", "content", payload))
	}
	return queueFakeRows{rows: rows}
}

func anchorPayload() string {
	return `{"content_path":"main.tf","content_body":"module \"x\" { source = \"./payments-service\" }"}`
}

func assertPageGuards(t *testing.T, tx *fakeBackfillPageTx, wantTimeout, wantApp string) {
	t.Helper()
	if len(tx.execs) != 2 {
		t.Fatalf("page transaction execs = %d, want 2 (SET LOCAL statement_timeout + application_name): %#v", len(tx.execs), tx.execs)
	}
	if got, want := tx.execs[0].query, "SET LOCAL statement_timeout = '"+wantTimeout+"'"; got != want {
		t.Fatalf("guard[0] = %q, want %q", got, want)
	}
	if got, want := tx.execs[1].query, "SET LOCAL application_name = '"+wantApp+"'"; got != want {
		t.Fatalf("guard[1] = %q, want %q", got, want)
	}
	if !tx.committed {
		t.Fatalf("page transaction was not committed")
	}
}

// TestBackfillApplicationNamesAreDistinctPerPath pins scope (c): every
// backfill query path carries its own application_name so an operator can
// tell the ingester per-commit load, the deferred worker load, and the
// targeted closure load apart in pg_stat_activity.
func TestBackfillApplicationNamesAreDistinctPerPath(t *testing.T) {
	t.Parallel()

	names := map[string]string{
		"per-commit": BackfillApplicationNamePerCommit,
		"deferred":   BackfillApplicationNameDeferred,
		"targeted":   BackfillApplicationNameTargeted,
	}
	seen := make(map[string]string)
	for path, name := range names {
		if name == "" {
			t.Fatalf("%s application name is empty", path)
		}
		if other, dup := seen[name]; dup {
			t.Fatalf("application name %q shared by %s and %s: backfill paths must be distinct", name, other, path)
		}
		seen[name] = path
	}
}

// loadOversizedAnchorFactsForTest exercises the production oversized-anchor
// paged LIKE ANY loader (pageCatalogAnchorFactsDedup) directly in unit tests.
func loadOversizedAnchorFactsForTest(
	ctx context.Context,
	queryer db.Queryer,
	anchors []string,
	budget RelationshipFactLoadBudget,
	pageSize int,
) ([]facts.Envelope, RelationshipFactLoadStats, error) {
	if queryer == nil || len(anchors) == 0 {
		return nil, RelationshipFactLoadStats{}, nil
	}
	likeTerms := buildPayloadAnchorLikeTerms(anchors)
	if len(likeTerms) == 0 {
		return nil, RelationshipFactLoadStats{}, nil
	}
	if pageSize <= 0 {
		pageSize = backfillFactPageSize
	}
	appName := backfillApplicationName(ctx, BackfillApplicationNamePerCommit)
	seen := make(map[string]struct{})
	var loaded []facts.Envelope
	var stats RelationshipFactLoadStats
	if err := pageCatalogAnchorFactsDedup(ctx, queryer, appName, likeTerms, pageSize, budget, seen, &loaded, &stats); err != nil {
		return nil, stats, err
	}
	return loaded, stats, nil
}

// TestPagedAnchorLoadUsesBoundedPagesWithGuards is the core #11460 contract:
// the anchor-scoped load pages by keyset with a bounded LIMIT, runs every
// page in its own short transaction guarded by statement_timeout and the
// per-commit application_name, and loads every row exactly once, in order.
func TestPagedAnchorLoadUsesBoundedPagesWithGuards(t *testing.T) {
	t.Parallel()

	payload := anchorPayload()
	provider := &fakePageConnProvider{
		pages: []queueFakeRows{
			scriptAnchorPage(payload, "fact-1", "fact-2"),
			scriptAnchorPage(payload, "fact-3", "fact-4"),
			scriptAnchorPage(payload, "fact-5"),
		},
		registry: newFakeSnapshotRegistry(),
	}

	loaded, stats, err := loadOversizedAnchorFactsForTest(
		context.Background(), provider, []string{"payments-service"}, RelationshipFactLoadBudget{}, 2,
	)
	if err != nil {
		t.Fatalf("paged anchor load: %v", err)
	}
	if len(loaded) != 5 {
		t.Fatalf("loaded %d facts, want 5", len(loaded))
	}
	for i, want := range []string{"fact-1", "fact-2", "fact-3", "fact-4", "fact-5"} {
		if loaded[i].FactID != want {
			t.Fatalf("loaded[%d].FactID = %q, want %q", i, loaded[i].FactID, want)
		}
	}
	if stats.Rows != 5 || stats.Bytes != int64(5*len(payload)) {
		t.Fatalf("stats = %+v, want rows=5 bytes=%d", stats, 5*len(payload))
	}

	if len(provider.conns) != 3 {
		t.Fatalf("dedicated connections = %d, want 1 per page", len(provider.conns))
	}
	for i, conn := range provider.conns {
		if !conn.closed {
			t.Fatalf("dedicated connection %d was not closed after its page", i)
		}
	}
	if len(provider.txns) != 3 {
		t.Fatalf("page transactions = %d, want 3 (5 rows at page size 2)", len(provider.txns))
	}
	for _, tx := range provider.txns {
		assertPageGuards(t, tx, "300s", BackfillApplicationNamePerCommit)
		if len(tx.queries) != 1 {
			t.Fatalf("page transaction issued %d queries, want exactly 1", len(tx.queries))
		}
	}
	if got := provider.txns[0].queries[0].query; got != ListOnboardedRepoScopedRelationshipFactRecordsFirstPageQuery {
		t.Fatalf("first page query is not the first-page shape:\n%s", got)
	}
	for i := 1; i <= 2; i++ {
		if got := provider.txns[i].queries[0].query; got != ListOnboardedRepoScopedRelationshipFactRecordsCursorPageQuery {
			t.Fatalf("page %d query is not the cursor-page shape:\n%s", i+1, got)
		}
	}
	firstArgs := provider.txns[0].queries[0].args
	if len(firstArgs) != 2 {
		t.Fatalf("first page args = %d, want 2 (LIKE terms + LIMIT)", len(firstArgs))
	}
	if limit, ok := firstArgs[1].(int); !ok || limit != 2 {
		t.Fatalf("first page LIMIT = %#v, want 2", firstArgs[1])
	}
	secondArgs := provider.txns[1].queries[0].args
	if len(secondArgs) != 4 {
		t.Fatalf("cursor page args = %d, want 4 (LIKE terms + observed_at + fact_id + LIMIT)", len(secondArgs))
	}
	if got, want := secondArgs[2].(string), "fact-2"; got != want {
		t.Fatalf("second page cursor fact_id = %q, want %q", got, want)
	}
	thirdArgs := provider.txns[2].queries[0].args
	if got, want := thirdArgs[2].(string), "fact-4"; got != want {
		t.Fatalf("third page cursor fact_id = %q, want %q", got, want)
	}

	// Snapshot hygiene: transactions strictly serialize — at no point are
	// two page snapshots open at once, and every page closed before the next
	// began. The registry event log must alternate open/commit with nothing
	// left open.
	if got := provider.registry.openCount(); got != 0 {
		t.Fatalf("open page transactions after load = %d, want 0", got)
	}
	if len(provider.registry.events) != 6 {
		t.Fatalf("registry events = %v, want 3 open/commit pairs", provider.registry.events)
	}
	for i := 0; i < 6; i += 2 {
		if provider.registry.events[i] != "open" || provider.registry.events[i+1] != "commit" {
			t.Fatalf("registry events = %v, want strict open/commit alternation", provider.registry.events)
		}
	}
}

// TestPagedAnchorLoadPropagatesTargetedApplicationName pins that a caller-set
// path name wins over the loader default: the targeted closure runs the same
// anchor load as per-commit but must stay identifiable.
func TestPagedAnchorLoadPropagatesTargetedApplicationName(t *testing.T) {
	t.Parallel()

	provider := &fakePageConnProvider{
		pages:    []queueFakeRows{scriptAnchorPage(anchorPayload(), "fact-1")},
		registry: newFakeSnapshotRegistry(),
	}
	ctx := WithBackfillApplicationName(context.Background(), BackfillApplicationNameTargeted)
	if _, _, err := loadOversizedAnchorFactsForTest(
		ctx, provider, []string{"payments-service"}, RelationshipFactLoadBudget{}, 2,
	); err != nil {
		t.Fatalf("paged anchor load: %v", err)
	}
	if len(provider.txns) != 1 {
		t.Fatalf("page transactions = %d, want 1", len(provider.txns))
	}
	assertPageGuards(t, provider.txns[0], "300s", BackfillApplicationNameTargeted)
}

// TestPagedAnchorLoadReleasesSnapshotBetweenPages is the migration-354
// regression pair in hermetic form. RED on the old shape: one unbounded query
// holds its snapshot for the whole load, so a concurrent build that must wait
// out the checkpointed snapshots stalls until the load finishes. GREEN on the
// paged shape: each page commits promptly, so the build's wait drains while
// the loader is still on later pages.
func TestPagedAnchorLoadReleasesSnapshotBetweenPages(t *testing.T) {
	t.Parallel()

	payload := anchorPayload()
	provider := &fakePageConnProvider{
		pages: []queueFakeRows{
			scriptAnchorPage(payload, "fact-1"),
			scriptAnchorPage(payload, "fact-2"),
			scriptAnchorPage(payload, "fact-3"),
		},
		registry:        newFakeSnapshotRegistry(),
		querySleep:      300 * time.Millisecond,
		blockFirstQuery: make(chan struct{}),
		entered:         make(chan struct{}),
	}

	loaderDone := make(chan error, 1)
	go func() {
		_, _, err := loadOversizedAnchorFactsForTest(
			context.Background(), provider, []string{"payments-service"}, RelationshipFactLoadBudget{}, 1,
		)
		loaderDone <- err
	}()

	select {
	case <-provider.entered:
	case <-time.After(10 * time.Second):
		t.Fatal("loader never entered its first page query")
	}
	buildDone := make(chan bool, 1)
	checkpointed := make(chan struct{})
	go func() {
		checkpoint := provider.registry.checkpoint()
		close(checkpointed)
		buildDone <- provider.registry.waitForDrain(checkpoint, 5*time.Second)
	}()
	select {
	case <-checkpointed:
	case <-time.After(10 * time.Second):
		t.Fatal("concurrent build never took its snapshot checkpoint")
	}
	close(provider.blockFirstQuery)

	select {
	case drained := <-buildDone:
		if !drained {
			t.Fatal("concurrent build stalled: the loader held a snapshot across pages (migration-354 RED)")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("concurrent build never finished while the loader ran")
	}
	select {
	case err := <-loaderDone:
		t.Fatalf("loader finished before the concurrent build drained its snapshots: %v", err)
	default:
	}
	if err := <-loaderDone; err != nil {
		t.Fatalf("paged anchor load: %v", err)
	}
}
