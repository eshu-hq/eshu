// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package runtime

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	neo4jdriver "github.com/neo4j/neo4j-go-driver/v5/neo4j"
	neo4jconfig "github.com/neo4j/neo4j-go-driver/v5/neo4j/config"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/infra/inventory"
)

const (
	defaultPostgresMaxOpenConns              = 30
	defaultPostgresMaxIdleConns              = 10
	defaultPostgresConnMaxLifetime           = 30 * time.Minute
	defaultPostgresConnMaxIdleTime           = 10 * time.Minute
	defaultPostgresPingTimeout               = 10 * time.Second
	defaultNornicDBDatabaseName              = "nornic"
	defaultNeo4jDatabaseName                 = "neo4j"
	defaultNeo4jMaxConnectionPoolSize        = 100
	defaultNeo4jMaxConnectionLifetime        = time.Hour
	defaultNeo4jConnectionAcquisitionTimeout = time.Minute
	defaultNeo4jSocketConnectTimeout         = 5 * time.Second
	defaultNeo4jVerifyTimeout                = 10 * time.Second
)

// GraphBackend names the graph database adapter selected for a Eshu runtime.
type GraphBackend string

const (
	// GraphBackendNeo4j selects the official Neo4j graph adapter.
	GraphBackendNeo4j GraphBackend = "neo4j"
	// GraphBackendNornicDB selects the official NornicDB graph adapter.
	GraphBackendNornicDB GraphBackend = "nornicdb"
)

var postgresDSNEnvKeys = []string{
	"ESHU_FACT_STORE_DSN",
	"ESHU_CONTENT_STORE_DSN",
	"ESHU_POSTGRES_DSN",
}

// PostgresConfig captures the shared database and pool tuning used by Go
// services that talk to Postgres.
type PostgresConfig struct {
	DSN             string
	MaxOpenConns    int
	MaxIdleConns    int
	ConnMaxLifetime time.Duration
	ConnMaxIdleTime time.Duration
	PingTimeout     time.Duration
}

// PostgresPoolSetter is the minimal tuning surface required from sql.DB.
type PostgresPoolSetter interface {
	SetMaxOpenConns(int)
	SetMaxIdleConns(int)
	SetConnMaxLifetime(time.Duration)
	SetConnMaxIdleTime(time.Duration)
}

// Neo4jConfig captures shared driver and pool tuning for Go services that talk
// to Neo4j.
type Neo4jConfig struct {
	URI                          string
	Username                     string
	Password                     string
	DatabaseName                 string
	MaxConnectionPoolSize        int
	MaxConnectionLifetime        time.Duration
	ConnectionAcquisitionTimeout time.Duration
	SocketConnectTimeout         time.Duration
	VerifyTimeout                time.Duration
}

// LoadGraphBackend validates the selected graph backend for the current
// process. Empty uses the NornicDB default.
func LoadGraphBackend(getenv func(string) string) (GraphBackend, error) {
	switch GraphBackend(strings.TrimSpace(getenv("ESHU_GRAPH_BACKEND"))) {
	case "":
		return GraphBackendNornicDB, nil
	case GraphBackendNeo4j:
		return GraphBackendNeo4j, nil
	case GraphBackendNornicDB:
		return GraphBackendNornicDB, nil
	default:
		return "", fmt.Errorf("invalid ESHU_GRAPH_BACKEND %q", strings.TrimSpace(getenv("ESHU_GRAPH_BACKEND")))
	}
}

