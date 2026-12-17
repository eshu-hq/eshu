// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"io"
	"reflect"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	noopmetric "go.opentelemetry.io/otel/metric/noop"
	nooptrace "go.opentelemetry.io/otel/trace/noop"
)

type stubLSNFencedReader struct {
	calls int
}

func (s *stubLSNFencedReader) ReadAtOrAfterLSN(ctx context.Context, _ string, fn func(context.Context, db.Queryer) error) error {
	s.calls++
	return fn(ctx, nil)
}

func TestLSNFencedRoutingAdmittedAndKeepsWinnersAuditOnPrimary(t *testing.T) {
	t.Parallel()

	env := staleWiringGetenv("lsn-fenced")
	if !lsnFencedRoutingAdmitted(env) {
		t.Fatal("lsnFencedRoutingAdmitted(lsn-fenced) = false, want true")
	}
	if winnersStaleAccessAdmitted(env) {
		t.Fatal("winnersStaleAccessAdmitted(lsn-fenced) = true, want false (maintenance sweeps stay on primary)")
	}
	if err := winnersStaleAccessRoutingError(env); err != nil {
		t.Fatalf("winnersStaleAccessRoutingError(lsn-fenced) = %v, want nil", err)
	}
	access, cleanup, err := openWinnersStaleAccessIfEnabled(context.Background(), env, nil, nil, nil)
	if err != nil {
		t.Fatalf("openWinnersStaleAccessIfEnabled(lsn-fenced) error = %v, want nil", err)
	}
	if access != nil {
		t.Fatal("openWinnersStaleAccessIfEnabled(lsn-fenced) opened stale access, want nil")
	}
	cleanup()
}

func TestOpenLSNFencedAccessAttemptsOpenWhenEnabled(t *testing.T) {
	t.Parallel()

	getenv := func(key string) string {
		switch key {
		case "ESHU_POSTGRES_READ_ROUTING":
			return "lsn-fenced"
		case "ESHU_POSTGRES_DSN":
			return "postgresql://127.0.0.1:1/eshu?connect_timeout=2"
		case "ESHU_POSTGRES_READ_DSN":
			return "postgresql://127.0.0.1:2/eshu?connect_timeout=2"
		case "ESHU_POSTGRES_READ_TOPOLOGY":
			return "standby"
		}
		return ""
	}
	meter := noopmetric.NewMeterProvider().Meter("lsn-fenced-wiring")
	tracer := nooptrace.NewTracerProvider().Tracer("lsn-fenced-wiring")
	access, _, err := openLSNFencedAccessIfEnabled(context.Background(), getenv, meter, tracer, nil)
	if err == nil {
		t.Fatal("lsn-fenced with closed-port DSN: error = nil, want open failure")
	}
	if access != nil {
		t.Fatal("lsn-fenced with closed-port DSN: opened access despite error")
	}
	if !strings.Contains(err.Error(), "writer identity unavailable") {
		t.Fatalf("lsn-fenced open error = %v, want bootstrap dial failure", err)
	}
}

