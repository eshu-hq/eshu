// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"strings"
	"testing"
)

func TestLoadConfigSplitsOneBudget(t *testing.T) {
	tests := []struct {
		name                                     string
		env                                      map[string]string
		readOpen, writeOpen, readIdle, writeIdle int
	}{
		{"default same endpoint", map[string]string{"ESHU_POSTGRES_DSN": "postgres://user:secret@writer/db"}, 15, 15, 5, 5},
		{"distinct endpoint", map[string]string{"ESHU_CONTENT_STORE_DSN": "postgres://user:secret@writer/db", "ESHU_POSTGRES_READ_DSN": "postgres://user:secret@reader/db"}, 15, 15, 5, 5},
		{"allocate reader", map[string]string{"ESHU_POSTGRES_DSN": "postgres://writer/db", "ESHU_POSTGRES_READ_MAX_OPEN_CONNS": "28"}, 28, 2, 8, 2},
		{"explicit idle", map[string]string{"ESHU_POSTGRES_DSN": "postgres://writer/db", "ESHU_POSTGRES_READ_MAX_OPEN_CONNS": "28", "ESHU_POSTGRES_READ_MAX_IDLE_CONNS": "9"}, 28, 2, 9, 1},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := LoadConfig(func(key string) string { return tc.env[key] })
			if err != nil {
				t.Fatal(err)
			}
			if cfg.ReadMaxOpenConns != tc.readOpen || cfg.WriterMaxOpenConns != tc.writeOpen || cfg.ReadMaxIdleConns != tc.readIdle || cfg.WriterMaxIdleConns != tc.writeIdle {
				t.Fatalf("pool split = %+v", cfg)
			}
			if cfg.ReadDSN == "" || cfg.WriterDSN == "" {
				t.Fatal("missing endpoint")
			}
		})
	}
}

func TestLoadConfigAdmitsStagedAuditsRouting(t *testing.T) {
	base := map[string]string{
		"ESHU_POSTGRES_DSN":           "postgres://writer/db",
		"ESHU_POSTGRES_READ_DSN":      "postgres://reader/db",
		"ESHU_POSTGRES_READ_TOPOLOGY": "standby",
	}
	for mode, want := range map[string]ReadRouting{
		"":              ReadRoutingOff,
		"off":           ReadRoutingOff,
		"stale-audits":  ReadRoutingStaleAudits,
		"staged-audits": ReadRoutingStagedAudits,
		"lsn-fenced":    ReadRoutingLSNFenced,
	} {
		env := map[string]string{}
		for k, v := range base {
			env[k] = v
		}
		env["ESHU_POSTGRES_READ_ROUTING"] = mode
		cfg, err := LoadConfig(func(key string) string { return env[key] })
		if err != nil {
			t.Fatalf("routing %q rejected: %v", mode, err)
		}
		if cfg.ReadRouting != want {
			t.Fatalf("routing %q = %q, want %q", mode, cfg.ReadRouting, want)
		}
	}
	env := map[string]string{}
	for k, v := range base {
		env[k] = v
	}
	env["ESHU_POSTGRES_READ_ROUTING"] = "bogus-mode"
	if _, err := LoadConfig(func(key string) string { return env[key] }); err == nil {
		t.Fatal("bogus routing accepted, want rejection")
	}
}

