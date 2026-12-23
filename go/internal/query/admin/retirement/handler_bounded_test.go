// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package retirement

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/eshu-hq/eshu/go/internal/governanceaudit"
	"github.com/eshu-hq/eshu/go/internal/query/admin/audit"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	pgstorage "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/boundederr"
)

type storedTombstone struct {
	retirementID string
	repoID       string
	scopeID      string
	state        string
	phase        string
	keyHash      string
}

// retirementMarkDriver simulates the repository_retirements table for unit tests
// running pgstorage.RetirementStore through boundederr.NewConnector.
type retirementMarkDriver struct {
	mu       sync.Mutex
	open     map[string]storedTombstone
	queryErr error
}

func newRetirementMarkDriver() *retirementMarkDriver {
	return &retirementMarkDriver{open: map[string]storedTombstone{}}
}

func (d *retirementMarkDriver) Connect(context.Context) (driver.Conn, error) { return d, nil }
func (d *retirementMarkDriver) Driver() driver.Driver                        { return nil }
func (d *retirementMarkDriver) Prepare(string) (driver.Stmt, error) {
	return nil, errors.New("unused")
}
func (d *retirementMarkDriver) Close() error { return nil }
func (d *retirementMarkDriver) Begin() (driver.Tx, error) {
	return nil, errors.New("unused")
}

func (d *retirementMarkDriver) BeginTx(context.Context, driver.TxOptions) (driver.Tx, error) {
	return nil, errors.New("unused")
}

func (d *retirementMarkDriver) PrepareContext(context.Context, string) (driver.Stmt, error) {
	return nil, errors.New("unused")
}

func (d *retirementMarkDriver) ExecContext(context.Context, string, []driver.NamedValue) (driver.Result, error) {
	return nil, errors.New("unused")
}
func (d *retirementMarkDriver) Ping(context.Context) error { return nil }
func (d *retirementMarkDriver) CheckNamedValue(*driver.NamedValue) error {
	return nil
}
func (d *retirementMarkDriver) ResetSession(context.Context) error { return nil }

func (d *retirementMarkDriver) QueryContext(_ context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.queryErr != nil {
		return nil, d.queryErr
	}
	if strings.Contains(query, "INSERT INTO repository_retirements") {
		row := storedTombstone{
			retirementID: args[0].Value.(string),
			repoID:       args[1].Value.(string),
			scopeID:      args[2].Value.(string),
			state:        pgstorage.RetirementStatePending,
			phase:        pgstorage.RetirementPhaseFenced,
			keyHash:      args[7].Value.(string),
		}
		cols := []string{"retirement_id", "repo_id", "scope_id", "state", "phase"}
		if _, exists := d.open[row.repoID]; exists {
			return &sliceDriverRows{cols: cols}, nil
		}
		d.open[row.repoID] = row
		return &sliceDriverRows{
			cols: cols,
			data: [][]driver.Value{{row.retirementID, row.repoID, row.scopeID, row.state, row.phase}},
		}, nil
	}
	if strings.Contains(query, "FROM repository_retirements") && strings.Contains(query, "readmitted_at IS NULL") {
		repoID := args[0].Value.(string)
		cols := []string{"retirement_id", "repo_id", "scope_id", "state", "phase", "idempotency_key_hash"}
		row, exists := d.open[repoID]
		if !exists {
			return &sliceDriverRows{cols: cols}, nil
		}
		return &sliceDriverRows{
			cols: cols,
			data: [][]driver.Value{{row.retirementID, row.repoID, row.scopeID, row.state, row.phase, row.keyHash}},
		}, nil
	}
	if strings.Contains(query, "UPDATE repository_retirements") && strings.Contains(query, "state = 'failed'") {
		retirementID := args[0].Value.(string)
		cols := []string{"retirement_id", "repo_id", "scope_id", "state", "phase"}
		for repoID, row := range d.open {
			if row.retirementID == retirementID && row.state == pgstorage.RetirementStateFailed {
				row.state = pgstorage.RetirementStatePending
				d.open[repoID] = row
				return &sliceDriverRows{
					cols: cols,
					data: [][]driver.Value{{row.retirementID, row.repoID, row.scopeID, row.state, row.phase}},
				}, nil
			}
		}
		return &sliceDriverRows{cols: cols}, nil
	}
	return nil, errors.New("unexpected query")
}

