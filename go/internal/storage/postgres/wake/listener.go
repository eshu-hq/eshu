// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package wake

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

const (
	defaultReconnectInitialBackoff = 250 * time.Millisecond
	defaultReconnectMaxBackoff     = 5 * time.Second
	defaultConnectTimeout          = 10 * time.Second
	closeTimeout                   = 2 * time.Second
)

// ListenerConfig configures a dedicated unpooled pgx.Conn LISTEN/NOTIFY
// WorkWakeListener.
type ListenerConfig struct {
	// DSN is the PostgreSQL writer DSN. WorkWakeListener dials one dedicated
	// unpooled pgx.Conn and never borrows from *sql.DB.
	DSN string
	// Stage is the closed OTel label ("projector" or "reducer").
	Stage string
	// Channels are the validated (<63-byte) PostgreSQL LISTEN channels.
	Channels []string
	// ReconnectInitialBackoff is the initial delay after a connection drop.
	// Zero uses 250ms.
	ReconnectInitialBackoff time.Duration
	// ReconnectMaxBackoff caps exponential reconnect backoff. Zero uses 5s.
	ReconnectMaxBackoff time.Duration
	// ConnectTimeout bounds each dial + LISTEN setup. Zero uses 10s.
	ConnectTimeout time.Duration
	// Instruments optionally records push-wake OTel counters.
	Instruments *telemetry.Instruments
	// Logger optionally logs listener connect/drop/reconnect events.
	Logger *slog.Logger
}

// WorkWakeListener maintains one dedicated unpooled pgx.Conn executing LISTEN
// on bounded channels and coalesces incoming NOTIFY events onto a size-1
// buffered wake channel.
type WorkWakeListener struct {
	dsn            string
	stage          string
	channels       []string
	initialBackoff time.Duration
	maxBackoff     time.Duration
	connectTimeout time.Duration
	instruments    *telemetry.Instruments
	logger         *slog.Logger

	wakeCh     chan struct{}
	backendPID atomic.Uint32
}

// NewWorkWakeListener validates cfg and returns a reusable WorkWakeListener.
func NewWorkWakeListener(cfg ListenerConfig) (*WorkWakeListener, error) {
	dsn := strings.TrimSpace(cfg.DSN)
	if dsn == "" {
		return nil, errors.New("work wake listener DSN is required")
	}
	stage := strings.TrimSpace(cfg.Stage)
	if stage != StageProjector && stage != StageReducer {
		return nil, fmt.Errorf("work wake listener stage %q must be %q or %q", stage, StageProjector, StageReducer)
	}
	if len(cfg.Channels) == 0 {
		return nil, errors.New("work wake listener requires at least one channel")
	}
	channels := make([]string, 0, len(cfg.Channels))
	seen := make(map[string]struct{}, len(cfg.Channels))
	for _, ch := range cfg.Channels {
		if err := ValidateChannel(ch); err != nil {
			return nil, err
		}
		if _, dup := seen[ch]; dup {
			continue
		}
		seen[ch] = struct{}{}
		channels = append(channels, ch)
	}

	initialBackoff := cfg.ReconnectInitialBackoff
	if initialBackoff <= 0 {
		initialBackoff = defaultReconnectInitialBackoff
	}
	maxBackoff := cfg.ReconnectMaxBackoff
	if maxBackoff <= 0 {
		maxBackoff = defaultReconnectMaxBackoff
	}
	if maxBackoff < initialBackoff {
		maxBackoff = initialBackoff
	}
	connectTimeout := cfg.ConnectTimeout
	if connectTimeout <= 0 {
		connectTimeout = defaultConnectTimeout
	}

	return &WorkWakeListener{
		dsn:            dsn,
		stage:          stage,
		channels:       channels,
		initialBackoff: initialBackoff,
		maxBackoff:     maxBackoff,
		connectTimeout: connectTimeout,
		instruments:    cfg.Instruments,
		logger:         cfg.Logger,
		wakeCh:         make(chan struct{}, 1),
	}, nil
}

// NewListenerFromEnv resolves ESHU_WORK_WAKE_ENABLED and
// ESHU_WORK_WAKE_FALLBACK_POLL_INTERVAL and constructs a WorkWakeListener when
// push-wake is enabled and dsn is non-empty. An empty dsn returns (nil, 0, nil)
// so unit-test wiring without Postgres env vars stays zero-setup.
func NewListenerFromEnv(
	getenv func(string) string,
	dsn string,
	stage string,
	channels []string,
	instruments *telemetry.Instruments,
	logger *slog.Logger,
) (*WorkWakeListener, time.Duration, error) {
	enabled, err := Enabled(getenv)
	if err != nil {
		return nil, 0, err
	}
	fallback, err := LoadFallbackPollInterval(getenv)
	if err != nil {
		return nil, 0, err
	}
	if !enabled || strings.TrimSpace(dsn) == "" {
		return nil, 0, nil
	}
	listener, err := NewWorkWakeListener(ListenerConfig{
		DSN:         dsn,
		Stage:       stage,
		Channels:    channels,
		Instruments: instruments,
		Logger:      logger,
	})
	if err != nil {
		return nil, 0, err
	}
	return listener, fallback, nil
}

// Wake returns the coalescing (size-1 buffered) push-wake channel.
func (l *WorkWakeListener) Wake() <-chan struct{} {
	return l.wakeCh
}

// Signal delivers a non-blocking wake token, coalescing bursts cleanly.
func (l *WorkWakeListener) Signal() {
	select {
	case l.wakeCh <- struct{}{}:
	default:
	}
}

