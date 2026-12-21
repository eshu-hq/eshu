// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"os"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/collector/scannercomponent"
	"github.com/eshu-hq/eshu/go/internal/governanceaudit"
	"github.com/eshu-hq/eshu/go/internal/query/admin/retirement"
	"github.com/eshu-hq/eshu/go/internal/recovery"
	internalruntime "github.com/eshu-hq/eshu/go/internal/runtime"
	pgstatus "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	maintenance "github.com/eshu-hq/eshu/go/internal/storage/postgres/maintenance"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// errAdminWiringConnect is the only answer the counting connector gives, so
// a port that reaches the database fails fast with no real server.
var errAdminWiringConnect = errors.New("admin wiring stub: connect refused")

// adminWiringConnector counts Connect calls and never yields a connection.
type adminWiringConnector struct {
	connects atomic.Int64
}

func (c *adminWiringConnector) Connect(context.Context) (driver.Conn, error) {
	c.connects.Add(1)
	return nil, errAdminWiringConnect
}

func (c *adminWiringConnector) Driver() driver.Driver { return adminWiringDriver{} }

type adminWiringDriver struct{}

func (adminWiringDriver) Open(string) (driver.Conn, error) { return nil, errAdminWiringConnect }

// adminWiringAudit is a governance audit reader that also appends, so
// coreRecoveryAuditAppender hands it back as the appender.
type adminWiringAudit struct{ id int }

func (*adminWiringAudit) Summary(context.Context) (governanceaudit.Summary, error) {
	return governanceaudit.Summary{}, nil
}

func (*adminWiringAudit) Append(context.Context, []governanceaudit.Event) error { return nil }

// newAdminWiringDB opens a *sql.DB over the counting connector. Opening it
// performs no connect.
func newAdminWiringDB(t *testing.T) (*sql.DB, *adminWiringConnector) {
	t.Helper()
	connector := &adminWiringConnector{}
	database := sql.OpenDB(connector)
	t.Cleanup(func() { _ = database.Close() })
	return database, connector
}

// TestWireCoreAdminRecoveryNilWriterLeavesPortsNil pins the read-only wiring:
// with no writer every admin mutation port stays a nil interface and both
// mutation handlers are their empty value, so each route answers its
// configured 503.
func TestWireCoreAdminRecoveryNilWriterLeavesPortsNil(t *testing.T) {
	t.Parallel()

	router := &APIRouter{Admin: &AdminHandler{}}
	stores := &coreRouterStores{
		governanceAudit: &adminWiringAudit{},
		instruments:     &telemetry.Instruments{},
	}
	if err := wireCoreAdminRecovery(router, stores); err != nil {
		t.Fatalf("wireCoreAdminRecovery() error = %v, want nil", err)
	}
	if router.Admin.Recovery != nil {
		t.Fatalf("Admin.Recovery = %T, want nil interface", router.Admin.Recovery)
	}
	if router.Admin.Reindexer != nil {
		t.Fatalf("Admin.Reindexer = %T, want nil interface", router.Admin.Reindexer)
	}
	if router.Admin.RepositoryReindexer != nil {
		t.Fatalf("Admin.RepositoryReindexer = %T, want nil interface", router.Admin.RepositoryReindexer)
	}
	if router.Admin.ReindexProgress != nil {
		t.Fatalf("Admin.ReindexProgress = %T, want nil interface", router.Admin.ReindexProgress)
	}
	if router.Admin.Repositories != nil {
		t.Fatalf("Admin.Repositories = %T, want nil interface", router.Admin.Repositories)
	}
	if router.AdminRetirement == nil || !reflect.DeepEqual(*router.AdminRetirement, AdminRetirementHandler{}) {
		t.Fatalf("AdminRetirement = %#v, want the empty handler", router.AdminRetirement)
	}
	if router.AdminTerminalFailure == nil || !reflect.DeepEqual(*router.AdminTerminalFailure, AdminTerminalFailureHandler{}) {
		t.Fatalf("AdminTerminalFailure = %#v, want the empty handler", router.AdminTerminalFailure)
	}
}

