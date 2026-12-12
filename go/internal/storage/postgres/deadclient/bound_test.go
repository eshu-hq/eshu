// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package deadclient_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/deadclient"
)

func envOf(value string) func(string) string {
	return func(key string) string {
		if key == deadclient.EnvTimeout {
			return value
		}
		return ""
	}
}

func TestLoad(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		value string
		want  time.Duration
		bad   bool
	}{
		{value: "", want: time.Minute},
		{value: "  ", want: time.Minute},
		{value: "0", want: 0},
		{value: "0s", want: 0},
		{value: "6s", want: 6 * time.Second},
		{value: "5m", want: 5 * time.Minute},
		{value: "1h", want: time.Hour},
		{value: "5s", bad: true},
		{value: "61m", bad: true},
		{value: "-1m", bad: true},
		{value: "6500ms", bad: true},
		{value: "soon", bad: true},
		{value: "60", bad: true},
	} {
		got, err := deadclient.Load(envOf(tc.value))
		if tc.bad {
			if !errors.Is(err, deadclient.ErrInvalidTimeout) {
				t.Errorf("Load(%q) error = %v, want ErrInvalidTimeout", tc.value, err)
			}
			continue
		}
		if err != nil || got.Timeout != tc.want {
			t.Errorf("Load(%q) = %v, %v, want %v", tc.value, got.Timeout, err, tc.want)
		}
	}
}

// The probes must add up to the configured timeout: idle + 3*interval, with
// tcp_user_timeout set to the same total for unacknowledged data.
func TestApplySetsStartupParameters(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		timeout                              time.Duration
		idle, interval, count, userTimeoutMS string
	}{
		{time.Minute, "30", "10", "3", "60000"},
		{6 * time.Second, "3", "1", "3", "6000"},
		{100 * time.Second, "52", "16", "3", "100000"},
		{time.Hour, "1800", "600", "3", "3600000"},
	} {
		cfg := parse(t, "postgres://u@localhost/db")
		deadclient.Bound{Timeout: tc.timeout}.Apply(&cfg.Config)
		want := map[string]string{
			"tcp_keepalives_idle":     tc.idle,
			"tcp_keepalives_interval": tc.interval,
			"tcp_keepalives_count":    tc.count,
			"tcp_user_timeout":        tc.userTimeoutMS,
		}
		if !maps.Equal(cfg.RuntimeParams, want) {
			t.Errorf("Apply(%s) RuntimeParams = %v, want %v", tc.timeout, cfg.RuntimeParams, want)
		}
	}
}

func TestApplyDisabledSendsNothing(t *testing.T) {
	t.Parallel()
	cfg := parse(t, "postgres://u@localhost/db")
	deadclient.Bound{}.Apply(&cfg.Config)
	if len(cfg.RuntimeParams) != 0 {
		t.Fatalf("disabled RuntimeParams = %v, want none", cfg.RuntimeParams)
	}
}

// A value the operator put in the DSN wins, whether as a parameter of its own
// or inside options.
func TestApplyKeepsDSNValues(t *testing.T) {
	t.Parallel()
	cfg := parse(t, "postgres://u@localhost/db?tcp_user_timeout=0&options=-c%20tcp_keepalives_idle%3D99")
	deadclient.Bound{Timeout: time.Minute}.Apply(&cfg.Config)
	if got := cfg.RuntimeParams["tcp_user_timeout"]; got != "0" {
		t.Errorf("tcp_user_timeout = %q, want the DSN value 0", got)
	}
	if got, ok := cfg.RuntimeParams["tcp_keepalives_idle"]; ok {
		t.Errorf("tcp_keepalives_idle = %q, want unset so options applies", got)
	}
	if got := cfg.RuntimeParams["tcp_keepalives_interval"]; got != "10" {
		t.Errorf("tcp_keepalives_interval = %q, want 10", got)
	}
}