func TestLoadConfigFleetKeepsFourIdleConnectionsPerMember(t *testing.T) {
	const members = `[{"id":"a","host":"reader-a","port":5432},{"id":"b","host":"reader-b","port":5432}]`
	const threeMembers = `[{"id":"a","host":"reader-a","port":5432},{"id":"b","host":"reader-b","port":5432},{"id":"c","host":"reader-c","port":5432}]`
	for _, tc := range []struct {
		name      string
		env       map[string]string
		readIdle  int
		totalIdle int
		wantErr   string
	}{
		{"default", nil, 8, 10, ""},
		{"explicit floor", map[string]string{"ESHU_POSTGRES_READ_MAX_IDLE_CONNS": "8"}, 8, 10, ""},
		{"explicit below floor", map[string]string{"ESHU_POSTGRES_READ_MAX_IDLE_CONNS": "7"}, 0, 0, "ESHU_POSTGRES_READ_MAX_IDLE_CONNS"},
		{"total below floor", map[string]string{"ESHU_POSTGRES_MAX_IDLE_CONNS": "7"}, 0, 0, "ESHU_POSTGRES_MAX_IDLE_CONNS"},
		{"three members", map[string]string{"ESHU_POSTGRES_READ_MEMBERS": threeMembers, "ESHU_POSTGRES_MAX_IDLE_CONNS": "14"}, 12, 14, ""},
		{"three members with default idle budget", map[string]string{"ESHU_POSTGRES_READ_MEMBERS": threeMembers}, 0, 0, "ESHU_POSTGRES_MAX_IDLE_CONNS"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := map[string]string{
				"ESHU_POSTGRES_DSN":          "postgres://user:secret@writer/db",
				"ESHU_POSTGRES_READ_DSN":     "postgres://user:secret@reader/db?sslmode=disable",
				"ESHU_POSTGRES_READ_MEMBERS": members,
			}
			for key, value := range tc.env {
				env[key] = value
			}
			cfg, err := LoadConfig(func(key string) string { return env[key] })
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) || strings.Contains(err.Error(), "secret") {
					t.Fatalf("LoadConfig error = %v, want %s without credentials", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if cfg.ReadMaxIdleConns != tc.readIdle || cfg.WriterMaxIdleConns+cfg.ReadMaxIdleConns != tc.totalIdle || cfg.ReadMaxOpenConns+cfg.WriterMaxOpenConns != 30 {
				t.Fatalf("fleet pool split = read idle %d, writer idle %d, read open %d, writer open %d; want read idle %d, total idle %d, total open 30", cfg.ReadMaxIdleConns, cfg.WriterMaxIdleConns, cfg.ReadMaxOpenConns, cfg.WriterMaxOpenConns, tc.readIdle, tc.totalIdle)
			}
		})
	}
}

func TestLoadConfigRejectsInvalidPoolsWithoutSecrets(t *testing.T) {
	for _, tc := range []map[string]string{
		{"ESHU_POSTGRES_MAX_OPEN_CONNS": "1"},
		{"ESHU_POSTGRES_READ_MAX_OPEN_CONNS": "30"},
		{"ESHU_POSTGRES_READ_MAX_OPEN_CONNS": "wrong"},
		{"ESHU_POSTGRES_READ_MAX_IDLE_CONNS": "11"},
		{"ESHU_POSTGRES_READ_MAX_IDLE_CONNS": "-1"},
	} {
		t.Run(strings.Join([]string{tc["ESHU_POSTGRES_MAX_OPEN_CONNS"], tc["ESHU_POSTGRES_READ_MAX_OPEN_CONNS"], tc["ESHU_POSTGRES_READ_MAX_IDLE_CONNS"]}, "/"), func(t *testing.T) {
			tc["ESHU_POSTGRES_DSN"] = "postgres://user:secret@writer/db"
			_, err := LoadConfig(func(key string) string { return tc[key] })
			if err == nil {
				t.Fatal("expected error")
			}
			if strings.Contains(err.Error(), "secret") {
				t.Fatalf("secret in error: %v", err)
			}
		})
	}
}

