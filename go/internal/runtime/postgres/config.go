// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"time"

	runtimecfg "github.com/eshu-hq/eshu/go/internal/runtime"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/deadclient"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/stdlib"
)

// ReadRouting selects the reader routing mode for one process. Off keeps every
// read on the primary writer pool; lsn-fenced admits LSN-fenced standby
// routing (#11938) for bounded heavy supply-chain reads with recovery-conflict
// (SQLSTATE 40001) and lag fallback to primary.
type ReadRouting string

// Reader routing modes. The zero value disables standby routing, matching off.
const (
	ReadRoutingOff       ReadRouting = "off"
	ReadRoutingLSNFenced ReadRouting = "lsn-fenced"
)

// ReaderMember names one directly reachable physical standby. Host is a DNS
// name, IPv4 address, or bare IPv6 literal; Port is separate. It contains no
// credentials; ReadDSN supplies the shared database, role, and TLS settings.
type ReaderMember struct {
	ID   string `json:"id"`
	Host string `json:"host"`
	Port uint16 `json:"port"`
}

// Config fixes one API or MCP process's total pool budget across writer and reader.
// Candidates must resolve to one accepted physical primary and its streaming
// standbys; routing does not imply failover or promotion safety.
type Config struct {
	WriterDSN   string
	ReadDSN     string
	ReadMembers []ReaderMember
	SamePrimary bool
	// ExplicitReaderTopology means SamePrimary came from an operator-declared
	// primary/standby route, which permits separate reader credentials on the
	// same primary. Physical connection validation still proves the route.
	ExplicitReaderTopology bool
	WriterMaxOpenConns     int
	ReadMaxOpenConns       int
	WriterMaxIdleConns     int
	ReadMaxIdleConns       int
	ConnMaxLifetime        time.Duration
	ConnMaxIdleTime        time.Duration
	PingTimeout            time.Duration
	ReplayTimeout          time.Duration
	// DeadClient bounds how long the server keeps a session of either pool
	// after its client stops answering (ESHU_POSTGRES_DEAD_CLIENT_TIMEOUT).
	DeadClient deadclient.Bound
	// ReadRouting selects the reader routing mode named by
	// ESHU_POSTGRES_READ_ROUTING. The zero value disables standby routing,
	// matching off.
	ReadRouting ReadRouting
	// StandbyStatementTimeout caps one LSN-fenced standby read statement
	// (ESHU_POSTGRES_READ_STANDBY_STATEMENT_TIMEOUT, default 15s, max 15s).
	StandbyStatementTimeout time.Duration
	// LSNWaitTimeout bounds how long ReadAtOrAfterLSN waits for standby WAL
	// replay to reach minLSN before falling back to primary
	// (ESHU_POSTGRES_READ_LSN_WAIT_TIMEOUT, default 250ms, max 500ms).
	LSNWaitTimeout   time.Duration
	ExpectedSystemID string
	// SnapshotExportBuilds declares PostgreSQL reader builds an operator has
	// qualified for shared-snapshot export below the compiled version floor
	// (#7957). Empty means deny-by-default: only a reader at or above the
	// floor may export a snapshot.
	SnapshotExportBuilds []SnapshotExportBuild
	// Logger receives the postgres.store.error record for a failed writer-pool
	// driver call. A nil Logger uses slog.Default.
	Logger *slog.Logger
	// WriterRoleAttestor and ReaderRoleAttestor validate each new physical
	// connection before it reaches a bootstrap read or a pooled query.
	// Nil preserves the legacy connection contract.
	WriterRoleAttestor     pgconn.ValidateConnectFunc
	ReaderRoleAttestor     pgconn.ValidateConnectFunc
	roleBoundaryConfigured bool
}