// TestWireCoreAdminRecoveryWriterBindsEveryPort pins the writer wiring: the
// dynamic type behind each admin mutation port, the passed catalog, audit,
// and instruments, zero connects during wiring, and every port reaching the
// writer pool when called.
func TestWireCoreAdminRecoveryWriterBindsEveryPort(t *testing.T) {
	t.Parallel()

	database, connector := newAdminWiringDB(t)
	content := NewContentReaderWithReadStore(pgstatus.NewSQLReadStore(database))
	auditStore := &adminWiringAudit{id: 1}
	instruments := &telemetry.Instruments{}
	router := &APIRouter{Admin: &AdminHandler{}}
	stores := &coreRouterStores{
		writer:          database,
		content:         content,
		governanceAudit: auditStore,
		instruments:     instruments,
	}
	if err := wireCoreAdminRecovery(router, stores); err != nil {
		t.Fatalf("wireCoreAdminRecovery() error = %v, want nil", err)
	}
	if got := connector.connects.Load(); got != 0 {
		t.Fatalf("connects during wiring = %d, want 0", got)
	}

	assertAdminPortTypes(t, router, content, auditStore, instruments)
	assertAdminPortsReachWriter(t, router, connector)
}

func assertAdminPortTypes(
	t *testing.T,
	router *APIRouter,
	content ContentStore,
	auditStore *adminWiringAudit,
	instruments *telemetry.Instruments,
) {
	t.Helper()
	if _, ok := router.Admin.Recovery.(*recovery.Handler); !ok {
		t.Fatalf("Admin.Recovery = %T, want *recovery.Handler", router.Admin.Recovery)
	}
	if _, ok := router.Admin.Reindexer.(*internalruntime.StatusRequestHandler); !ok {
		t.Fatalf("Admin.Reindexer = %T, want *runtime.StatusRequestHandler", router.Admin.Reindexer)
	}
	if _, ok := router.Admin.RepositoryReindexer.(maintenance.RepositoryReindexStore); !ok {
		t.Fatalf("Admin.RepositoryReindexer = %T, want maintenance.RepositoryReindexStore", router.Admin.RepositoryReindexer)
	}
	if _, ok := router.Admin.ReindexProgress.(coreReindexProgressSource); !ok {
		t.Fatalf("Admin.ReindexProgress = %T, want coreReindexProgressSource", router.Admin.ReindexProgress)
	}
	if router.Admin.Repositories != content {
		t.Fatalf("Admin.Repositories = %T, want the passed content store", router.Admin.Repositories)
	}

	retire := router.AdminRetirement
	if retire == nil || retire.Catalog != content {
		t.Fatalf("AdminRetirement.Catalog = %#v, want the passed content store", retire)
	}
	if retire.Audit != auditStore {
		t.Fatalf("AdminRetirement.Audit = %T, want the passed audit appender", retire.Audit)
	}
	trigger, ok := retire.Triggerer.(*retirement.Trigger)
	if !ok {
		t.Fatalf("AdminRetirement.Triggerer = %T, want *retirement.Trigger", retire.Triggerer)
	}
	if _, ok := trigger.Marker.(pgstatus.RetirementStore); !ok {
		t.Fatalf("Trigger.Marker = %T, want postgres.RetirementStore", trigger.Marker)
	}
	if _, ok := trigger.Fencer.(pgstatus.RetirementFencer); !ok {
		t.Fatalf("Trigger.Fencer = %T, want postgres.RetirementFencer", trigger.Fencer)
	}
	if _, ok := trigger.Purger.(pgstatus.RetirementPurger); !ok {
		t.Fatalf("Trigger.Purger = %T, want postgres.RetirementPurger", trigger.Purger)
	}
	if trigger.Audit != auditStore || trigger.Instruments != instruments {
		t.Fatalf("Trigger audit/instruments = %T/%p, want the passed values", trigger.Audit, trigger.Instruments)
	}

	ack := router.AdminTerminalFailure
	if ack == nil {
		t.Fatal("AdminTerminalFailure = nil, want a wired handler")
	}
	if _, ok := ack.Acknowledger.(*pgstatus.TerminalFailureAckStore); !ok {
		t.Fatalf("AdminTerminalFailure.Acknowledger = %T, want *postgres.TerminalFailureAckStore", ack.Acknowledger)
	}
	if got := fmt.Sprintf("%T", ack.Ledger); got != "*store.postgresStore" {
		t.Fatalf("AdminTerminalFailure.Ledger = %s, want *store.postgresStore", got)
	}
	if ack.Audit != auditStore || ack.Instruments != instruments {
		t.Fatalf("AdminTerminalFailure audit/instruments = %T/%p, want the passed values", ack.Audit, ack.Instruments)
	}
}