type sliceDriverRows struct {
	cols []string
	data [][]driver.Value
	idx  int
}

func (r *sliceDriverRows) Columns() []string { return r.cols }
func (r *sliceDriverRows) Close() error      { return nil }
func (r *sliceDriverRows) Next(dest []driver.Value) error {
	if r.idx >= len(r.data) {
		return io.EOF
	}
	copy(dest, r.data[r.idx])
	r.idx++
	return nil
}

func boundedRetirementStoreFixture(t *testing.T, drv *retirementMarkDriver) (*Handler, *scriptedFencer, *scriptedPurger, *eventLog, func() map[string]int64) {
	t.Helper()
	db := sql.OpenDB(boundederr.NewConnector(drv, boundederr.WithLogger(slog.New(slog.DiscardHandler))))
	t.Cleanup(func() { _ = db.Close() })

	inst, reader := countingInstruments(t)
	auditLog := &eventLog{}
	fencer := &scriptedFencer{next: pgstorage.FenceResult{
		RetirementIDs: []string{"rr_existing01"},
		RepoIDs:       []string{"repository:r_trigger"},
	}}
	purger := &scriptedPurger{next: pgstorage.PurgeResult{
		Completed: []string{"repository:r_trigger"},
	}}
	catalog := &scriptedCatalog{entries: map[string][]querycontract.RepositoryCatalogEntry{
		"trigger-repo": {gitEntry("repository:r_trigger", "git-repository-scope:repository:r_trigger")},
	}}
	trigger := &Trigger{
		Marker:      pgstorage.NewRetirementStore(pgstorage.SQLDB{DB: db}),
		Fencer:      fencer,
		Purger:      purger,
		Audit:       auditLog,
		Instruments: inst,
	}
	handler := &Handler{Catalog: catalog, Triggerer: trigger, Audit: auditLog}
	return handler, fencer, purger, auditLog, func() map[string]int64 { return outcomeCounts(t, reader) }
}

func hasAuditDecision(events []governanceaudit.Event, decision governanceaudit.Decision, reasonCode string) bool {
	return slices.ContainsFunc(events, func(e governanceaudit.Event) bool {
		return e.Decision == decision && e.ReasonCode == reasonCode
	})
}

// TestBoundedConnectorRetirementDifferentKeyAnswers409AndSameKeyResumes pins
// #11949 across a boundederr-wrapped pool: an open tombstone rejects a
// different key with 409, the designed conflict detail, and a
// repository_retire_refused audit event while the retirement funnel counter
// stays 0 (conflict precedes acceptance), and a same-key re-POST resumes the
// open row to 202.
func TestBoundedConnectorRetirementDifferentKeyAnswers409AndSameKeyResumes(t *testing.T) {
	t.Parallel()

	drv := newRetirementMarkDriver()
	drv.open["repository:r_trigger"] = storedTombstone{
		retirementID: "rr_existing01",
		repoID:       "repository:r_trigger",
		scopeID:      "git-repository-scope:repository:r_trigger",
		state:        pgstorage.RetirementStatePending,
		phase:        pgstorage.RetirementPhaseFenced,
		keyHash:      audit.IdentityHash("key-open"),
	}
	handler, fencer, purger, auditLog, counts := boundedRetirementStoreFixture(t, drv)

	conflictRec := retireHTTPBody(t, handler,
		`{"repositories":["trigger-repo"],"reason":"retry with wrong key","idempotency_key":"key-other"}`,
		adminAuth(),
	)
	if conflictRec.Code != http.StatusConflict {
		t.Fatalf("different key status = %d, want 409: %s", conflictRec.Code, conflictRec.Body.String())
	}
	decoded := partialFailureBody(t, conflictRec)
	if decoded.Error != "Conflict" || decoded.Detail != retirementAlreadyOpenMessage {
		t.Fatalf("conflict body = %+v, want Conflict + %q", decoded, retirementAlreadyOpenMessage)
	}
	if strings.Contains(conflictRec.Body.String(), "postgres store") {
		t.Fatalf("conflict body leaked boundederr wrapper text: %s", conflictRec.Body.String())
	}
	if len(fencer.calls) != 0 || len(purger.calls) != 0 {
		t.Fatalf("conflict ran fence (%d) or purge (%d); want neither", len(fencer.calls), len(purger.calls))
	}
	if !hasAuditDecision(auditLog.events, governanceaudit.DecisionDenied, triggerReasonRefused) {
		t.Fatalf("audit events = %+v, want %s", auditLog.events, triggerReasonRefused)
	}
	if gotCounts := counts(); len(gotCounts) != 0 {
		t.Fatalf("mark conflict before any accepted mark counted %v, want empty funnel counts", gotCounts)
	}

	resumeRec := retireHTTPBody(t, handler,
		`{"repositories":["trigger-repo"],"reason":"resume original retirement","idempotency_key":"key-open"}`,
		adminAuth(),
	)
	if resumeRec.Code != http.StatusAccepted {
		t.Fatalf("same-key resume status = %d, want 202: %s", resumeRec.Code, resumeRec.Body.String())
	}
	var resumed struct {
		Duplicate   bool `json:"duplicate"`
		Retirements []struct {
			RetirementID string `json:"retirement_id"`
			Outcome      string `json:"outcome"`
		} `json:"retirements"`
	}
	if err := json.Unmarshal(resumeRec.Body.Bytes(), &resumed); err != nil {
		t.Fatalf("decode resume response: %v", err)
	}
	if !resumed.Duplicate || len(resumed.Retirements) != 1 || resumed.Retirements[0].Outcome != TriggerOutcomeCompleted {
		t.Fatalf("resumed body = %+v, want duplicate=true and completed outcome", resumed)
	}
	if !hasAuditDecision(auditLog.events, governanceaudit.DecisionAllowed, triggerReasonComplete) {
		t.Fatalf("audit events = %+v, want %s", auditLog.events, triggerReasonComplete)
	}
}

