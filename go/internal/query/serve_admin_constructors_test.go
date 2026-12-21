// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/admin/retirement"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/recovery"
	internalruntime "github.com/eshu-hq/eshu/go/internal/runtime"
	pgstatus "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	maintenance "github.com/eshu-hq/eshu/go/internal/storage/postgres/maintenance"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// adminConstructorCatalog is a repository catalog that matches nothing.
type adminConstructorCatalog struct{}

func (adminConstructorCatalog) MatchRepositories(context.Context, string) ([]querycontract.RepositoryCatalogEntry, error) {
	return nil, nil
}

// TestNewCoreAdminConstructorsNilDBReturnLiteralNil pins the nil-DB answer
// of every interface-returning constructor: a literal nil interface and no
// error, never a typed nil pointer that would defeat a handler's nil check.
func TestNewCoreAdminConstructorsNilDBReturnLiteralNil(t *testing.T) {
	t.Parallel()

	recoveryPort, err := NewCoreAdminRecovery(nil, &telemetry.Instruments{})
	if err != nil || recoveryPort != nil {
		t.Fatalf("NewCoreAdminRecovery(nil) = %T, %v; want nil interface, nil error", recoveryPort, err)
	}
	reindexer, err := NewCoreAdminReindexer(nil)
	if err != nil || reindexer != nil {
		t.Fatalf("NewCoreAdminReindexer(nil) = %T, %v; want nil interface, nil error", reindexer, err)
	}
	if got := NewCoreAdminRepositoryReindexer(nil); got != nil {
		t.Fatalf("NewCoreAdminRepositoryReindexer(nil) = %T, want nil interface", got)
	}
	audit := &adminWiringAudit{}
	retire := NewCoreAdminRetirementHandler(nil, adminConstructorCatalog{}, audit, &telemetry.Instruments{})
	if retire == nil || !reflect.DeepEqual(*retire, AdminRetirementHandler{}) {
		t.Fatalf("NewCoreAdminRetirementHandler(nil) = %#v, want the empty handler", retire)
	}
	ack := NewCoreAdminTerminalFailureHandler(nil, audit, &telemetry.Instruments{})
	if ack == nil || !reflect.DeepEqual(*ack, AdminTerminalFailureHandler{}) {
		t.Fatalf("NewCoreAdminTerminalFailureHandler(nil) = %#v, want the empty handler", ack)
	}
}

// TestNewCoreAdminConstructorsNilDBHandlersAnswer503 proves a handler built
// from the nil-DB results answers its configured 503 instead of panicking.
func TestNewCoreAdminConstructorsNilDBHandlersAnswer503(t *testing.T) {
	t.Parallel()

	recoveryPort, _ := NewCoreAdminRecovery(nil, nil)
	reindexer, _ := NewCoreAdminReindexer(nil)
	adminHandler := &AdminHandler{
		Recovery:            recoveryPort,
		Reindexer:           reindexer,
		Repositories:        adminConstructorCatalog{},
		RepositoryReindexer: NewCoreAdminRepositoryReindexer(nil),
	}
	mux := http.NewServeMux()
	adminHandler.Mount(mux)
	NewCoreAdminRetirementHandler(nil, adminConstructorCatalog{}, nil, nil).Mount(mux)
	NewCoreAdminTerminalFailureHandler(nil, nil, nil).Mount(mux)

	cases := []struct {
		path   string
		body   string
		detail string
	}{
		{"/api/v0/admin/refinalize", `{"scope_ids":["scope-a"]}`, "recovery handler not configured"},
		{"/api/v0/admin/reindex", `{"ingester":"repository"}`, "reindex handler not configured"},
		{
			"/api/v0/admin/reindex", `{"ingester":"repository","scope":"repository","repositories":["repo-a"]}`,
			"repository reindex handler not configured",
		},
		{"/api/v0/admin/repository-retirements", `{}`, "repository retirement handler not configured"},
		{
			"/api/v0/admin/collector-failures/acknowledge", `{}`,
			"collector terminal failure acknowledgement is not configured",
		},
	}
	for _, tc := range cases {
		t.Run(tc.path+" "+tc.detail, func(t *testing.T) {
			t.Parallel()
			req := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(tc.body))
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			if rec.Code != http.StatusServiceUnavailable {
				t.Fatalf("status = %d, want 503; body %s", rec.Code, rec.Body.String())
			}
			var body map[string]string
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatalf("decode body %q: %v", rec.Body.String(), err)
			}
			if body["detail"] != tc.detail {
				t.Fatalf("detail = %q, want %q", body["detail"], tc.detail)
			}
		})
	}
}

// TestNewCoreAdminConstructorsWithDBBindTheWriter pins the dynamic type each
// constructor returns over a writer, and that construction performs no
// connect.
func TestNewCoreAdminConstructorsWithDBBindTheWriter(t *testing.T) {
	t.Parallel()

	database, connector := newAdminWiringDB(t)
	recoveryPort, err := NewCoreAdminRecovery(database, nil)
	if err != nil {
		t.Fatalf("NewCoreAdminRecovery() error = %v", err)
	}
	if _, ok := recoveryPort.(*recovery.Handler); !ok {
		t.Fatalf("NewCoreAdminRecovery() = %T, want *recovery.Handler", recoveryPort)
	}
	reindexer, err := NewCoreAdminReindexer(database)
	if err != nil {
		t.Fatalf("NewCoreAdminReindexer() error = %v", err)
	}
	if _, ok := reindexer.(*internalruntime.StatusRequestHandler); !ok {
		t.Fatalf("NewCoreAdminReindexer() = %T, want *runtime.StatusRequestHandler", reindexer)
	}
	if got := NewCoreAdminRepositoryReindexer(database); reflect.TypeOf(got) != reflect.TypeOf(maintenance.RepositoryReindexStore{}) {
		t.Fatalf("NewCoreAdminRepositoryReindexer() = %T, want maintenance.RepositoryReindexStore", got)
	}
	catalog := adminConstructorCatalog{}
	audit := &adminWiringAudit{}
	instruments := &telemetry.Instruments{}
	retire := NewCoreAdminRetirementHandler(database, catalog, audit, instruments)
	if retire.Catalog != catalog || retire.Audit != audit || retire.Triggerer == nil {
		t.Fatalf("NewCoreAdminRetirementHandler() = %#v, want the passed catalog and audit and a trigger", retire)
	}
	trigger, ok := retire.Triggerer.(*retirement.Trigger)
	if !ok {
		t.Fatalf("Triggerer = %T, want *retirement.Trigger", retire.Triggerer)
	}
	fencer, ok := trigger.Fencer.(pgstatus.RetirementFencer)
	if !ok || fencer.GoEvidenceFencer == nil {
		t.Fatalf("RetirementFencer.GoEvidenceFencer = %#v, want non-nil wired fencer", trigger.Fencer)
	}
	ack := NewCoreAdminTerminalFailureHandler(database, audit, instruments)
	if _, ok := ack.Acknowledger.(*pgstatus.TerminalFailureAckStore); !ok {
		t.Fatalf("Acknowledger = %T, want *postgres.TerminalFailureAckStore", ack.Acknowledger)
	}
	if got := fmt.Sprintf("%T", ack.Ledger); got != "*store.postgresStore" {
		t.Fatalf("Ledger = %s, want *store.postgresStore", got)
	}
	if ack.Audit != audit || ack.Instruments != instruments {
		t.Fatalf("audit/instruments = %T/%p, want the passed values", ack.Audit, ack.Instruments)
	}
	if got := connector.connects.Load(); got != 0 {
		t.Fatalf("connects during construction = %d, want 0", got)
	}
}