// LoadPostgresConfig reads the shared Postgres config from env.
func LoadPostgresConfig(getenv func(string) string) (PostgresConfig, error) {
	dsn := firstEnvValue(getenv, postgresDSNEnvKeys...)
	if dsn == "" {
		return PostgresConfig{}, fmt.Errorf("set ESHU_FACT_STORE_DSN, ESHU_CONTENT_STORE_DSN, or ESHU_POSTGRES_DSN")
	}

	maxOpenConns, err := intEnvOrDefault(
		getenv,
		"ESHU_POSTGRES_MAX_OPEN_CONNS",
		defaultPostgresMaxOpenConns,
	)
	if err != nil {
		return PostgresConfig{}, err
	}
	maxIdleConns, err := intEnvOrDefault(
		getenv,
		"ESHU_POSTGRES_MAX_IDLE_CONNS",
		defaultPostgresMaxIdleConns,
	)
	if err != nil {
		return PostgresConfig{}, err
	}
	connMaxLifetime, err := durationEnvOrDefault(
		getenv,
		"ESHU_POSTGRES_CONN_MAX_LIFETIME",
		defaultPostgresConnMaxLifetime,
	)
	if err != nil {
		return PostgresConfig{}, err
	}
	connMaxIdleTime, err := durationEnvOrDefault(
		getenv,
		"ESHU_POSTGRES_CONN_MAX_IDLE_TIME",
		defaultPostgresConnMaxIdleTime,
	)
	if err != nil {
		return PostgresConfig{}, err
	}
	pingTimeout, err := durationEnvOrDefault(
		getenv,
		"ESHU_POSTGRES_PING_TIMEOUT",
		defaultPostgresPingTimeout,
	)
	if err != nil {
		return PostgresConfig{}, err
	}

	cfg := PostgresConfig{
		DSN:             dsn,
		MaxOpenConns:    maxOpenConns,
		MaxIdleConns:    maxIdleConns,
		ConnMaxLifetime: connMaxLifetime,
		ConnMaxIdleTime: connMaxIdleTime,
		PingTimeout:     pingTimeout,
	}

	if cfg.MaxOpenConns <= 0 {
		return PostgresConfig{}, fmt.Errorf("ESHU_POSTGRES_MAX_OPEN_CONNS must be positive")
	}
	if cfg.MaxIdleConns < 0 {
		return PostgresConfig{}, fmt.Errorf("ESHU_POSTGRES_MAX_IDLE_CONNS must be zero or positive")
	}
	if cfg.MaxIdleConns > cfg.MaxOpenConns {
		cfg.MaxIdleConns = cfg.MaxOpenConns
	}

	return cfg, nil
}

// ConfigurePostgresPool applies the shared Postgres pool policy to a target.
func ConfigurePostgresPool(target PostgresPoolSetter, cfg PostgresConfig) {
	target.SetMaxOpenConns(cfg.MaxOpenConns)
	target.SetMaxIdleConns(cfg.MaxIdleConns)
	target.SetConnMaxLifetime(cfg.ConnMaxLifetime)
	target.SetConnMaxIdleTime(cfg.ConnMaxIdleTime)
}

// OpenPostgres opens, tunes, and verifies a Postgres connection for a Go
// service runtime.
func OpenPostgres(ctx context.Context, getenv func(string) string) (*sql.DB, error) {
	return OpenPostgresWithSession(ctx, getenv)
}

// OpenPostgresWithSession is OpenPostgres with extra per-connection session
// statements run on every new pooled connection after the derive-aware writer
// marker. bootstrap-index passes the deferred secret-lines setting through it
// (#7125); every other binary uses OpenPostgres.
func OpenPostgresWithSession(ctx context.Context, getenv func(string) string, extraSessionSQL ...string) (*sql.DB, error) {
	return OpenPostgresWithSessionHooks(ctx, getenv, nil, extraSessionSQL...)
}