// TestBoundedConnectorPreservesSQLStateAndFenceConflict proves boundederr wraps
// driver error text without stripping PgError SQLSTATE or FenceBlockedError 409.
func TestBoundedConnectorPreservesSQLStateAndFenceConflict(t *testing.T) {
	t.Parallel()

	drv := newRetirementMarkDriver()
	drv.queryErr = &pgconn.PgError{
		Severity:       "ERROR",
		Code:           "55P03",
		Message:        "canceling statement due to lock timeout on private-pg-host:5432",
		ConstraintName: "repository_retirements_open_repo_idx",
	}
	db := sql.OpenDB(boundederr.NewConnector(drv, boundederr.WithLogger(slog.New(slog.DiscardHandler))))
	t.Cleanup(func() { _ = db.Close() })

	store := pgstorage.NewRetirementStore(pgstorage.SQLDB{DB: db})
	_, err := store.InsertPending(context.Background(), pgstorage.RetirementRequest{
		RetirementID:       "rr_bound01",
		RepoID:             "repository:r_bound",
		ScopeID:            "git-repository-scope:repository:r_bound",
		ReasonCode:         pgstorage.RetirementReasonOperatorRetired,
		ReasonHash:         "reason-hash",
		ActorClass:         "shared_token",
		ActorIDHash:        "actor-hash",
		IdempotencyKeyHash: "key-hash",
	})
	if err == nil {
		t.Fatal("InsertPending() = nil error, want bounded driver failure")
	}
	if strings.Contains(err.Error(), "private-pg-host") {
		t.Fatalf("err.Error() leaked driver host details: %v", err)
	}
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "55P03" {
		t.Fatalf("errors.As(*pgconn.PgError) = %v, want Code=55P03", pgErr)
	}

	fenceErr := &pgstorage.FenceBlockedError{
		Reason:  pgstorage.FenceReasonLockTimeout,
		RepoIDs: []string{"repository:r_trigger"},
		Detail:  boundederr.Wrap(drv.queryErr).Error(),
	}
	cleanDrv := newRetirementMarkDriver()
	handler, fencer, purger, _, counts := boundedRetirementStoreFixture(t, cleanDrv)
	fencer.err = fenceErr
	rec := retireHTTPBody(t, handler,
		`{"repositories":["trigger-repo"],"reason":"fence conflict","idempotency_key":"key-fence"}`,
		adminAuth(),
	)
	if rec.Code != http.StatusConflict {
		t.Fatalf("fence blocked status = %d, want 409: %s", rec.Code, rec.Body.String())
	}
	if len(purger.calls) != 0 {
		t.Fatalf("purge calls = %d, want 0 after fence refusal", len(purger.calls))
	}
	if got := counts()[TriggerOutcomeRefused]; got != 1 {
		t.Fatalf("fence refusal counter = %d, want 1", got)
	}
}
