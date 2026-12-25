// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgproto3"
	"github.com/jackc/pgx/v5/pgtype"
	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/eshu-hq/eshu/go/internal/core/bootstrapauth"
	pgstatus "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/boundederr"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/infra/inventory"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

type coreWireFailureMode int

const (
	coreWireFailClass22 coreWireFailureMode = iota
	coreWireFailEncode
)

type coreWireServer struct {
	dsn           string
	listener      net.Listener
	writerSetSeen atomic.Int64
}

// startCoreWireServer runs a minimal PostgreSQL wire server that accepts pgx
// startup, inventory.WriterSessionSQL, and startup PingContext, then faults
// the ContentReader query according to mode so the real pgx/stdlib driver,
// core-api's Postgres opener, ContentReader, and OTel span recording run end
// to end without a live database.
func startCoreWireServer(t *testing.T, mode coreWireFailureMode, secretParam string) *coreWireServer {
	t.Helper()

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Listen() error = %v", err)
	}
	t.Cleanup(func() { _ = listener.Close() })

	srv := &coreWireServer{
		dsn:      "postgres://coreapi@" + listener.Addr().String() + "/eshu?sslmode=disable&connect_timeout=5",
		listener: listener,
	}
	go func() {
		for {
			raw, acceptErr := listener.Accept()
			if acceptErr != nil {
				return
			}
			go srv.serveConn(raw, mode, secretParam)
		}
	}()
	return srv
}

func (s *coreWireServer) serveConn(raw net.Conn, mode coreWireFailureMode, secretParam string) {
	defer func() { _ = raw.Close() }()
	backend := pgproto3.NewBackend(raw, raw)
	if _, err := backend.ReceiveStartupMessage(); err != nil {
		return
	}
	backend.Send(&pgproto3.AuthenticationOk{})
	backend.Send(&pgproto3.ReadyForQuery{TxStatus: 'I'})

	var (
		parsedQuery string
		failed      bool
	)
	for backend.Flush() == nil {
		msg, err := backend.Receive()
		if err != nil {
			return
		}
		switch m := msg.(type) {
		case *pgproto3.Query:
			q := strings.TrimSpace(m.String)
			if q == inventory.WriterSessionSQL {
				s.writerSetSeen.Add(1)
				backend.Send(&pgproto3.CommandComplete{CommandTag: []byte("SET")})
				backend.Send(&pgproto3.ReadyForQuery{TxStatus: 'I'})
				continue
			}
			if q == "" || q == ";" {
				backend.Send(&pgproto3.EmptyQueryResponse{})
				backend.Send(&pgproto3.ReadyForQuery{TxStatus: 'I'})
				continue
			}
			backend.Send(&pgproto3.CommandComplete{CommandTag: []byte("SELECT 1")})
			backend.Send(&pgproto3.ReadyForQuery{TxStatus: 'I'})
		case *pgproto3.Parse:
			parsedQuery = strings.TrimSpace(m.Query)
			if parsedQuery == inventory.WriterSessionSQL {
				s.writerSetSeen.Add(1)
				backend.Send(&pgproto3.ParseComplete{})
				continue
			}
			if strings.Contains(parsedQuery, "content_files") && mode == coreWireFailClass22 {
				failed = true
				backend.Send(&pgproto3.ErrorResponse{
					Severity: "ERROR",
					Code:     "22P02",
					Message:  `invalid input syntax for type integer: "` + secretParam + `"`,
				})
				continue
			}
			backend.Send(&pgproto3.ParseComplete{})
		case *pgproto3.Describe:
			if failed {
				continue
			}
			if strings.Contains(parsedQuery, "content_files") && mode == coreWireFailEncode {
				backend.Send(&pgproto3.ParameterDescription{ParameterOIDs: []uint32{
					pgtype.TextOID,
					pgtype.Int4OID,
				}})
				backend.Send(&pgproto3.NoData{})
				continue
			}
			backend.Send(&pgproto3.ParameterDescription{})
			backend.Send(&pgproto3.NoData{})
		case *pgproto3.Bind:
			if failed {
				continue
			}
			backend.Send(&pgproto3.BindComplete{})
		case *pgproto3.Execute:
			if failed {
				continue
			}
			if parsedQuery == inventory.WriterSessionSQL {
				backend.Send(&pgproto3.CommandComplete{CommandTag: []byte("SET")})
				continue
			}
			backend.Send(&pgproto3.EmptyQueryResponse{})
		case *pgproto3.Sync:
			failed = false
			backend.Send(&pgproto3.ReadyForQuery{TxStatus: 'I'})
		case *pgproto3.Terminate:
			return
		}
	}
}

