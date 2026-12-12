// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"errors"
	"net"
	"os"
	goruntime "runtime"
	"strconv"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/eshu-hq/eshu/go/internal/runtime"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/deadclient"
)

const (
	// clientLossProofBound is the shortest bound the runtime accepts.
	clientLossProofBound = deadclient.MinTimeout
	// clientLossProofSlack covers server scheduling and polling on a loaded host.
	clientLossProofSlack = 6 * time.Second
	clientLossLockClass  = 12610
)

// TestDeadClientBoundReleasesPartialPipelineLockAgainstPostgres reproduces
// #12610: a client sends BEGIN and an advisory lock in a pipeline, no Sync, and
// then stops answering without a reset. idle_in_transaction_session_timeout is
// set to 2s inside the transaction and never fires, because no ReadyForQuery
// was sent. With the dead-client bound the server ends the session and releases
// the lock; without it the lock is still held after the same wait.
//
// The client must reach the server without a proxy, or the proxy would keep
// answering the server's probes. The test therefore dials the address the
// server reports for itself, which on Linux reaches a bridge-networked
// container directly, and fails if something still sits in between.
func TestDeadClientBoundReleasesPartialPipelineLockAgainstPostgres(t *testing.T) {
	dsn := os.Getenv("ESHU_PROJECTOR_CLAIM_DEADLOCK_PROOF_DSN")
	if dsn == "" {
		t.Skip("set ESHU_PROJECTOR_CLAIM_DEADLOCK_PROOF_DSN to run the dead-client lock release proof")
	}
	if goruntime.GOOS != "linux" {
		t.Skip("the proof drops inbound packets with a Linux socket option")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	t.Cleanup(cancel)
	admin, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open admin pool: %v", err)
	}
	t.Cleanup(func() { _ = admin.Close() })

	t.Run("bound releases the lock", func(t *testing.T) {
		t.Parallel()
		abandoned := abandonedSessions(ctx, t, admin)
		pid := startPartialPipeline(ctx, t, admin, dsn, deadclient.Bound{Timeout: clientLossProofBound}, 1)
		start := time.Now()
		limit := start.Add(clientLossProofBound + clientLossProofSlack)
		for {
			locks, sessions := sessionHoldings(ctx, t, admin, pid)
			if locks == 0 && sessions == 0 {
				break
			}
			if time.Now().After(limit) {
				t.Fatalf("after %s the dead client's session still holds %d advisory locks (%d sessions)", time.Since(start), locks, sessions)
			}
			time.Sleep(100 * time.Millisecond)
		}
		t.Logf("lock released %s after the client went silent, bound %s", time.Since(start), clientLossProofBound)
		// The operator signal: PostgreSQL 14 and later count the session as
		// abandoned.
		for deadline := time.Now().Add(clientLossProofSlack); abandonedSessions(ctx, t, admin) <= abandoned; {
			if time.Now().After(deadline) {
				t.Fatalf("pg_stat_database.sessions_abandoned stayed at %d", abandoned)
			}
			time.Sleep(100 * time.Millisecond)
		}
	})

	t.Run("without the bound the lock stays held", func(t *testing.T) {
		t.Parallel()
		pid := startPartialPipeline(ctx, t, admin, dsn, deadclient.Bound{}, 2)
		time.Sleep(clientLossProofBound + clientLossProofSlack/2)
		if locks, sessions := sessionHoldings(ctx, t, admin, pid); locks != 1 || sessions != 1 {
			t.Fatalf("control: advisory locks = %d, sessions = %d, want 1 and 1; the server ends dead sessions by itself, so the bounded case proves nothing", locks, sessions)
		}
	})

	t.Run("service pool carries the bound", func(t *testing.T) {
		t.Parallel()
		env := map[string]string{
			"ESHU_POSTGRES_DSN":   dsn,
			deadclient.EnvTimeout: clientLossProofBound.String(),
		}
		pool, err := runtime.OpenPostgres(ctx, func(key string) string { return env[key] })
		if err != nil {
			t.Fatalf("open service pool: %v", err)
		}
		t.Cleanup(func() { _ = pool.Close() })
		for name, want := range map[string]string{
			"tcp_keepalives_idle":     "3",
			"tcp_keepalives_interval": "1",
			"tcp_keepalives_count":    "3",
			"tcp_user_timeout":        "6000",
		} {
			var got string
			if err := pool.QueryRowContext(ctx, "SELECT setting FROM pg_settings WHERE name = $1", name).Scan(&got); err != nil {
				t.Fatalf("read %s: %v", name, err)
			}
			if got != want {
				t.Errorf("server reports %s = %q, want %q", name, got, want)
			}
		}
	})
}

// retargetServer points config at host and port. Fallbacks that share the
// primary's address are pgx's sslmode retry and move with it; fallbacks to
// other hosts are dropped because the proof drives one server.
func retargetServer(config *pgconn.Config, host string, port uint16) {
	var retries []*pgconn.FallbackConfig
	for _, fallback := range config.Fallbacks {
		if fallback.Host == config.Host && fallback.Port == config.Port {
			fallback.Host, fallback.Port = host, port
			retries = append(retries, fallback)
		}
	}
	config.Host, config.Port, config.Fallbacks = host, port, retries
}