// assertAdminPortsReachWriter calls one method per port and proves each call
// reaches the writer pool's connector.
func assertAdminPortsReachWriter(t *testing.T, router *APIRouter, connector *adminWiringConnector) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	const scopeID = "git-repository-scope:github.com/eshu-hq/wiring-probe"

	probes := []struct {
		name string
		call func() error
	}{
		{"Recovery.Refinalize", func() error {
			_, err := router.Admin.Recovery.Refinalize(ctx, recovery.RefinalizeFilter{ScopeIDs: []string{scopeID}})
			return err
		}},
		{"Reindexer.RequestReindex", func() error {
			_, err := router.Admin.Reindexer.RequestReindex(ctx, "repository")
			return err
		}},
		{"RepositoryReindexer.RequestRepositoryReindex", func() error {
			_, err := router.Admin.RepositoryReindexer.RequestRepositoryReindex(ctx, []string{scopeID})
			return err
		}},
		{"ReindexProgress.GetReindexState", func() error {
			_, err := router.Admin.ReindexProgress.GetReindexState(ctx, "repository")
			return err
		}},
		{"Trigger.Marker.InsertPending", func() error {
			trigger := router.AdminRetirement.Triggerer.(*retirement.Trigger)
			marker := trigger.Marker.(pgstatus.RetirementStore)
			_, err := marker.InsertPending(ctx, pgstatus.RetirementRequest{
				RetirementID: "rr_probe", RepoID: "repo-probe", ScopeID: scopeID,
				IdempotencyKeyHash: "hash", ReasonCode: pgstatus.RetirementReasonOperatorRetired,
			})
			return err
		}},
		{"Acknowledger.ResolveTarget", func() error {
			_, err := router.AdminTerminalFailure.Acknowledger.ResolveTarget(ctx, pgstatus.TerminalFailureAckRequest{
				CollectorKind: "git", InstanceID: "instance-probe", ScopeID: scopeID,
			})
			return err
		}},
		{"Ledger.ClaimReplayIdempotency", func() error {
			_, err := router.AdminTerminalFailure.Ledger.ClaimReplayIdempotency(ctx, "key-probe", "fingerprint", time.Now().UTC(), time.Hour)
			return err
		}},
	}
	for _, probe := range probes {
		before := connector.connects.Load()
		if err := probe.call(); err == nil {
			t.Fatalf("%s error = nil, want the stub connect failure", probe.name)
		}
		if after := connector.connects.Load(); after <= before {
			t.Fatalf("%s connects = %d before, %d after, want the call to reach the writer pool", probe.name, before, after)
		}
	}
}

func TestCoreGoEvidenceFencerWiringHasNoSupportsReadinessGate(t *testing.T) {
	t.Parallel()
	var _ pgstatus.GoEvidenceFencer = newGoEvidenceFencer(pgstatus.SQLDB{}, nil)
	res, err := newGoEvidenceFencer(pgstatus.SQLDB{}, nil).FenceStaleGoEvidence(
		context.Background(),
		[]scannercomponent.StaleEvidenceFence{},
		time.Now().UTC(),
	)
	if err != nil || res.Fenced != 0 || res.HoldersReopened != 0 {
		t.Fatalf("empty fence = (%+v, %v), want zero/nil", res, err)
	}
	raw, err := os.ReadFile("serve_adapters_core.go")
	if err != nil {
		t.Fatalf("read serve_adapters_core.go: %v", err)
	}
	source := string(raw)
	if strings.Contains(source, "WithSupportsReadiness") {
		t.Error("serve_adapters_core.go still references WithSupportsReadiness (retired in #12921)")
	}
	for _, kept := range []string{
		"WithHolderReopener(pgstatus.ReopenSupplyChainImpactHolderInTransaction)",
		"WithGoEvidenceLockObserver(",
	} {
		if !strings.Contains(source, kept) {
			t.Errorf("serve_adapters_core.go lost Go-evidence fence wiring %q", kept)
		}
	}
}