// TestCorePostgresContentReaderBoundsSpanErrorsAndPreservesUnwrap is the #12064
// regression test: statement/encode and SQLSTATE class 22 failures through
// core-api's Postgres opener + ContentReader must record ONLY the fixed bounded
// error text on the OTel span (never echoing request parameter values), keep
// writer connect hooks intact, withhold parameter values from operator logs,
// and preserve errors.As / errors.Unwrap classification.
func TestCorePostgresContentReaderBoundsSpanErrorsAndPreservesUnwrap(t *testing.T) {
	cases := []struct {
		name             string
		mode             coreWireFailureMode
		secretParam      string
		wantLogSubstring string
		wantSQLState     string
	}{
		{
			name:             "sqlstate class 22 data exception",
			mode:             coreWireFailClass22,
			secretParam:      "tenant-secret-class22-12064",
			wantLogSubstring: "data exception message withheld (SQLSTATE 22P02)",
			wantSQLState:     "22P02",
		},
		{
			name:             "pgx argument encode failure",
			mode:             coreWireFailEncode,
			secretParam:      "4242424242",
			wantLogSubstring: "driver error text withheld",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			recorder := tracetest.NewSpanRecorder()
			provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
			prevProvider := otel.GetTracerProvider()
			otel.SetTracerProvider(provider)
			t.Cleanup(func() {
				otel.SetTracerProvider(prevProvider)
				_ = provider.Shutdown(context.Background())
			})

			wire := startCoreWireServer(t, tc.mode, tc.secretParam)
			var logs bytes.Buffer
			logger := slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))

			rawDB, err := openCorePostgres(context.Background(), func(key string) string {
				if key == "ESHU_POSTGRES_DSN" {
					return wire.dsn
				}
				return ""
			}, logger)
			if err != nil {
				t.Fatalf("openCorePostgres() error = %v", err)
			}
			t.Cleanup(func() { _ = rawDB.Close() })

			if wire.writerSetSeen.Load() == 0 {
				t.Fatalf("writer connect hook %q did not run on connect", inventory.WriterSessionSQL)
			}

			instruments, err := telemetry.NewInstruments(otel.Meter(telemetry.DefaultSignalName))
			if err != nil {
				t.Fatalf("NewInstruments() error = %v", err)
			}
			store := pgstatus.NewContentStore(bootstrapauth.InstrumentedDB(rawDB, instruments, "content_store"))
			switch tc.mode {
			case coreWireFailClass22:
				_, err = store.GetFileContent(context.Background(), tc.secretParam, "README.md")
			case coreWireFailEncode:
				_, err = store.SearchFileContent(context.Background(), "go", "", 4242424242)
			}
			if err == nil {
				t.Fatal("ContentStore query error = nil, want bounded statement error")
			}

			// 1. Returned error must be bounded and never echo the request value.
			if strings.Contains(err.Error(), tc.secretParam) {
				t.Fatalf("returned error leaks request parameter %q: %q", tc.secretParam, err.Error())
			}
			if !strings.Contains(err.Error(), "postgres store statement failed") {
				t.Fatalf("returned error = %q, want fixed bounded text %q", err.Error(), "postgres store statement failed")
			}

			// 2. OTel span recorded via span.RecordError(err) must hold ONLY the
			//    fixed bounded error message with zero parameter leakage.
			ended := recorder.Ended()
			if len(ended) == 0 {
				t.Fatal("expected at least one recorded OTel span from ContentReader")
			}
			var exceptionMessages []string
			for _, sp := range ended {
				for _, ev := range sp.Events() {
					if ev.Name != "exception" {
						continue
					}
					for _, attr := range ev.Attributes {
						if string(attr.Key) == "exception.message" {
							exceptionMessages = append(exceptionMessages, attr.Value.AsString())
						}
					}
				}
			}
			if len(exceptionMessages) == 0 {
				t.Fatalf("expected OTel exception event on ContentReader span, got spans=%d", len(ended))
			}
			for _, msg := range exceptionMessages {
				if msg != "postgres store statement failed" {
					t.Errorf("span exception.message = %q, want exact fixed bounded string %q", msg, "postgres store statement failed")
				}
				if strings.Contains(msg, tc.secretParam) {
					t.Errorf("span exception.message leaks request parameter %q: %q", tc.secretParam, msg)
				}
			}

			// 3. Unwrap / errors.As must preserve the underlying driver error.
			var bounded *boundederr.Error
			if !errors.As(err, &bounded) {
				t.Fatalf("errors.As(*boundederr.Error) = false for err=%v", err)
			}
			if bounded.Kind() != boundederr.KindFailed {
				t.Errorf("bounded.Kind() = %q, want %q", bounded.Kind(), boundederr.KindFailed)
			}
			cause := bounded.Unwrap()
			if cause == nil {
				t.Fatal("bounded.Unwrap() = nil, want underlying driver error")
			}
			if !strings.Contains(cause.Error(), tc.secretParam) {
				t.Fatalf("control: underlying driver error %q lacks %q; fixture did not exercise value echo", cause.Error(), tc.secretParam)
			}
			if tc.wantSQLState != "" {
				var pgErr *pgconn.PgError
				if !errors.As(err, &pgErr) || pgErr.Code != tc.wantSQLState {
					t.Errorf("errors.As(*pgconn.PgError) = (%v), want SQLSTATE %q", pgErr, tc.wantSQLState)
				}
			}

			// 4. Operator log must record postgres.store.error with withheld detail
			//    and zero request parameter leakage.
			logOut := logs.String()
			if strings.Contains(logOut, tc.secretParam) {
				t.Errorf("operator log leaks request parameter %q:\n%s", tc.secretParam, logOut)
			}
			for _, want := range []string{`"event_name":"postgres.store.error"`, `"failure_class":"failed"`, tc.wantLogSubstring} {
				if !strings.Contains(logOut, want) {
					t.Errorf("operator log lacks %q:\n%s", want, logOut)
				}
			}
		})
	}
}