// LoadConfig resolves the optional reader endpoint and validates the shared
// budget before opening either pool. An omitted reader DSN uses the writer.
func LoadConfig(getenv func(string) string) (Config, error) {
	if getenv == nil {
		return Config{}, fmt.Errorf("postgres environment reader is required")
	}
	writer := strings.TrimSpace(getenv("ESHU_POSTGRES_DSN"))
	if writer == "" {
		writer = strings.TrimSpace(getenv("ESHU_CONTENT_STORE_DSN"))
	}
	if writer == "" {
		return Config{}, fmt.Errorf("set ESHU_POSTGRES_DSN or ESHU_CONTENT_STORE_DSN")
	}
	base, err := runtimecfg.LoadPostgresConfig(func(key string) string {
		switch key {
		case "ESHU_FACT_STORE_DSN", "ESHU_CONTENT_STORE_DSN":
			return ""
		case "ESHU_POSTGRES_DSN":
			return writer
		default:
			return getenv(key)
		}
	})
	if err != nil {
		return Config{}, fmt.Errorf("invalid PostgreSQL pool configuration; check ESHU_POSTGRES_MAX_OPEN_CONNS, ESHU_POSTGRES_MAX_IDLE_CONNS, ESHU_POSTGRES_CONN_MAX_LIFETIME, ESHU_POSTGRES_CONN_MAX_IDLE_TIME, ESHU_POSTGRES_PING_TIMEOUT, and ESHU_POSTGRES_DEAD_CLIENT_TIMEOUT")
	}
	if base.MaxOpenConns < 2 {
		return Config{}, fmt.Errorf("ESHU_POSTGRES_MAX_OPEN_CONNS must be at least 2 for separate reader and writer pools")
	}
	expectedSystemID := strings.TrimSpace(getenv("ESHU_POSTGRES_EXPECTED_SYSTEM_ID"))
	if err := validateExpectedSystemID(expectedSystemID); err != nil {
		return Config{}, err
	}
	read := strings.TrimSpace(getenv("ESHU_POSTGRES_READ_DSN"))
	if read == "" {
		read = writer
	}
	readTopology := strings.TrimSpace(getenv("ESHU_POSTGRES_READ_TOPOLOGY"))
	samePrimary := read == writer
	switch readTopology {
	case "":
	case "primary":
		samePrimary = true
	case "standby":
		samePrimary = false
	default:
		return Config{}, fmt.Errorf("ESHU_POSTGRES_READ_TOPOLOGY must be primary or standby")
	}
	if readTopology == "standby" && read == writer {
		return Config{}, fmt.Errorf("ESHU_POSTGRES_READ_TOPOLOGY=standby requires a distinct reader DSN")
	}
	routing, standbyStatementTimeout, lsnWaitTimeout, err := parseReadRoutingConfig(getenv)
	if err != nil {
		return Config{}, err
	}
	requiredRoleBoundary := strings.TrimSpace(getenv("ESHU_POSTGRES_ROLE_BOUNDARY_REQUIRED"))
	if requiredRoleBoundary != "" && requiredRoleBoundary != "true" {
		return Config{}, fmt.Errorf("ESHU_POSTGRES_ROLE_BOUNDARY_REQUIRED must be true or unset")
	}
	roleBoundaryConfigured := strings.TrimSpace(getenv("ESHU_POSTGRES_ROLE_CONTRACT_JSON")) != ""
	if requiredRoleBoundary == "true" && !roleBoundaryConfigured {
		return Config{}, fmt.Errorf("ESHU_POSTGRES_ROLE_CONTRACT_JSON is required by the Postgres role boundary")
	}
	if roleBoundaryConfigured && (readTopology == "" || read == writer) {
		return Config{}, fmt.Errorf("ESHU_POSTGRES_ROLE_CONTRACT_JSON requires explicit reader topology and a distinct reader DSN")
	}
	for _, endpoint := range []string{writer, read} {
		if _, err := parsePhysicalEndpoint(endpoint); err != nil {
			return Config{}, err
		}
	}
	members, err := parseReaderMembers(strings.TrimSpace(getenv("ESHU_POSTGRES_READ_MEMBERS")))
	if err != nil {
		return Config{}, err
	}
	exportBuilds, err := parseSnapshotExportBuilds(getenv(snapshotExportBuildsEnv))
	if err != nil {
		return Config{}, err
	}
	if len(members) > 0 {
		readCfg, parseErr := parsePhysicalEndpoint(read)
		if parseErr != nil || read == writer || len(readCfg.Fallbacks) > 0 {
			return Config{}, fmt.Errorf("reader members require a distinct single-host read DSN")
		}
	}
	readOpen := base.MaxOpenConns / 2
	if value := strings.TrimSpace(getenv("ESHU_POSTGRES_READ_MAX_OPEN_CONNS")); value != "" {
		readOpen, err = strconv.Atoi(value)
		if err != nil {
			return Config{}, fmt.Errorf("ESHU_POSTGRES_READ_MAX_OPEN_CONNS must be an integer")
		}
	}
	writeOpen := base.MaxOpenConns - readOpen
	if readOpen < 1 || writeOpen < 1 {
		return Config{}, fmt.Errorf("ESHU_POSTGRES_READ_MAX_OPEN_CONNS must leave at least one connection for each pool")
	}
	if len(members) > 0 && readOpen/len(members) < 4 {
		return Config{}, fmt.Errorf("ESHU_POSTGRES_READ_MAX_OPEN_CONNS must allow four connections per reader member")
	}
	minimumFleetIdle := 4 * len(members)
	if base.MaxIdleConns < minimumFleetIdle {
		return Config{}, fmt.Errorf("ESHU_POSTGRES_MAX_IDLE_CONNS must allow four idle connections per reader member")
	}
	readIdle := base.MaxIdleConns / 2
	if value := strings.TrimSpace(getenv("ESHU_POSTGRES_READ_MAX_IDLE_CONNS")); value != "" {
		readIdle, err = strconv.Atoi(value)
		if err != nil {
			return Config{}, fmt.Errorf("ESHU_POSTGRES_READ_MAX_IDLE_CONNS must be an integer")
		}
		if readIdle < 0 || readIdle > base.MaxIdleConns || readIdle > readOpen || base.MaxIdleConns-readIdle > writeOpen {
			return Config{}, fmt.Errorf("ESHU_POSTGRES_READ_MAX_IDLE_CONNS must fit both pools and the total idle budget")
		}
		if readIdle < minimumFleetIdle {
			return Config{}, fmt.Errorf("ESHU_POSTGRES_READ_MAX_IDLE_CONNS must allow four idle connections per reader member")
		}
	} else {
		if readIdle < minimumFleetIdle {
			readIdle = minimumFleetIdle
		}
		if readIdle < base.MaxIdleConns-writeOpen {
			readIdle = base.MaxIdleConns - writeOpen
		}
		if readIdle > readOpen {
			readIdle = readOpen
		}
	}
	return Config{
		WriterDSN: writer, ReadDSN: read, ReadMembers: members, SamePrimary: samePrimary,
		ExplicitReaderTopology:  readTopology != "",
		ReadRouting:             routing,
		StandbyStatementTimeout: standbyStatementTimeout,
		LSNWaitTimeout:          lsnWaitTimeout,
		WriterMaxOpenConns:      writeOpen, ReadMaxOpenConns: readOpen,
		WriterMaxIdleConns: base.MaxIdleConns - readIdle, ReadMaxIdleConns: readIdle,
		ConnMaxLifetime: base.ConnMaxLifetime, ConnMaxIdleTime: base.ConnMaxIdleTime,
		PingTimeout: base.PingTimeout, ReplayTimeout: 2 * time.Second, DeadClient: base.DeadClient,
		ExpectedSystemID: expectedSystemID, SnapshotExportBuilds: exportBuilds,
		roleBoundaryConfigured: roleBoundaryConfigured,
	}, nil
}

