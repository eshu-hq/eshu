// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"
)

func TestTargetSessionAttrsRoleOverride(t *testing.T) {
	writer := os.Getenv("ESHU_READER_TEST_WRITER_DSN")
	reader := os.Getenv("ESHU_READER_TEST_READER_DSN")
	if writer == "" || reader == "" {
		t.Skip("owned PostgreSQL fixture not configured")
	}
	cases := []struct{ name, writer, reader string }{
		{"same DSN", writer + "&target_session_attrs=read-write", ""},
		{"physical standby", writer, reader + "&target_session_attrs=read-write"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := LoadConfig(func(key string) string {
				switch key {
				case "ESHU_POSTGRES_DSN":
					return tc.writer
				case "ESHU_POSTGRES_READ_DSN":
					return tc.reader
				default:
					return ""
				}
			})
			if err != nil {
				t.Fatal(err)
			}
			access, err := Open(context.Background(), cfg, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer access.Close()
			ctx := context.Background()
			if err := access.Ping(ctx); err != nil {
				t.Fatal(err)
			}
			if _, err := access.reader.ExecContext(ctx, "CREATE TABLE eshu_reader_forbidden(id integer)"); err == nil {
				t.Fatal("reader accepted write")
			}
			access.reader.SetConnMaxLifetime(time.Nanosecond)
			if _, err := access.reader.ExecContext(ctx, "CREATE TABLE eshu_reader_forbidden(id integer)"); err == nil {
				t.Fatal("reconnected reader accepted write")
			}
		})
	}
}

func TestAccessWrongDatabaseFailsBeforePoolExposure(t *testing.T) {
	writer := os.Getenv("ESHU_READER_TEST_WRITER_DSN")
	reader := os.Getenv("ESHU_READER_TEST_READER_DSN")
	if writer == "" || reader == "" {
		t.Skip("owned PostgreSQL fixture not configured")
	}
	cfg, err := LoadConfig(func(key string) string {
		switch key {
		case "ESHU_POSTGRES_DSN":
			return writer
		case "ESHU_POSTGRES_READ_DSN":
			return strings.Replace(reader, "/eshu?", "/shim_wrong?", 1)
		default:
			return ""
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	access, err := Open(context.Background(), cfg, nil)
	if access != nil || !errors.Is(err, ErrWrongTopology) || strings.Contains(err.Error(), "shim_wrong") {
		t.Fatalf("wrong database startup: access=%v err=%v", access, err)
	}
}

func TestAccessRefusesReadOnlyWriterAtStartup(t *testing.T) {
	writer := os.Getenv("ESHU_READER_TEST_WRITER_DSN")
	if writer == "" {
		t.Skip("owned PostgreSQL fixture not configured")
	}
	cfg, err := LoadConfig(func(key string) string {
		if key == "ESHU_POSTGRES_DSN" {
			return writer + "&default_transaction_read_only=on"
		}
		return ""
	})
	if err != nil {
		t.Fatal(err)
	}
	access, err := Open(context.Background(), cfg, nil)
	if access != nil || err == nil || strings.Contains(err.Error(), "read only connection") || !strings.Contains(err.Error(), "PostgreSQL writer identity unavailable") {
		t.Fatalf("read-only writer startup: access=%v err=%v", access, err)
	}
}

func TestOpenRejectsInvalidCandidateConfigBeforeDial(t *testing.T) {
	cfg := Config{WriterDSN: "postgres://user:secret@writer/db?connect_timeout=bogus", ReadDSN: "postgres://user:secret@writer/db?connect_timeout=bogus", SamePrimary: true, WriterMaxOpenConns: 1, ReadMaxOpenConns: 1, PingTimeout: time.Second, ReplayTimeout: time.Second}
	_, err := Open(context.Background(), cfg, nil)
	if err == nil || strings.Contains(err.Error(), "secret") || !strings.Contains(err.Error(), "endpoint configuration") {
		t.Fatalf("invalid candidate config: %v", err)
	}
}

func TestAccessWriterDoesNotClaimInfraDerivation(t *testing.T) {
	access := testAccess(t, "")
	var marker string
	if err := access.Writer().QueryRowContext(context.Background(), "SELECT COALESCE(current_setting('eshu.infra_inventory_writer', true), '')").Scan(&marker); err != nil {
		t.Fatal(err)
	}
	if marker != "" {
		t.Fatalf("API/MCP writer falsely claims infra derivation: %q", marker)
	}
	access.writer.SetConnMaxLifetime(time.Nanosecond)
	if err := access.Writer().QueryRowContext(context.Background(), "SELECT COALESCE(current_setting('eshu.infra_inventory_writer', true), '')").Scan(&marker); err != nil {
		t.Fatal(err)
	}
	if marker != "" {
		t.Fatalf("reconnected API/MCP writer falsely claims infra derivation: %q", marker)
	}
}