// startPartialPipeline opens a direct session with bound, runs BEGIN and an
// advisory lock in a pipeline without Sync, waits until the server holds the
// lock while reading from the client, and then stops the client receiving. It
// returns the backend's process ID.
func startPartialPipeline(ctx context.Context, t *testing.T, admin *sql.DB, dsn string, bound deadclient.Bound, key int) uint32 {
	t.Helper()
	var host sql.NullString
	var port sql.NullInt64
	if err := admin.QueryRowContext(ctx, "SELECT host(inet_server_addr()), inet_server_port()").Scan(&host, &port); err != nil {
		t.Fatalf("read server address: %v", err)
	}
	if !host.Valid || !port.Valid {
		t.Fatal("the proof DSN must use TCP: keepalives have no effect on a Unix-domain socket")
	}
	config, err := pgconn.ParseConfig(dsn)
	if err != nil {
		t.Fatalf("parse dsn: %v", err)
	}
	retargetServer(config, host.String, uint16(port.Int64)) // #nosec G115 -- a server port
	bound.Apply(config)
	// No client keepalive: its probes would tell the server the client lives.
	dialer := &net.Dialer{KeepAlive: -1, Timeout: 10 * time.Second}
	var socket net.Conn
	config.DialFunc = func(ctx context.Context, network, address string) (net.Conn, error) {
		conn, err := dialer.DialContext(ctx, network, address)
		socket = conn
		return conn, err
	}
	conn, err := pgconn.ConnectConfig(ctx, config)
	if err != nil {
		t.Fatalf("dial the server directly at %s:%d: %v", host.String, port.Int64, err)
	}
	pid := conn.PID()
	t.Cleanup(func() {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_, terminateErr := admin.ExecContext(cleanupCtx, "SELECT pg_terminate_backend($1)", pid)
		if err := errors.Join(terminateErr, socket.Close()); err != nil && !errors.Is(err, net.ErrClosed) {
			t.Logf("cleanup of backend %d: %v", pid, err)
		}
	})
	seen := conn.ExecParams(ctx, "SELECT inet_client_port()", nil, nil, nil, nil).Read()
	local, ok := socket.LocalAddr().(*net.TCPAddr)
	if seen.Err != nil || !ok || len(seen.Rows) != 1 || string(seen.Rows[0][0]) != strconv.Itoa(local.Port) {
		t.Fatalf("something sits between the client and the server (server sees %q, client uses %v, err %v)", seen.Rows, socket.LocalAddr(), seen.Err)
	}

	pipeline := conn.StartPipeline(ctx)
	pipeline.SendQueryParams("BEGIN ISOLATION LEVEL READ COMMITTED", nil, nil, nil, nil)
	pipeline.SendQueryParams("SELECT set_config('idle_in_transaction_session_timeout', '2s', true)", nil, nil, nil, nil)
	pipeline.SendQueryParams("SELECT pg_advisory_xact_lock("+strconv.Itoa(clientLossLockClass)+", "+strconv.Itoa(key)+")", nil, nil, nil, nil)
	if err := pipeline.Flush(); err != nil { // no Sync: the server has a partial pipeline
		t.Fatalf("flush partial pipeline: %v", err)
	}
	for deadline := time.Now().Add(clientLossProofSlack); ; {
		var waiting bool
		if err := admin.QueryRowContext(ctx, `SELECT EXISTS (
    SELECT 1 FROM pg_stat_activity a JOIN pg_locks l ON l.pid = a.pid
    WHERE a.pid = $1 AND a.state = 'active' AND a.wait_event = 'ClientRead'
      AND l.locktype = 'advisory' AND l.granted)`, pid).Scan(&waiting); err != nil {
			t.Fatalf("read session state: %v", err)
		}
		if waiting {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("backend %d never held the lock while reading from the client", pid)
		}
		time.Sleep(50 * time.Millisecond)
	}
	if err := waitSendAcked(ctx, socket); err != nil {
		t.Fatalf("wait for partial pipeline ACK before silencing client: %v", err)
	}
	if err := dropInbound(socket); err != nil {
		t.Fatalf("silence the client: %v", err)
	}
	return pid
}

// sessionHoldings returns how many advisory locks and sessions backend pid has.
func sessionHoldings(ctx context.Context, t *testing.T, admin *sql.DB, pid uint32) (locks, sessions int) {
	t.Helper()
	if err := admin.QueryRowContext(ctx, `SELECT
    (SELECT count(*) FROM pg_locks WHERE pid = $1 AND locktype = 'advisory' AND granted),
    (SELECT count(*) FROM pg_stat_activity WHERE pid = $1)`, pid).Scan(&locks, &sessions); err != nil {
		t.Fatalf("read backend %d: %v", pid, err)
	}
	return locks, sessions
}

func abandonedSessions(ctx context.Context, t *testing.T, admin *sql.DB) int64 {
	t.Helper()
	var count int64
	if err := admin.QueryRowContext(ctx, "SELECT sessions_abandoned FROM pg_stat_database WHERE datname = current_database()").Scan(&count); err != nil {
		t.Fatalf("read sessions_abandoned: %v", err)
	}
	return count
}