// OpenPostgresWithSessionHooks is OpenPostgresWithSession that also runs each
// connect hook after the extra session statements. bootstrap-index passes the
// secret-lines deferred-writer lock and birth fence through it (#8833). A hook
// that blocks is bounded by the context of the call that opens the connection,
// which for the startup ping is ESHU_POSTGRES_PING_TIMEOUT. The deferred-writer
// lock can block behind a reducer rebuild, so bootstrap-index takes that lock
// on a probe session first (secretlines.OpenDeferredWriterPool) and the hook
// never waits.
func OpenPostgresWithSessionHooks(ctx context.Context, getenv func(string) string, hooks []inventory.ConnectHook, extraSessionSQL ...string) (*sql.DB, error) {
	if err := rejectRoleBoundaryWithoutWorkload(getenv); err != nil {
		return nil, err
	}
	return openPostgresWithRoleAttestor(ctx, getenv, nil, hooks, extraSessionSQL...)
}

func rejectRoleBoundaryWithoutWorkload(getenv func(string) string) error {
	if getenv != nil && (strings.TrimSpace(getenv("ESHU_POSTGRES_ROLE_CONTRACT_JSON")) != "" ||
		strings.TrimSpace(getenv("ESHU_POSTGRES_ROLE_BOUNDARY_REQUIRED")) != "") {
		return fmt.Errorf("postgres role boundary requires OpenPostgresForWorkload")
	}
	return nil
}

func openPostgresWithRoleAttestor(ctx context.Context, getenv func(string) string, attestor pgconn.ValidateConnectFunc, hooks []inventory.ConnectHook, extraSessionSQL ...string) (*sql.DB, error) {
	return openPostgresWithConnector(ctx, getenv, attestor, hooks, nil, extraSessionSQL...)
}

func openPostgresWithConnector(
	ctx context.Context,
	getenv func(string) string,
	attestor pgconn.ValidateConnectFunc,
	hooks []inventory.ConnectHook,
	wrapConnector func(driver.Connector) driver.Connector,
	extraSessionSQL ...string,
) (*sql.DB, error) {
	cfg, err := LoadPostgresConfig(getenv)
	if err != nil {
		return nil, err
	}

	// Every connection is marked derive-aware: this binary's content_entities
	// writers keep the infra read model in step, so migration 109's
	// rolling-upgrade fence must not mark their writes (#6793).
	connector, err := inventory.WriterConnectorWithRoleAttestorHooks(cfg.DSN, attestor, hooks, extraSessionSQL...)
	if err != nil {
		return nil, fmt.Errorf("open postgres connection: %w", err)
	}
	if wrapConnector != nil {
		connector = wrapConnector(connector)
	}
	db := sql.OpenDB(connector)
	ConfigurePostgresPool(db, cfg)

	pingCtx, cancel := context.WithTimeout(ctx, cfg.PingTimeout)
	defer cancel()
	if err := pingWithRetry(pingCtx, db.PingContext, postgresPingBackoff, postgresPingPerAttemptTimeout); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("ping postgres: %w", err)
	}

	return db, nil
}

const (
	postgresPingBackoff           = 250 * time.Millisecond
	postgresPingPerAttemptTimeout = 2 * time.Second
)

// pingWithRetry calls ping repeatedly until it succeeds or ctx expires, so a
// transient startup failure does not kill the process. A single ping is fragile
// against a Postgres that has already passed pg_isready but is still finishing
// startup: the first host TCP/TLS connection then surfaces a "connection reset
// by peer"/EOF that a retry a few hundred ms later clears. Each attempt is
// bounded by the smaller of perAttempt and the remaining ctx budget; when ctx
// expires the last error is returned so a genuinely-unreachable Postgres still
// fails within the overall ping-timeout budget.
func pingWithRetry(ctx context.Context, ping func(context.Context) error, backoff, perAttempt time.Duration) error {
	for {
		attemptCtx, cancel := context.WithTimeout(ctx, perAttempt)
		err := ping(attemptCtx)
		cancel()
		if err == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(backoff):
		}
	}
}