func parseReadRoutingConfig(getenv func(string) string) (ReadRouting, time.Duration, time.Duration, error) {
	routing := ReadRoutingOff
	switch value := strings.TrimSpace(getenv("ESHU_POSTGRES_READ_ROUTING")); value {
	case "", "off":
	case "lsn-fenced":
		routing = ReadRoutingLSNFenced
	default:
		return "", 0, 0, fmt.Errorf("ESHU_POSTGRES_READ_ROUTING must be off or lsn-fenced")
	}
	standbyStatementTimeout, err := parseBoundedDuration(
		getenv("ESHU_POSTGRES_READ_STANDBY_STATEMENT_TIMEOUT"),
		"ESHU_POSTGRES_READ_STANDBY_STATEMENT_TIMEOUT",
		DefaultStandbyStatementTimeout,
		MaxStandbyStatementTimeout,
	)
	if err != nil {
		return "", 0, 0, err
	}
	lsnWaitTimeout, err := parseBoundedDuration(
		getenv("ESHU_POSTGRES_READ_LSN_WAIT_TIMEOUT"),
		"ESHU_POSTGRES_READ_LSN_WAIT_TIMEOUT",
		DefaultReadLSNWaitTimeout,
		MaxReadLSNWaitTimeout,
	)
	if err != nil {
		return "", 0, 0, err
	}
	return routing, standbyStatementTimeout, lsnWaitTimeout, nil
}

func parseBoundedDuration(raw, name string, fallback, maxAllowed time.Duration) (time.Duration, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return fallback, nil
	}
	value, err := time.ParseDuration(trimmed)
	if err != nil || value <= 0 || value > maxAllowed {
		return 0, fmt.Errorf("%s must be a positive duration at most %s", name, maxAllowed)
	}
	return value, nil
}

