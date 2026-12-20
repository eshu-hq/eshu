// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgproto3"
)

func TestOpenStandbyGaugeReaderOrPrimaryFallsBackToPrimaryWhenUnconfigured(t *testing.T) {
	t.Parallel()

	primary := &sql.DB{}
	cases := []struct {
		name string
		env  map[string]string
	}{
		{
			name: "no read DSN",
			env:  map[string]string{"ESHU_POSTGRES_DSN": "postgres://writer.example:5432/eshu?sslmode=disable"},
		},
		{
			name: "read DSN equals writer DSN",
			env: map[string]string{
				"ESHU_POSTGRES_DSN":      "postgres://writer.example:5432/eshu?sslmode=disable",
				"ESHU_POSTGRES_READ_DSN": "postgres://writer.example:5432/eshu?sslmode=disable",
			},
		},
		{
			name: "explicit primary topology with separate reader login",
			env: map[string]string{
				"ESHU_POSTGRES_DSN":           "postgres://writer:secret@primary.example:5432/eshu?sslmode=disable",
				"ESHU_POSTGRES_READ_DSN":      "postgres://reader:secret@primary.example:5432/eshu?sslmode=disable",
				"ESHU_POSTGRES_READ_TOPOLOGY": "primary",
			},
		},
		{
			name: "single connection budget without standby still falls back cleanly",
			env: map[string]string{
				"ESHU_POSTGRES_DSN":            "postgres://writer.example:5432/eshu?sslmode=disable",
				"ESHU_POSTGRES_MAX_OPEN_CONNS": "1",
				"ESHU_POSTGRES_MAX_IDLE_CONNS": "1",
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			reader, closeFn, err := OpenStandbyGaugeReaderOrPrimary(
				context.Background(),
				func(k string) string { return tc.env[k] },
				primary,
				nil,
			)
			if err != nil {
				t.Fatalf("OpenStandbyGaugeReaderOrPrimary() error = %v, want nil", err)
			}
			if reader != primary {
				t.Fatalf("reader = %p, want primary %p fallback", reader, primary)
			}
			if err := closeFn(); err != nil {
				t.Fatalf("closeFn() error = %v, want nil", err)
			}
		})
	}
}

func TestOpenStandbyGaugeReaderOrPrimaryRejectsInvalidTopologyOrDSN(t *testing.T) {
	t.Parallel()

	primary := &sql.DB{}
	cases := []struct {
		name    string
		env     map[string]string
		wantSub string
	}{
		{
			name: "invalid topology",
			env: map[string]string{
				"ESHU_POSTGRES_DSN":           "postgres://writer.example:5432/eshu",
				"ESHU_POSTGRES_READ_DSN":      "postgres://standby.example:5432/eshu",
				"ESHU_POSTGRES_READ_TOPOLOGY": "replica-maybe",
			},
			wantSub: "ESHU_POSTGRES_READ_TOPOLOGY",
		},
		{
			name: "standby topology without distinct read DSN",
			env: map[string]string{
				"ESHU_POSTGRES_DSN":           "postgres://writer.example:5432/eshu",
				"ESHU_POSTGRES_READ_DSN":      "postgres://writer.example:5432/eshu",
				"ESHU_POSTGRES_READ_TOPOLOGY": "standby",
			},
			wantSub: "ESHU_POSTGRES_READ_TOPOLOGY=standby",
		},
		{
			name: "standby topology with empty read DSN",
			env: map[string]string{
				"ESHU_POSTGRES_DSN":           "postgres://writer.example:5432/eshu",
				"ESHU_POSTGRES_READ_TOPOLOGY": "standby",
			},
			wantSub: "ESHU_POSTGRES_READ_TOPOLOGY=standby",
		},
		{
			name: "malformed read DSN",
			env: map[string]string{
				"ESHU_POSTGRES_DSN":      "postgres://writer.example:5432/eshu",
				"ESHU_POSTGRES_READ_DSN": "://not-a-valid-dsn",
			},
			wantSub: "ESHU_POSTGRES_READ_DSN",
		},
		{
			name: "malformed reader members JSON",
			env: map[string]string{
				"ESHU_POSTGRES_DSN":          "postgres://writer.example:5432/eshu?sslmode=disable",
				"ESHU_POSTGRES_READ_DSN":     "postgres://standby.example:5432/eshu?sslmode=disable",
				"ESHU_POSTGRES_READ_MEMBERS": `[{"id":"","host":"standby-0","port":5432}]`,
			},
			wantSub: "ESHU_POSTGRES_READ_MEMBERS",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			reader, _, err := OpenStandbyGaugeReaderOrPrimary(
				context.Background(),
				func(k string) string { return tc.env[k] },
				primary,
				nil,
			)
			if err == nil || !strings.Contains(err.Error(), tc.wantSub) {
				t.Fatalf("OpenStandbyGaugeReaderOrPrimary() = (%v, %v), want error containing %q", reader, err, tc.wantSub)
			}
		})
	}
}