// PostgreSQL setting names are case-insensitive, and inside options a dash
// stands for an underscore, so a DSN value wins however it is spelled.
func TestApplyKeepsDSNValuesInAnySpelling(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, query, setting string
	}{
		{"upper-case parameter", "TCP_USER_TIMEOUT=0", "tcp_user_timeout"},
		{"mixed-case parameter", "Tcp_Keepalives_Count=9", "tcp_keepalives_count"},
		{"upper-case options", "options=-c%20TCP_KEEPALIVES_IDLE%3D99", "tcp_keepalives_idle"},
		{"dashed long option", "options=--tcp-keepalives-interval%3D99", "tcp_keepalives_interval"},
	} {
		cfg := parse(t, "postgres://u@localhost/db?"+tc.query)
		deadclient.Bound{Timeout: time.Minute}.Apply(&cfg.Config)
		if got, ok := cfg.RuntimeParams[tc.setting]; ok {
			t.Errorf("%s: added %s = %q over the DSN value", tc.name, tc.setting, got)
		}
		added := 0
		for name := range cfg.RuntimeParams {
			if strings.HasPrefix(name, "tcp_") {
				added++
			}
		}
		if added != 3 {
			t.Errorf("%s: added %d other settings, want 3 (%v)", tc.name, added, cfg.RuntimeParams)
		}
	}
}

func TestValidate(t *testing.T) {
	t.Parallel()
	for _, timeout := range []time.Duration{0, deadclient.MinTimeout, time.Minute, deadclient.MaxTimeout} {
		if err := (deadclient.Bound{Timeout: timeout}).Validate(); err != nil {
			t.Errorf("Validate(%s) = %v, want nil", timeout, err)
		}
	}
	for _, timeout := range []time.Duration{-time.Minute, 3 * time.Second, 6500 * time.Millisecond, 2 * time.Hour} {
		if err := (deadclient.Bound{Timeout: timeout}).Validate(); !errors.Is(err, deadclient.ErrInvalidTimeout) {
			t.Errorf("Validate(%s) = %v, want ErrInvalidTimeout", timeout, err)
		}
	}
}

// A bound built in code that Load would reject must not reach the server: a
// zero idle means the operating system default and a negative one is refused.
// The log record says why nothing was sent.
func TestApplyInvalidBoundSendsNothingAndSaysSo(t *testing.T) {
	t.Parallel()
	for _, timeout := range []time.Duration{-time.Minute, 3 * time.Second} {
		var buf bytes.Buffer
		cfg := parse(t, "postgres://u@localhost/db")
		deadclient.Bound{Timeout: timeout}.Apply(&cfg.Config).
			Log(context.Background(), slog.New(slog.NewJSONHandler(&buf, nil)))
		if len(cfg.RuntimeParams) != 0 {
			t.Errorf("Apply(%s) RuntimeParams = %v, want none", timeout, cfg.RuntimeParams)
		}
		var record map[string]any
		if err := json.Unmarshal(buf.Bytes(), &record); err != nil {
			t.Fatalf("decode log record %q: %v", buf.String(), err)
		}
		if got := record["level"]; got != "WARN" {
			t.Errorf("Apply(%s) log level = %v, want WARN", timeout, got)
		}
		if got, _ := record["error"].(string); !strings.Contains(got, deadclient.EnvTimeout) {
			t.Errorf("Apply(%s) log error = %q, want the invalid-timeout error", timeout, got)
		}
	}
}