func parseReaderMembers(raw string) ([]ReaderMember, error) {
	if raw == "" {
		return nil, nil
	}
	var members []ReaderMember
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&members); err != nil || len(members) == 0 {
		return nil, fmt.Errorf("ESHU_POSTGRES_READ_MEMBERS must be a nonempty JSON array of direct members")
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return nil, fmt.Errorf("ESHU_POSTGRES_READ_MEMBERS contains trailing data")
	}
	if err := validateReaderMembers(members); err != nil {
		return nil, err
	}
	return members, nil
}

func validateReaderMembers(members []ReaderMember) error {
	if len(members) == 0 {
		return fmt.Errorf("ESHU_POSTGRES_READ_MEMBERS needs at least one direct member")
	}
	ids, endpoints := map[string]bool{}, map[string]bool{}
	for _, member := range members {
		if member.ID == "" || member.Host == "" || member.Port == 0 || strings.ContainsAny(member.Host, "@/[] \t\r\n") || strings.ContainsAny(member.ID, "@/: \t\r\n") {
			return fmt.Errorf("ESHU_POSTGRES_READ_MEMBERS contains an invalid direct member")
		}
		host := member.Host
		if strings.Contains(host, ":") {
			address, err := netip.ParseAddr(host)
			if err != nil || !address.Is6() {
				return fmt.Errorf("ESHU_POSTGRES_READ_MEMBERS contains an invalid direct member")
			}
			host = address.String()
		}
		key := net.JoinHostPort(host, strconv.Itoa(int(member.Port)))
		if ids[member.ID] || endpoints[key] {
			return fmt.Errorf("ESHU_POSTGRES_READ_MEMBERS contains a duplicate ID or endpoint")
		}
		ids[member.ID], endpoints[key] = true, true
	}
	return nil
}

func parsePhysicalEndpoint(dsn string) (*pgx.ConnConfig, error) {
	parsed, err := pgx.ParseConfig(dsn)
	if err != nil {
		return nil, fmt.Errorf("invalid PostgreSQL endpoint configuration")
	}
	if parsed.Host == "" || parsed.Database == "" {
		return nil, fmt.Errorf("PostgreSQL endpoint must name a host and database")
	}
	for _, fallback := range parsed.Fallbacks {
		if fallback.Host == "" {
			return nil, fmt.Errorf("PostgreSQL candidate host must not be empty")
		}
	}
	return parsed, nil
}

// parseBoundedEndpoint parses one pool DSN and adds the dead-client bound to
// its startup parameters. Reader member pools copy the reader's result.
func parseBoundedEndpoint(dsn string, bound deadclient.Bound) (*pgx.ConnConfig, deadclient.Session, error) {
	cfg, err := parsePhysicalEndpoint(dsn)
	if err != nil {
		return nil, deadclient.Session{}, err
	}
	return cfg, bound.Apply(&cfg.Config), nil
}

func validateExpectedSystemID(value string) error {
	if value == "" {
		return nil
	}
	if _, err := strconv.ParseUint(value, 10, 64); err != nil {
		return fmt.Errorf("ESHU_POSTGRES_EXPECTED_SYSTEM_ID must be an unsigned decimal PostgreSQL system identifier")
	}
	return nil
}

// standbyGaugeReaderMaxOpenConns caps the dedicated read-only standby pool used
// by background queue-depth gauge refreshers (#11233) so periodic observability
// refreshes never starve primary writer connections or standby reader budgets.
const standbyGaugeReaderMaxOpenConns = 4