func TestOpenStandbyGaugeReaderOrPrimaryOpensBoundedPoolAndEnforcesStandby(t *testing.T) {
	t.Parallel()

	primary := &sql.DB{}
	env := map[string]string{
		"ESHU_POSTGRES_DSN":            "postgres://writer.example:5432/eshu?sslmode=disable",
		"ESHU_POSTGRES_READ_DSN":       "postgres://standby.example:5432/eshu?sslmode=disable",
		"ESHU_POSTGRES_READ_TOPOLOGY":  "standby",
		"ESHU_POSTGRES_READ_MEMBERS":   `[{"id":"r0","host":"standby-0.example","port":5432},{"id":"r1","host":"standby-1.example","port":5432}]`,
		"ESHU_POSTGRES_MAX_OPEN_CONNS": "30",
	}
	reader, closeFn, err := OpenStandbyGaugeReaderOrPrimary(
		context.Background(),
		func(k string) string { return env[k] },
		primary,
		nil,
	)
	if err != nil {
		t.Fatalf("OpenStandbyGaugeReaderOrPrimary() error = %v, want nil", err)
	}
	defer func() { _ = closeFn() }()
	if reader == nil || reader == primary {
		t.Fatalf("reader = %p, want distinct standby *sql.DB (primary=%p)", reader, primary)
	}
	if got := reader.Stats().MaxOpenConnections; got != standbyGaugeReaderMaxOpenConns {
		t.Fatalf("standby gauge pool MaxOpenConnections = %d, want %d", got, standbyGaugeReaderMaxOpenConns)
	}

	// Verify wire-level enforcement: default_transaction_read_only=on is sent in
	// startup parameters, a primary (in_hot_standby=off / pg_is_in_recovery=f) is
	// rejected on connect, and a physical standby (in_hot_standby=on / recovery=t)
	// is accepted.
	primaryAddr, primaryStartups := startMockRecoveryServer(t, false)
	badStandby, badClose, err := OpenStandbyGaugeReaderOrPrimary(
		context.Background(),
		func(k string) string {
			switch k {
			case "ESHU_POSTGRES_DSN":
				return "postgres://u@writer.example:5432/eshu?sslmode=disable"
			case "ESHU_POSTGRES_READ_DSN":
				return "postgres://u@" + primaryAddr + "/eshu?sslmode=disable"
			case "ESHU_POSTGRES_READ_TOPOLOGY":
				return "standby"
			default:
				return ""
			}
		},
		primary,
		nil,
	)
	if err != nil {
		t.Fatalf("OpenStandbyGaugeReaderOrPrimary(mock primary) build error = %v", err)
	}
	defer func() { _ = badClose() }()
	if pingErr := badStandby.PingContext(context.Background()); pingErr == nil {
		t.Fatal("standby reader pool accepted a mock primary (not in recovery); want standby validation rejection")
	}
	select {
	case params := <-primaryStartups:
		if got := params["default_transaction_read_only"]; got != "on" {
			t.Fatalf("startup default_transaction_read_only = %q, want on (%v)", got, params)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no startup packet reached mock primary")
	}

	standbyAddr, standbyStartups := startMockRecoveryServer(t, true)
	goodStandby, goodClose, err := OpenStandbyGaugeReaderOrPrimary(
		context.Background(),
		func(k string) string {
			switch k {
			case "ESHU_POSTGRES_DSN":
				return "postgres://u@writer.example:5432/eshu?sslmode=disable"
			case "ESHU_POSTGRES_READ_DSN":
				return "postgres://u@" + standbyAddr + "/eshu?sslmode=disable"
			case "ESHU_POSTGRES_READ_TOPOLOGY":
				return "standby"
			default:
				return ""
			}
		},
		primary,
		nil,
	)
	if err != nil {
		t.Fatalf("OpenStandbyGaugeReaderOrPrimary(mock standby) build error = %v", err)
	}
	defer func() { _ = goodClose() }()
	if pingErr := goodStandby.PingContext(context.Background()); pingErr != nil {
		t.Fatalf("standby reader pool rejected a valid standby in recovery: %v", pingErr)
	}
	select {
	case params := <-standbyStartups:
		if got := params["default_transaction_read_only"]; got != "on" {
			t.Fatalf("standby startup default_transaction_read_only = %q, want on (%v)", got, params)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no startup packet reached mock standby")
	}
}

func startMockRecoveryServer(t *testing.T, inRecovery bool) (string, <-chan map[string]string) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	startups := make(chan map[string]string, 4)
	hotStandby := "off"
	recoveryVal := "f"
	if inRecovery {
		hotStandby = "on"
		recoveryVal = "t"
	}
	go func() {
		for {
			conn, acceptErr := listener.Accept()
			if acceptErr != nil {
				return
			}
			go func(c net.Conn) {
				defer func() { _ = c.Close() }()
				_ = c.SetDeadline(time.Now().Add(5 * time.Second))
				backend := pgproto3.NewBackend(c, c)
				msg, recvErr := backend.ReceiveStartupMessage()
				if recvErr != nil {
					return
				}
				startup, ok := msg.(*pgproto3.StartupMessage)
				if !ok {
					return
				}
				select {
				case startups <- startup.Parameters:
				default:
				}
				backend.Send(&pgproto3.AuthenticationOk{})
				backend.Send(&pgproto3.ParameterStatus{Name: "server_version", Value: "18.7"})
				backend.Send(&pgproto3.ParameterStatus{Name: "in_hot_standby", Value: hotStandby})
				backend.Send(&pgproto3.ReadyForQuery{TxStatus: 'I'})
				if err := backend.Flush(); err != nil {
					return
				}
				for {
					frontMsg, qErr := backend.Receive()
					if qErr != nil {
						return
					}
					switch m := frontMsg.(type) {
					case *pgproto3.Query:
						val := "1"
						if strings.Contains(strings.ToLower(m.String), "pg_is_in_recovery") {
							val = recoveryVal
						}
						backend.Send(&pgproto3.RowDescription{
							Fields: []pgproto3.FieldDescription{{Name: []byte("v"), DataTypeOID: 25, DataTypeSize: -1, Format: 0}},
						})
						backend.Send(&pgproto3.DataRow{Values: [][]byte{[]byte(val)}})
						backend.Send(&pgproto3.CommandComplete{CommandTag: []byte("SELECT 1")})
						backend.Send(&pgproto3.ReadyForQuery{TxStatus: 'I'})
						if err := backend.Flush(); err != nil {
							return
						}
					case *pgproto3.Terminate:
						return
					default:
						backend.Send(&pgproto3.ReadyForQuery{TxStatus: 'I'})
						if err := backend.Flush(); err != nil {
							return
						}
					}
				}
			}(conn)
		}
	}()
	return listener.Addr().String(), startups
}