func TestBuildReducerServiceWithLSNReaderWiresSupplyChainStoresAndKeepsPrimaryHandle(t *testing.T) {
	t.Parallel()

	database := &supplyChainReadinessWiringDB{}
	slot := newLSNFencedReaderSlot(database)
	stub := &stubLSNFencedReader{}
	slot.Set(stub)

	env := map[string]string{
		"ESHU_POSTGRES_READ_DSN":      "postgres://replica.invalid:1/eshu?sslmode=disable",
		"ESHU_POSTGRES_READ_TOPOLOGY": "standby",
		"ESHU_POSTGRES_READ_ROUTING":  "lsn-fenced",
	}
	service, err := buildReducerServiceWithLSNReader(
		context.Background(), database, stubGraphExecutor{}, stubCypherExecutor{},
		postgres.NewSharedIntentStore(database), stubCypherReader{}, stubCypherReader{},
		obligationConsumerDisabledGetenv(func(key string) string { return env[key] }),
		nil, nil, nil, nil, slot, nil,
	)
	if err != nil {
		t.Fatalf("buildReducerServiceWithLSNReader() error = %v", err)
	}
	wantDB := reflect.ValueOf(database).Pointer()
	wantSlot := reflect.ValueOf(slot).Pointer()
	handler := supplyChainImpactRegisteredHandler(t, service)

	// Primary handles remain intact on every store.
	for name, got := range map[string]reflect.Value{
		"impact fact loader":         wiringField(t, wiringField(t, handler, "FactLoader"), "database"),
		"authorized evidence loader": wiringField(t, wiringField(t, handler, "AuthorizedEvidenceLoader"), "database"),
		"fan-out store reads":        wiringField(t, wiringField(t, handler, "FanOut"), "Beginner"),
		"fan-out store statements":   wiringField(t, wiringField(t, handler, "FanOut"), "DB"),
	} {
		if wiringHandle(t, name, got) != wantDB {
			t.Errorf("%s does not keep primary database handle", name)
		}
	}

	// LSN-fenced reader slot is wired into FactStore, AuthorizedEvidenceLoader, and FanOut.
	for name, got := range map[string]reflect.Value{
		"impact fact loader lsnReader":         wiringField(t, wiringField(t, handler, "FactLoader"), "lsnReader"),
		"authorized evidence loader lsnReader": wiringField(t, wiringField(t, handler, "AuthorizedEvidenceLoader"), "lsnReader"),
		"fan-out store LSNReader":              wiringField(t, wiringField(t, handler, "FanOut"), "LSNReader"),
	} {
		if wiringHandle(t, name, got) != wantSlot {
			t.Errorf("%s does not hold the LSN-fenced reader slot", name)
		}
	}

	// Winners maintainer auditor remains primary-backed.
	if service.SupplyChainImpactWinnersMaintainer != nil {
		if _, ok := service.SupplyChainImpactWinnersMaintainer.Auditor.(postgres.SupplyChainImpactWinnersStore); !ok {
			t.Fatalf("winners auditor = %T, want primary postgres.SupplyChainImpactWinnersStore", service.SupplyChainImpactWinnersMaintainer.Auditor)
		}
	}
}

type emptySQLDBConnector struct{}

func (emptySQLDBConnector) Connect(context.Context) (driver.Conn, error) { return emptySQLConn{}, nil }
func (emptySQLDBConnector) Driver() driver.Driver                        { return nil }

type emptySQLConn struct{}

func (emptySQLConn) Prepare(string) (driver.Stmt, error) { return nil, driver.ErrSkip }
func (emptySQLConn) Close() error                        { return nil }
func (emptySQLConn) Begin() (driver.Tx, error)           { return nil, driver.ErrSkip }
func (emptySQLConn) QueryContext(context.Context, string, []driver.NamedValue) (driver.Rows, error) {
	return emptySQLRows{}, nil
}

func (emptySQLConn) ExecContext(context.Context, string, []driver.NamedValue) (driver.Result, error) {
	return driver.RowsAffected(0), nil
}

type emptySQLRows struct{}

func (emptySQLRows) Columns() []string         { return []string{"v"} }
func (emptySQLRows) Close() error              { return nil }
func (emptySQLRows) Next([]driver.Value) error { return io.EOF }

func TestBuildObservedReducerServiceWithRoutingOffLeavesLSNReaderNil(t *testing.T) {
	t.Parallel()

	rawDB := sql.OpenDB(emptySQLDBConnector{})
	t.Cleanup(func() { _ = rawDB.Close() })

	meter := noopmetric.NewMeterProvider().Meter("lsn-fenced-wiring")
	instruments, err := telemetry.NewInstruments(meter)
	if err != nil {
		t.Fatalf("telemetry.NewInstruments() error = %v", err)
	}
	service, _, _, _, err := buildObservedReducerService(
		context.Background(),
		rawDB,
		stubGraphExecutor{},
		stubCypherExecutor{},
		stubCypherReader{},
		stubCypherReader{},
		obligationConsumerDisabledGetenv(func(string) string { return "" }),
		nooptrace.NewTracerProvider().Tracer("lsn-fenced-wiring"),
		instruments,
		meter,
		nil,
		nil,
	)
	if err != nil {
		t.Fatalf("buildObservedReducerService() error = %v", err)
	}
	handler := supplyChainImpactRegisteredHandler(t, service)
	for name, got := range map[string]reflect.Value{
		"impact fact loader lsnReader":         wiringField(t, wiringField(t, handler, "FactLoader"), "lsnReader"),
		"authorized evidence loader lsnReader": wiringField(t, wiringField(t, handler, "AuthorizedEvidenceLoader"), "lsnReader"),
		"fan-out store LSNReader":              wiringField(t, wiringField(t, handler, "FanOut"), "LSNReader"),
	} {
		if !got.IsNil() {
			t.Errorf("%s = %s (non-nil interface), want nil when ESHU_POSTGRES_READ_ROUTING=off", name, got.Elem().Type())
		}
	}
}