// OpenStandbyGaugeReaderOrPrimary opens a bounded read-only standby *sql.DB for
// background Family 16 QueueObserverStore gauge refreshers when
// ESHU_POSTGRES_READ_DSN configures a distinct physical standby, and falls back
// to primary with a no-op closer when no distinct standby reader is configured
// (#11233). Every standby physical connection enforces
// default_transaction_read_only=on and physical standby recovery state.
func OpenStandbyGaugeReaderOrPrimary(
	ctx context.Context,
	getenv func(string) string,
	primary *sql.DB,
	logger *slog.Logger,
) (*sql.DB, func() error, error) {
	noop := func() error { return nil }
	if primary == nil {
		return nil, nil, fmt.Errorf("primary postgres database is required")
	}
	if getenv == nil {
		return nil, nil, fmt.Errorf("postgres environment reader is required")
	}
	writerDSN := firstNonEmptyEnv(getenv, "ESHU_POSTGRES_DSN", "ESHU_FACT_STORE_DSN", "ESHU_CONTENT_STORE_DSN")
	readDSN := strings.TrimSpace(getenv("ESHU_POSTGRES_READ_DSN"))
	readTopology := strings.TrimSpace(getenv("ESHU_POSTGRES_READ_TOPOLOGY"))
	switch readTopology {
	case "", "primary", "standby":
	default:
		return nil, nil, fmt.Errorf("ESHU_POSTGRES_READ_TOPOLOGY must be primary or standby")
	}
	if readTopology == "standby" && (readDSN == "" || readDSN == writerDSN) {
		return nil, nil, fmt.Errorf("ESHU_POSTGRES_READ_TOPOLOGY=standby requires a distinct reader DSN")
	}
	if readDSN == "" || readDSN == writerDSN || readTopology == "primary" {
		return primary, noop, nil
	}
	base, err := runtimecfg.LoadPostgresConfig(func(key string) string {
		switch key {
		case "ESHU_FACT_STORE_DSN", "ESHU_CONTENT_STORE_DSN":
			return ""
		case "ESHU_POSTGRES_DSN":
			if writerDSN != "" {
				return writerDSN
			}
			return readDSN
		default:
			return getenv(key)
		}
	})
	if err != nil {
		return nil, nil, fmt.Errorf("invalid PostgreSQL pool configuration: %w", err)
	}
	readCfg, session, err := parseBoundedEndpoint(readDSN, base.DeadClient)
	if err != nil {
		return nil, nil, fmt.Errorf("invalid ESHU_POSTGRES_READ_DSN: %w", err)
	}
	members, err := parseReaderMembers(strings.TrimSpace(getenv("ESHU_POSTGRES_READ_MEMBERS")))
	if err != nil {
		return nil, nil, err
	}
	if len(members) > 0 {
		if len(readCfg.Fallbacks) > 0 {
			return nil, nil, fmt.Errorf("reader members require a distinct single-host read DSN")
		}
		applyStandbyGaugeReaderMembers(readCfg, members)
	}
	if readCfg.RuntimeParams == nil {
		readCfg.RuntimeParams = map[string]string{}
	}
	readCfg.RuntimeParams["default_transaction_read_only"] = "on"
	existingValidate := readCfg.ValidateConnect
	readCfg.ValidateConnect = func(vCtx context.Context, conn *pgconn.PgConn) error {
		if existingValidate != nil {
			if err := existingValidate(vCtx, conn); err != nil {
				return err
			}
		}
		return pgconn.ValidateConnectTargetSessionAttrsStandby(vCtx, conn)
	}
	readerDB := stdlib.OpenDB(*readCfg, stdlib.OptionBeforeConnect(stdlib.RandomizeHostOrderFunc))
	standbyOpen := min(base.MaxOpenConns, standbyGaugeReaderMaxOpenConns)
	readerDB.SetMaxOpenConns(standbyOpen)
	readerDB.SetMaxIdleConns(min(standbyOpen, 2))
	readerDB.SetConnMaxLifetime(base.ConnMaxLifetime)
	readerDB.SetConnMaxIdleTime(base.ConnMaxIdleTime)
	session.Log(ctx, logger)
	if logger != nil {
		logger.InfoContext(ctx, "postgres standby gauge reader configured",
			slog.Int("max_open_conns", standbyOpen),
		)
	}
	return readerDB, readerDB.Close, nil
}

func firstNonEmptyEnv(getenv func(string) string, keys ...string) string {
	for _, key := range keys {
		if val := strings.TrimSpace(getenv(key)); val != "" {
			return val
		}
	}
	return ""
}

func applyStandbyGaugeReaderMembers(readCfg *pgx.ConnConfig, members []ReaderMember) {
	baseTLS := readCfg.TLSConfig
	readCfg.Host = members[0].Host
	readCfg.Port = members[0].Port
	if baseTLS != nil {
		firstTLS := baseTLS.Clone()
		firstTLS.ServerName = members[0].Host
		readCfg.TLSConfig = firstTLS
	}
	readCfg.Fallbacks = make([]*pgconn.FallbackConfig, 0, len(members)-1)
	for _, m := range members[1:] {
		fb := &pgconn.FallbackConfig{Host: m.Host, Port: m.Port}
		if baseTLS != nil {
			memberTLS := baseTLS.Clone()
			memberTLS.ServerName = m.Host
			fb.TLSConfig = memberTLS
		}
		readCfg.Fallbacks = append(readCfg.Fallbacks, fb)
	}
}