// LoadNeo4jConfig reads the shared Neo4j config from env.
func LoadNeo4jConfig(getenv func(string) string) (Neo4jConfig, error) {
	maxConnectionPoolSize, err := intEnvOrDefault(
		getenv,
		"ESHU_NEO4J_MAX_CONNECTION_POOL_SIZE",
		defaultNeo4jMaxConnectionPoolSize,
	)
	if err != nil {
		return Neo4jConfig{}, err
	}
	maxConnectionLifetime, err := durationEnvOrDefault(
		getenv,
		"ESHU_NEO4J_MAX_CONNECTION_LIFETIME",
		defaultNeo4jMaxConnectionLifetime,
	)
	if err != nil {
		return Neo4jConfig{}, err
	}
	connectionAcquisitionTimeout, err := durationEnvOrDefault(
		getenv,
		"ESHU_NEO4J_CONNECTION_ACQUISITION_TIMEOUT",
		defaultNeo4jConnectionAcquisitionTimeout,
	)
	if err != nil {
		return Neo4jConfig{}, err
	}
	socketConnectTimeout, err := durationEnvOrDefault(
		getenv,
		"ESHU_NEO4J_SOCKET_CONNECT_TIMEOUT",
		defaultNeo4jSocketConnectTimeout,
	)
	if err != nil {
		return Neo4jConfig{}, err
	}
	verifyTimeout, err := durationEnvOrDefault(
		getenv,
		"ESHU_NEO4J_VERIFY_TIMEOUT",
		defaultNeo4jVerifyTimeout,
	)
	if err != nil {
		return Neo4jConfig{}, err
	}

	cfg := Neo4jConfig{
		URI:                          firstEnvValue(getenv, "ESHU_NEO4J_URI", "NEO4J_URI"),
		Username:                     firstEnvValue(getenv, "ESHU_NEO4J_USERNAME", "NEO4J_USERNAME"),
		Password:                     firstEnvValue(getenv, "ESHU_NEO4J_PASSWORD", "NEO4J_PASSWORD"),
		DatabaseName:                 firstEnvValue(getenv, "ESHU_NEO4J_DATABASE", "NEO4J_DATABASE"),
		MaxConnectionPoolSize:        maxConnectionPoolSize,
		MaxConnectionLifetime:        maxConnectionLifetime,
		ConnectionAcquisitionTimeout: connectionAcquisitionTimeout,
		SocketConnectTimeout:         socketConnectTimeout,
		VerifyTimeout:                verifyTimeout,
	}
	if cfg.DatabaseName == "" {
		graphBackend, err := LoadGraphBackend(getenv)
		if err != nil {
			return Neo4jConfig{}, err
		}
		if graphBackend == GraphBackendNeo4j {
			cfg.DatabaseName = defaultNeo4jDatabaseName
		} else {
			cfg.DatabaseName = defaultNornicDBDatabaseName
		}
	}
	if cfg.URI == "" || cfg.Username == "" || cfg.Password == "" {
		return Neo4jConfig{}, fmt.Errorf(
			"set ESHU_NEO4J_URI/NEO4J_URI, ESHU_NEO4J_USERNAME/NEO4J_USERNAME, and ESHU_NEO4J_PASSWORD/NEO4J_PASSWORD",
		)
	}
	if cfg.MaxConnectionPoolSize == 0 {
		return Neo4jConfig{}, fmt.Errorf("ESHU_NEO4J_MAX_CONNECTION_POOL_SIZE must not be zero")
	}

	return cfg, nil
}

// ApplyNeo4jConfig applies the shared Neo4j tuning policy to a driver config.
func ApplyNeo4jConfig(target *neo4jconfig.Config, cfg Neo4jConfig) {
	target.MaxConnectionPoolSize = cfg.MaxConnectionPoolSize
	target.MaxConnectionLifetime = cfg.MaxConnectionLifetime
	target.ConnectionAcquisitionTimeout = cfg.ConnectionAcquisitionTimeout
	target.SocketConnectTimeout = cfg.SocketConnectTimeout
}

