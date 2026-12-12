// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package deadclient

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// EnvTimeout names the variable that sets the bound. Unset means
// DefaultTimeout; 0 disables it.
const EnvTimeout = "ESHU_POSTGRES_DEAD_CLIENT_TIMEOUT"

const (
	// DefaultTimeout is how long the server waits for a silent client before it
	// ends the session, when EnvTimeout is unset.
	DefaultTimeout = time.Minute
	// MinTimeout is the smallest enabled bound: one second per probe interval
	// and at least three idle seconds.
	MinTimeout = 6 * time.Second
	// MaxTimeout keeps the derived values inside the server's GUC ranges.
	MaxTimeout = time.Hour
)

// probeCount is the number of unanswered keepalive probes that end a session.
const probeCount = 3

// ErrInvalidTimeout reports a value of EnvTimeout that Load rejects.
var ErrInvalidTimeout = errors.New("invalid " + EnvTimeout)

// parameterNames lists the server settings a Bound sends, in log order.
var parameterNames = [...]string{
	"tcp_keepalives_idle",
	"tcp_keepalives_interval",
	"tcp_keepalives_count",
	"tcp_user_timeout",
}

// Bound is how long the server keeps a session whose client stopped answering.
// The zero value is disabled: nothing is sent and the server's own TCP
// settings apply.
type Bound struct {
	// Timeout is whole seconds between MinTimeout and MaxTimeout, or zero.
	Timeout time.Duration
}

// Load reads EnvTimeout. An invalid value returns an error that matches
// ErrInvalidTimeout.
func Load(getenv func(string) string) (Bound, error) {
	raw := strings.TrimSpace(getenv(EnvTimeout))
	if raw == "" {
		return Bound{Timeout: DefaultTimeout}, nil
	}
	timeout, err := time.ParseDuration(raw)
	if err != nil {
		return Bound{}, fmt.Errorf("parse duration %q: %w: %w", raw, ErrInvalidTimeout, err)
	}
	if timeout != 0 && (timeout < MinTimeout || timeout > MaxTimeout || timeout%time.Second != 0) {
		return Bound{}, fmt.Errorf("%q must be 0 or whole seconds from %s to %s: %w", raw, MinTimeout, MaxTimeout, ErrInvalidTimeout)
	}
	return Bound{Timeout: timeout}, nil
}

// values returns the settings for an enabled bound, in parameterNames order.
// Idle plus three probe intervals equals Timeout, and tcp_user_timeout (in
// milliseconds) is the same total for data the client never acknowledged.
func (b Bound) values() [len(parameterNames)]string {
	total := int64(b.Timeout / time.Second)
	interval := max(total/(2*probeCount), 1)
	idle := total - probeCount*interval
	return [...]string{
		strconv.FormatInt(idle, 10),
		strconv.FormatInt(interval, 10),
		strconv.Itoa(probeCount),
		strconv.FormatInt(b.Timeout.Milliseconds(), 10),
	}
}

// Apply adds the bound to cfg's startup parameters, so every connection opened
// from cfg starts with it and no extra round trip is made. A parameter the DSN
// already sets, by name or inside options, is left alone. It returns what the
// connections will send, for Session.Log.
func (b Bound) Apply(cfg *pgconn.Config) Session {
	session := Session{bound: b}
	if b.Timeout == 0 {
		return session
	}
	if cfg.RuntimeParams == nil {
		cfg.RuntimeParams = map[string]string{}
	}
	values := b.values()
	for i, name := range parameterNames {
		if set, ok := cfg.RuntimeParams[name]; ok {
			session.values[i] = set
			continue
		}
		if strings.Contains(cfg.RuntimeParams["options"], name) {
			session.values[i] = "from DSN options"
			continue
		}
		cfg.RuntimeParams[name] = values[i]
		session.values[i] = values[i]
	}
	return session
}

// Session records the settings Apply left on a connection config.
type Session struct {
	bound  Bound
	values [len(parameterNames)]string
}

// Log writes one postgres.session.dead_client_bound record naming the bound and
// the value of each setting. A disabled bound logs a zero timeout and no
// settings. A nil logger uses slog.Default.
func (s Session) Log(ctx context.Context, logger *slog.Logger) {
	if logger == nil {
		logger = slog.Default()
	}
	attrs := []any{slog.Float64("dead_client_timeout_seconds", s.bound.Timeout.Seconds())}
	for i, name := range parameterNames {
		if s.values[i] != "" {
			attrs = append(attrs, slog.String(name, s.values[i]))
		}
	}
	logger.LogAttrs(ctx, slog.LevelInfo, "postgres dead-client bound",
		telemetry.EventAttr(telemetry.EventPostgresDeadClientBound),
		slog.Group("postgres_session", attrs...))
}