// BackendPID returns the current PostgreSQL backend PID of the dedicated
// LISTEN connection, or 0 while disconnected.
func (l *WorkWakeListener) BackendPID() uint32 {
	return l.backendPID.Load()
}

// Run dials one dedicated unpooled pgx.Conn, subscribes to all configured
// channels, and delivers coalesced wake signals until ctx is canceled. On
// connection drop it reconnects with bounded backoff and emits an immediate
// wake upon re-establishing LISTEN so no work is stranded.
func (l *WorkWakeListener) Run(ctx context.Context) error {
	backoff := l.initialBackoff
	connectedOnce := false

	for {
		if ctx.Err() != nil {
			return nil
		}

		conn, err := l.connectAndListen(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			if l.logger != nil {
				l.logger.WarnContext(ctx, "work wake listener connect failed; backing off",
					slog.String("stage", l.stage),
					slog.Duration("backoff", backoff),
					slog.String("error", err.Error()),
				)
			}
			if !sleepBackoff(ctx, backoff) {
				return nil
			}
			backoff = nextBackoff(backoff, l.maxBackoff)
			continue
		}

		backoff = l.initialBackoff

		if connectedOnce {
			l.recordReconnect(ctx)
			l.backendPID.Store(conn.PgConn().PID())
			l.Signal()
			if l.logger != nil {
				l.logger.InfoContext(ctx, "work wake listener reconnected",
					slog.String("stage", l.stage),
					slog.Uint64("backend_pid", uint64(conn.PgConn().PID())),
				)
			}
		} else {
			connectedOnce = true
			l.seedZeroBaseline(ctx)
			l.backendPID.Store(conn.PgConn().PID())
		}

		waitErr := l.waitLoop(ctx, conn)
		l.backendPID.Store(0)
		closeConn(conn)

		if ctx.Err() != nil {
			return nil
		}
		if l.logger != nil {
			l.logger.WarnContext(ctx, "work wake listener connection dropped; reconnecting",
				slog.String("stage", l.stage),
				slog.Duration("backoff", backoff),
				slog.String("error", waitErr.Error()),
			)
		}
		if !sleepBackoff(ctx, backoff) {
			return nil
		}
		backoff = nextBackoff(backoff, l.maxBackoff)
	}
}

func (l *WorkWakeListener) connectAndListen(ctx context.Context) (*pgx.Conn, error) {
	dialCtx, cancel := context.WithTimeout(ctx, l.connectTimeout)
	defer cancel()

	cfg, err := pgx.ParseConfig(l.dsn)
	if err != nil {
		return nil, fmt.Errorf("parse work wake DSN: %w", err)
	}
	if cfg.RuntimeParams == nil {
		cfg.RuntimeParams = make(map[string]string)
	}
	if _, set := cfg.RuntimeParams["application_name"]; !set {
		cfg.RuntimeParams["application_name"] = "eshu-work-wake-" + l.stage
	}

	conn, err := pgx.ConnectConfig(dialCtx, cfg)
	if err != nil {
		return nil, fmt.Errorf("connect work wake listener: %w", err)
	}

	for _, ch := range l.channels {
		if _, err := conn.Exec(dialCtx, "LISTEN "+pgx.Identifier{ch}.Sanitize()); err != nil {
			closeConn(conn)
			return nil, fmt.Errorf("listen on %s: %w", ch, err)
		}
	}
	return conn, nil
}

func (l *WorkWakeListener) waitLoop(ctx context.Context, conn *pgx.Conn) error {
	for {
		if _, err := conn.WaitForNotification(ctx); err != nil {
			return err
		}
		l.recordNotification(ctx)
		l.Signal()
	}
}

// seedZeroBaseline exports a 0 for the reconnect and notification counters on
// the initial successful LISTEN, so a healthy connected listener reports
// immediately while absent still means disabled or never-connected (the
// zero-baseline convention from metrics_gather.go:89-92).
func (l *WorkWakeListener) seedZeroBaseline(ctx context.Context) {
	if l.instruments != nil && l.instruments.WorkWakeReconnects != nil {
		l.instruments.WorkWakeReconnects.Add(ctx, 0, metric.WithAttributes(
			attribute.String("stage", l.stage),
		))
	}
	if l.instruments != nil && l.instruments.WorkWakeNotifications != nil {
		l.instruments.WorkWakeNotifications.Add(ctx, 0, metric.WithAttributes(
			attribute.String("stage", l.stage),
		))
	}
}

func (l *WorkWakeListener) recordNotification(ctx context.Context) {
	if l.instruments != nil && l.instruments.WorkWakeNotifications != nil {
		l.instruments.WorkWakeNotifications.Add(ctx, 1, metric.WithAttributes(
			attribute.String("stage", l.stage),
		))
	}
}

func (l *WorkWakeListener) recordReconnect(ctx context.Context) {
	if l.instruments != nil && l.instruments.WorkWakeReconnects != nil {
		l.instruments.WorkWakeReconnects.Add(ctx, 1, metric.WithAttributes(
			attribute.String("stage", l.stage),
		))
	}
}

func closeConn(conn *pgx.Conn) {
	if conn == nil {
		return
	}
	closeCtx, cancel := context.WithTimeout(context.Background(), closeTimeout)
	defer cancel()
	_ = conn.Close(closeCtx)
}

func sleepBackoff(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func nextBackoff(current, max time.Duration) time.Duration {
	next := current * 2
	if next > max || next <= 0 {
		return max
	}
	return next
}
