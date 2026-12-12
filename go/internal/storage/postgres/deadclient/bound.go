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
	bound := Bound{Timeout: timeout}
	if err := bound.Validate(); err != nil {
		return Bound{}, err
	}
	return bound, nil
}

// Validate reports whether b is disabled or a whole number of seconds from
// MinTimeout to MaxTimeout. The error matches ErrInvalidTimeout.
func (b Bound) Validate() error {
	if b.Timeout != 0 && (b.Timeout < MinTimeout || b.Timeout > MaxTimeout || b.Timeout%time.Second != 0) {
		return fmt.Errorf("%s must be 0 or whole seconds from %s to %s: %w", b.Timeout, MinTimeout, MaxTimeout, ErrInvalidTimeout)
	}
	return nil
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
// already sets, by name or inside options and in any letter case, is left
// alone. A bound that fails Validate sends nothing. It returns what the
// connections will send, for Session.Log.
func (b Bound) Apply(cfg *pgconn.Config) Session {
	session := Session{bound: b, err: b.Validate()}
	if b.Timeout == 0 || session.err != nil {
		return session
	}
	if cfg.RuntimeParams == nil {
		cfg.RuntimeParams = map[string]string{}
	}
	// The server reads a dash in a long option (--tcp-user-timeout) as an
	// underscore.
	options := strings.ReplaceAll(strings.ToLower(cfg.RuntimeParams["options"]), "-", "_")
	values := b.values()
	for i, name := range parameterNames {
		if set, ok := dsnSetting(cfg.RuntimeParams, name); ok {
			session.values[i] = set
			continue
		}
		if strings.Contains(options, name) {
			session.values[i] = "from DSN options"
			continue
		}
		cfg.RuntimeParams[name] = values[i]
		session.values[i] = values[i]
	}
	return session
}

// dsnSetting finds name among params the way PostgreSQL matches setting names,
// ignoring letter case.
func dsnSetting(params map[string]string, name string) (string, bool) {
	for key, value := range params {
		if strings.EqualFold(key, name) {
			return value, true
		}
	}
	return "", false
}

// Session records the settings Apply left on a connection config.
type Session struct {
	bound  Bound
	values [len(parameterNames)]string
	err    error
}

// Log writes one postgres.session.dead_client_bound record naming the bound and
// the value of each setting. A disabled bound logs a zero timeout and no
// settings. A bound that failed Validate logs at warn level with the error and
// no settings. A nil logger uses slog.Default.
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
	level := slog.LevelInfo
	record := []slog.Attr{
		telemetry.EventAttr(telemetry.EventPostgresDeadClientBound),
		slog.Group("postgres_session", attrs...),
	}
	if s.err != nil {
		level = slog.LevelWarn
		record = append(record, slog.String("error", s.err.Error()))
	}
	logger.LogAttrs(ctx, level, "postgres dead-client bound", record...)
}