func TestLoadConfigAcceptsNativeCandidateHostsWithinOneBudget(t *testing.T) {
	cfg, err := LoadConfig(func(key string) string {
		switch key {
		case "ESHU_POSTGRES_DSN":
			return "host=writer-a,writer-b port=5432,5432 user=proof dbname=eshu sslmode=disable"
		case "ESHU_POSTGRES_READ_DSN":
			return "host=reader-a,reader-b port=5432,5432 user=proof dbname=eshu sslmode=disable"
		default:
			return ""
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.WriterMaxOpenConns+cfg.ReadMaxOpenConns != 30 || cfg.WriterMaxIdleConns+cfg.ReadMaxIdleConns != 10 {
		t.Fatalf("candidate pool budget=%+v", cfg)
	}
}

func TestLoadConfigRejectsInvalidExpectedSystemIDBeforeDial(t *testing.T) {
	_, err := LoadConfig(func(key string) string {
		switch key {
		case "ESHU_POSTGRES_DSN":
			return "postgres://user:secret@writer/db"
		case "ESHU_POSTGRES_EXPECTED_SYSTEM_ID":
			return "not-a-system-id"
		default:
			return ""
		}
	})
	if err == nil || !strings.Contains(err.Error(), "ESHU_POSTGRES_EXPECTED_SYSTEM_ID") || strings.Contains(err.Error(), "secret") {
		t.Fatalf("expected system ID validation=%v", err)
	}
}

func TestLoadConfigLSNFencedTimeoutsAndBounds(t *testing.T) {
	t.Parallel()
	base := map[string]string{
		"ESHU_POSTGRES_DSN":           "postgres://writer/db",
		"ESHU_POSTGRES_READ_DSN":      "postgres://reader/db",
		"ESHU_POSTGRES_READ_TOPOLOGY": "standby",
		"ESHU_POSTGRES_READ_ROUTING":  "lsn-fenced",
	}
	cfg, err := LoadConfig(func(k string) string { return base[k] })
	if err != nil {
		t.Fatalf("LoadConfig default lsn-fenced: %v", err)
	}
	if cfg.ReadRouting != ReadRoutingLSNFenced {
		t.Fatalf("ReadRouting = %q, want %q", cfg.ReadRouting, ReadRoutingLSNFenced)
	}
	if cfg.StandbyStatementTimeout != DefaultStandbyStatementTimeout {
		t.Fatalf("StandbyStatementTimeout = %s, want %s", cfg.StandbyStatementTimeout, DefaultStandbyStatementTimeout)
	}
	if cfg.LSNWaitTimeout != DefaultReadLSNWaitTimeout {
		t.Fatalf("LSNWaitTimeout = %s, want %s", cfg.LSNWaitTimeout, DefaultReadLSNWaitTimeout)
	}

	for _, tc := range []struct {
		name    string
		key     string
		val     string
		wantErr bool
	}{
		{"valid stmt timeout", "ESHU_POSTGRES_READ_STANDBY_STATEMENT_TIMEOUT", "5s", false},
		{"max stmt timeout", "ESHU_POSTGRES_READ_STANDBY_STATEMENT_TIMEOUT", "15s", false},
		{"over cap stmt timeout", "ESHU_POSTGRES_READ_STANDBY_STATEMENT_TIMEOUT", "16s", true},
		{"zero stmt timeout", "ESHU_POSTGRES_READ_STANDBY_STATEMENT_TIMEOUT", "0s", true},
		{"invalid stmt timeout", "ESHU_POSTGRES_READ_STANDBY_STATEMENT_TIMEOUT", "nope", true},
		{"valid wait timeout", "ESHU_POSTGRES_READ_LSN_WAIT_TIMEOUT", "100ms", false},
		{"max wait timeout", "ESHU_POSTGRES_READ_LSN_WAIT_TIMEOUT", "500ms", false},
		{"over cap wait timeout", "ESHU_POSTGRES_READ_LSN_WAIT_TIMEOUT", "501ms", true},
		{"zero wait timeout", "ESHU_POSTGRES_READ_LSN_WAIT_TIMEOUT", "0ms", true},
		{"invalid wait timeout", "ESHU_POSTGRES_READ_LSN_WAIT_TIMEOUT", "bad", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			env := map[string]string{}
			for k, v := range base {
				env[k] = v
			}
			env[tc.key] = tc.val
			_, err := LoadConfig(func(k string) string { return env[k] })
			if tc.wantErr && err == nil {
				t.Fatalf("%s=%q accepted, want error", tc.key, tc.val)
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("%s=%q rejected: %v", tc.key, tc.val, err)
			}
		})
	}
}