func TestSessionLogReportsValuesInForce(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	cfg := parse(t, "postgres://u@localhost/db?tcp_user_timeout=0")
	deadclient.Bound{Timeout: time.Minute}.Apply(&cfg.Config).
		Log(context.Background(), slog.New(slog.NewJSONHandler(&buf, nil)))
	var record map[string]any
	if err := json.Unmarshal(buf.Bytes(), &record); err != nil {
		t.Fatalf("decode log record %q: %v", buf.String(), err)
	}
	if got := record["event_name"]; got != "postgres.session.dead_client_bound" {
		t.Errorf("event_name = %v", got)
	}
	group, _ := record["postgres_session"].(map[string]any)
	want := map[string]any{
		"dead_client_timeout_seconds": float64(60),
		"tcp_keepalives_idle":         "30",
		"tcp_keepalives_interval":     "10",
		"tcp_keepalives_count":        "3",
		"tcp_user_timeout":            "0",
	}
	if !maps.Equal(group, want) {
		t.Errorf("postgres_session = %v, want %v", group, want)
	}

	// Options-sourced settings log their actual parsed value (last wins), and
	// when every setting comes from options, dead_client_timeout_seconds tracks
	// the effective options tcp_user_timeout.
	buf.Reset()
	optCfg := parse(t, "postgres://u@localhost/db?options=-c%20tcp_keepalives_idle%3D99%20-c%20tcp_user_timeout%3D1000%20-c%20tcp_user_timeout%3D5000")
	deadclient.Bound{Timeout: time.Minute}.Apply(&optCfg.Config).
		Log(context.Background(), slog.New(slog.NewJSONHandler(&buf, nil)))
	record = nil
	if err := json.Unmarshal(buf.Bytes(), &record); err != nil {
		t.Fatalf("decode options log record %q: %v", buf.String(), err)
	}
	group, _ = record["postgres_session"].(map[string]any)
	wantOpt := map[string]any{
		"dead_client_timeout_seconds": float64(60),
		"tcp_keepalives_idle":         "99",
		"tcp_keepalives_interval":     "10",
		"tcp_keepalives_count":        "3",
		"tcp_user_timeout":            "5000",
	}
	if !maps.Equal(group, wantOpt) {
		t.Errorf("options postgres_session = %v, want %v", group, wantOpt)
	}

	buf.Reset()
	allOptCfg := parse(t, "postgres://u@localhost/db?options=-c%20tcp_keepalives_idle%3D40%20-c%20tcp_keepalives_interval%3D5%20-c%20tcp_keepalives_count%3D4%20-c%20tcp_user_timeout%3D5000")
	deadclient.Bound{Timeout: time.Minute}.Apply(&allOptCfg.Config).
		Log(context.Background(), slog.New(slog.NewJSONHandler(&buf, nil)))
	record = nil
	if err := json.Unmarshal(buf.Bytes(), &record); err != nil {
		t.Fatalf("decode all-options log record %q: %v", buf.String(), err)
	}
	group, _ = record["postgres_session"].(map[string]any)
	wantAllOpt := map[string]any{
		"dead_client_timeout_seconds": float64(5),
		"tcp_keepalives_idle":         "40",
		"tcp_keepalives_interval":     "5",
		"tcp_keepalives_count":        "4",
		"tcp_user_timeout":            "5000",
	}
	if !maps.Equal(group, wantAllOpt) {
		t.Errorf("all-options postgres_session = %v, want %v", group, wantAllOpt)
	}
}

func TestApplyOptionsIgnoresSubstringsAndMatchesExactSetting(t *testing.T) {
	t.Parallel()
	for _, query := range []string{
		"options=",
		"options=-c",
		"options=--",
		"options=-c%20my_tcp_user_timeout%3D9",
		"options=-c%20my.tcp_user_timeout%3D9",
		"options=-c%20application_name%3Dtcp_user_timeout-x",
		"options=-c%20application_name%3Da%5C%20-c%5C%20tcp_user_timeout%3D5000",
		"options=--foo_c%20tcp_user_timeout%3D5000",
		"options=foo_c%20tcp_user_timeout%3D5000",
		"options=-x%20tcp_user_timeout%3D5000",
		"options=-xtcp_user_timeout%3D5000",
		// PostgreSQL pg_split_opts does not strip quotes, so quoted keys are
		// not valid setting names.
		"options=-c%20%22tcp_user_timeout%3D5000%22",
	} {
		cfg := parse(t, "postgres://u@localhost/db?"+query)
		deadclient.Bound{Timeout: time.Minute}.Apply(&cfg.Config)
		if got := cfg.RuntimeParams["tcp_user_timeout"]; got != "60000" {
			t.Errorf("%s: tcp_user_timeout = %q, want 60000 (unrelated option must not suppress bound)", query, got)
		}
	}
	// Compact -c<name>=<val>, combined short flag -Fc, backslash escapes, and
	// all PostgreSQL ASCII whitespace separators must be recognized as explicit
	// DSN overrides.
	for _, query := range []string{
		"options=-ctcp_user_timeout%3D5000",
		"options=-Fc%20tcp_user_timeout%3D5000",
		"options=%20-c%20tcp_user_timeout%3D5000",
		"options=-c%20%20tcp_user_timeout%3D5000",
		"options=-%5Cc%20tcp_user_timeout%3D5000",
		"options=%5C%20%20-c%20tcp_user_timeout%3D5000",
		"options=-c%20tcp_user_timeout%3D500%5C0",
		"options=-c%09tcp_user_timeout%3D5000",
		"options=-c%0Atcp_user_timeout%3D5000",
		"options=-c%0Btcp_user_timeout%3D5000",
		"options=-c%0Ctcp_user_timeout%3D5000",
		"options=-c%0Dtcp_user_timeout%3D5000",
	} {
		cfg := parse(t, "postgres://u@localhost/db?"+query)
		deadclient.Bound{Timeout: time.Minute}.Apply(&cfg.Config)
		if got, ok := cfg.RuntimeParams["tcp_user_timeout"]; ok {
			t.Errorf("%s: unexpectedly overwrote with %q", query, got)
		}
	}
}