// OpenNeo4jDriver opens and verifies a Neo4j driver with shared pool tuning.
func OpenNeo4jDriver(
	ctx context.Context,
	getenv func(string) string,
) (neo4jdriver.DriverWithContext, Neo4jConfig, error) {
	graphBackend, err := LoadGraphBackend(getenv)
	if err != nil {
		return nil, Neo4jConfig{}, err
	}
	if graphBackend != GraphBackendNeo4j && graphBackend != GraphBackendNornicDB {
		return nil, Neo4jConfig{}, fmt.Errorf(
			"graph backend %q is not wired for the shared Bolt driver path",
			graphBackend,
		)
	}

	cfg, err := LoadNeo4jConfig(getenv)
	if err != nil {
		return nil, Neo4jConfig{}, err
	}

	driver, err := neo4jdriver.NewDriverWithContext(
		cfg.URI,
		neo4jdriver.BasicAuth(cfg.Username, cfg.Password, ""),
		func(driverCfg *neo4jconfig.Config) {
			ApplyNeo4jConfig(driverCfg, cfg)
		},
	)
	if err != nil {
		return nil, Neo4jConfig{}, fmt.Errorf("open neo4j driver: %w", err)
	}

	verifyCtx, cancel := context.WithTimeout(ctx, cfg.VerifyTimeout)
	defer cancel()
	if err := driver.VerifyConnectivity(verifyCtx); err != nil {
		_ = driver.Close(context.Background())
		return nil, Neo4jConfig{}, fmt.Errorf("verify neo4j connectivity: %w", err)
	}

	return driver, cfg, nil
}

// NewNeo4jDriverLazy validates the env and constructs the shared Bolt driver
// without dialing and without verifying: the handle is usable immediately,
// and the caller verifies connectivity on demand. This is the lazy half of
// OpenNeo4jDriver, which verifies before returning; a failed open leaves
// nothing behind (no driver to close). The caller bounds its own verification
// with the returned config's VerifyTimeout.
func NewNeo4jDriverLazy(
	getenv func(string) string,
) (neo4jdriver.DriverWithContext, Neo4jConfig, error) {
	cfg, err := LoadNeo4jConfig(getenv)
	if err != nil {
		return nil, Neo4jConfig{}, err
	}

	driver, err := neo4jdriver.NewDriverWithContext(
		cfg.URI,
		neo4jdriver.BasicAuth(cfg.Username, cfg.Password, ""),
		func(driverCfg *neo4jconfig.Config) {
			ApplyNeo4jConfig(driverCfg, cfg)
		},
	)
	if err != nil {
		return nil, Neo4jConfig{}, fmt.Errorf("open neo4j driver: %w", err)
	}

	return driver, cfg, nil
}

func firstEnvValue(getenv func(string) string, keys ...string) string {
	for _, key := range keys {
		if value := strings.TrimSpace(getenv(key)); value != "" {
			return value
		}
	}

	return ""
}

func intEnvOrDefault(getenv func(string) string, name string, fallback int) (int, error) {
	value := strings.TrimSpace(getenv(name))
	if value == "" {
		return fallback, nil
	}

	parsed, err := strconv.Atoi(value)
	if err != nil {
		return 0, fmt.Errorf("parse %s: %w", name, err)
	}

	return parsed, nil
}

func durationEnvOrDefault(
	getenv func(string) string,
	name string,
	fallback time.Duration,
) (time.Duration, error) {
	value := strings.TrimSpace(getenv(name))
	if value == "" {
		return fallback, nil
	}

	parsed, err := time.ParseDuration(value)
	if err != nil {
		return 0, fmt.Errorf("parse %s: %w", name, err)
	}

	return parsed, nil
}

func floatEnvOrDefault(getenv func(string) string, name string, fallback float64) (float64, error) {
	value := strings.TrimSpace(getenv(name))
	if value == "" {
		return fallback, nil
	}

	parsed, err := strconv.ParseFloat(value, 64)
	if err != nil {
		return 0, fmt.Errorf("parse %s: %w", name, err)
	}

	return parsed, nil
}
