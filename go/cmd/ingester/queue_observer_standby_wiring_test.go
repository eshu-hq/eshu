// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"io"
	"reflect"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
)

type ingesterEmptyConnector struct{}

func (ingesterEmptyConnector) Connect(context.Context) (driver.Conn, error) {
	return ingesterEmptyConn{}, nil
}
func (ingesterEmptyConnector) Driver() driver.Driver { return nil }

type ingesterEmptyConn struct{}

func (ingesterEmptyConn) Prepare(string) (driver.Stmt, error) { return nil, driver.ErrSkip }
func (ingesterEmptyConn) Close() error                        { return nil }
func (ingesterEmptyConn) Begin() (driver.Tx, error)           { return nil, driver.ErrSkip }
func (ingesterEmptyConn) QueryContext(context.Context, string, []driver.NamedValue) (driver.Rows, error) {
	return ingesterEmptyRows{}, nil
}

func (ingesterEmptyConn) ExecContext(context.Context, string, []driver.NamedValue) (driver.Result, error) {
	return driver.RowsAffected(0), nil
}

type ingesterEmptyRows struct{}

func (ingesterEmptyRows) Columns() []string         { return []string{"v"} }
func (ingesterEmptyRows) Close() error              { return nil }
func (ingesterEmptyRows) Next([]driver.Value) error { return io.EOF }

func TestIngesterQueueObserverUsesStandbyWhileAdmissionStaysOnPrimary(t *testing.T) {
	t.Parallel()

	primary := sql.OpenDB(ingesterEmptyConnector{})
	t.Cleanup(func() { _ = primary.Close() })

	standbyEnv := func(key string) string {
		switch key {
		case "ESHU_POSTGRES_DSN":
			return "postgres://primary.example:5432/eshu?sslmode=disable"
		case "ESHU_POSTGRES_READ_DSN":
			return "postgres://standby.example:5432/eshu?sslmode=disable"
		case "ESHU_POSTGRES_READ_TOPOLOGY":
			return "standby"
		default:
			return ""
		}
	}

	// Non-admission gauge refresher QueueObserverStore routes to standby when configured.
	gaugeObserver, gaugeDB, closeGauge, err := openIngesterQueueObserver(context.Background(), standbyEnv, primary, nil)
	if err != nil {
		t.Fatalf("openIngesterQueueObserver(standby) error = %v, want nil", err)
	}
	defer func() { _ = closeGauge() }()
	if gaugeObserver == nil {
		t.Fatal("gaugeObserver = nil, want *postgres.QueueObserverStore")
	}
	if gaugeDB == nil || gaugeDB == primary {
		t.Fatalf("gaugeDB = %p, want distinct standby *sql.DB (primary=%p)", gaugeDB, primary)
	}

	// Fallback to primary when no standby is configured.
	fallbackObserver, fallbackDB, closeFallback, err := openIngesterQueueObserver(
		context.Background(),
		func(key string) string {
			if key == "ESHU_POSTGRES_DSN" {
				return "postgres://primary.example:5432/eshu?sslmode=disable"
			}
			return ""
		},
		primary,
		nil,
	)
	if err != nil {
		t.Fatalf("openIngesterQueueObserver(fallback) error = %v, want nil", err)
	}
	defer func() { _ = closeFallback() }()
	if fallbackObserver == nil || fallbackDB != primary {
		t.Fatalf("fallbackDB = %p, want primary %p", fallbackDB, primary)
	}

	// Admission writer MUST remain bound to the primary instrumentedDB, never standby.
	primaryHandle := &postgres.InstrumentedDB{Inner: postgres.SQLDB{DB: primary}, StoreName: "ingester"}
	admissionWriter, err := ingesterAdmissionIntentWriter(primaryHandle, standbyEnv, nil, nil)
	if err != nil {
		t.Fatalf("ingesterAdmissionIntentWriter() error = %v, want nil", err)
	}
	depthReaderVal := reflect.ValueOf(admissionWriter).FieldByName("depthReader")
	if !depthReaderVal.IsValid() || depthReaderVal.IsNil() {
		t.Fatalf("admissionWriter.depthReader is invalid or nil: %T", admissionWriter)
	}
	queryerField := depthReaderVal.Elem().Elem().FieldByName("queryer")
	if queryerField.Elem().Pointer() != reflect.ValueOf(primaryHandle).Pointer() {
		t.Fatalf("admission depthReader queryer = %x, want primary handle %x",
			queryerField.Elem().Pointer(), reflect.ValueOf(primaryHandle).Pointer())
	}
}