func TestNilSafeAndDoubleApplyConsistency(t *testing.T) {
	t.Parallel()
	got, err := deadclient.Load(nil)
	if err != nil || got.Timeout != deadclient.DefaultTimeout {
		t.Fatalf("Load(nil) = %v, %v, want default %v", got.Timeout, err, deadclient.DefaultTimeout)
	}
	_ = deadclient.Bound{Timeout: time.Minute}.Apply(nil)

	cfg := parse(t, "postgres://u@localhost/db")
	deadclient.Bound{Timeout: time.Minute}.Apply(&cfg.Config)
	var buf bytes.Buffer
	deadclient.Bound{Timeout: 2 * time.Minute}.Apply(&cfg.Config).
		Log(context.Background(), slog.New(slog.NewJSONHandler(&buf, nil)))
	var record map[string]any
	if err := json.Unmarshal(buf.Bytes(), &record); err != nil {
		t.Fatalf("decode log record %q: %v", buf.String(), err)
	}
	group, _ := record["postgres_session"].(map[string]any)
	if got := group["dead_client_timeout_seconds"]; got != float64(60) {
		t.Errorf("second Apply logged dead_client_timeout_seconds = %v, want 60 (matching kept params)", got)
	}

	// When the DSN already sets all four parameters, Session.Log derives
	// dead_client_timeout_seconds from tcp_user_timeout only when it parses as
	// a non-negative integer; negative or non-numeric values keep the bound.
	for _, tc := range []struct {
		userTimeout string
		wantSeconds float64
	}{
		{"0", 0},
		{"-1", 60},
		{"invalid", 60},
	} {
		dsn := "postgres://u@localhost/db?tcp_keepalives_idle=30&tcp_keepalives_interval=10&tcp_keepalives_count=3&tcp_user_timeout=" + tc.userTimeout
		overrideCfg := parse(t, dsn)
		buf.Reset()
		deadclient.Bound{Timeout: time.Minute}.Apply(&overrideCfg.Config).
			Log(context.Background(), slog.New(slog.NewJSONHandler(&buf, nil)))
		var overrideRecord map[string]any
		if err := json.Unmarshal(buf.Bytes(), &overrideRecord); err != nil {
			t.Fatalf("tcp_user_timeout=%s: decode log record %q: %v", tc.userTimeout, buf.String(), err)
		}
		overrideGroup, _ := overrideRecord["postgres_session"].(map[string]any)
		if got := overrideGroup["dead_client_timeout_seconds"]; got != tc.wantSeconds {
			t.Errorf("tcp_user_timeout=%s: dead_client_timeout_seconds = %v, want %v", tc.userTimeout, got, tc.wantSeconds)
		}
	}
}

func parse(t *testing.T, dsn string) *pgx.ConnConfig {
	t.Helper()
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatalf("parse dsn: %v", err)
	}
	return cfg
}
