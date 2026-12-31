// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package stack

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib" // register pgx driver for database/sql
	"github.com/neo4j/neo4j-go-driver/v5/neo4j"
)

const (
	// DefaultPostgresImage is the default Postgres Docker image for isolated cells.
	DefaultPostgresImage = "postgres:18-alpine"
	// DefaultNeo4jImage is the default Neo4j Docker image for isolated cells.
	DefaultNeo4jImage = "neo4j:5-community"

	defaultPostgresUser     = "eshu"
	defaultPostgresPassword = "change-me"
	defaultPostgresDB       = "eshu"
	defaultNeo4jUser        = "neo4j"
	defaultNeo4jPassword    = "change-me"
	defaultNeo4jDatabase    = "neo4j"
	defaultReadyTimeout     = 90 * time.Second
)

// Config configures one isolated conformance database stack.
type Config struct {
	Label         string
	NoDocker      bool
	PostgresDSN   string
	Neo4jURI      string
	Neo4jUser     string
	Neo4jPassword string
	Neo4jDatabase string
	PostgresImage string
	Neo4jImage    string
	Keep          bool
	ReadyTimeout  time.Duration
}

// Stack represents one running Postgres + Neo4j stack (Docker-managed or external).
type Stack struct {
	Label         string
	NoDocker      bool
	Keep          bool
	PostgresDSN   string
	Neo4jURI      string
	Neo4jUser     string
	Neo4jPassword string
	Neo4jDatabase string
	PostgresName  string
	Neo4jName     string
	PostgresPort  int
	Neo4jBoltPort int
	Neo4jHTTPPort int
	readyTimeout  time.Duration
	closeOnce     sync.Once
	closeErr      error
}

// Start creates and starts an isolated Postgres + Neo4j stack (or validates and
// connects to caller-provided endpoints in NoDocker mode) and waits until both
// backends accept queries.
func Start(ctx context.Context, cfg Config) (*Stack, error) {
	timeout := cfg.ReadyTimeout
	if timeout <= 0 {
		timeout = defaultReadyTimeout
	}
	label := sanitizeLabel(cfg.Label)

	if cfg.NoDocker {
		return startExternal(ctx, cfg, label, timeout)
	}
	return startDocker(ctx, cfg, label, timeout)
}

func startExternal(ctx context.Context, cfg Config, label string, timeout time.Duration) (*Stack, error) {
	if strings.TrimSpace(cfg.PostgresDSN) == "" {
		return nil, errors.New("stack: -postgres-dsn is required in no-docker mode")
	}
	if strings.TrimSpace(cfg.Neo4jURI) == "" {
		return nil, errors.New("stack: -neo4j-uri is required in no-docker mode")
	}
	user := strings.TrimSpace(cfg.Neo4jUser)
	if user == "" {
		user = defaultNeo4jUser
	}
	password := cfg.Neo4jPassword
	if password == "" {
		password = defaultNeo4jPassword
	}
	database := strings.TrimSpace(cfg.Neo4jDatabase)
	if database == "" {
		database = defaultNeo4jDatabase
	}

	s := &Stack{
		Label:         label,
		NoDocker:      true,
		Keep:          true,
		PostgresDSN:   cfg.PostgresDSN,
		Neo4jURI:      cfg.Neo4jURI,
		Neo4jUser:     user,
		Neo4jPassword: password,
		Neo4jDatabase: database,
		readyTimeout:  timeout,
	}
	if err := s.waitForReady(ctx); err != nil {
		return nil, err
	}
	return s, nil
}

func startDocker(ctx context.Context, cfg Config, label string, timeout time.Duration) (*Stack, error) {
	pgImage := resolveImage(cfg.PostgresImage, "POSTGRES_IMAGE", DefaultPostgresImage)
	neo4jImage := resolveImage(cfg.Neo4jImage, "NEO4J_IMAGE", DefaultNeo4jImage)

	ports, err := allocateDistinctPorts(3)
	if err != nil {
		return nil, fmt.Errorf("stack: allocate local ports: %w", err)
	}
	suffix, err := randomHex(4)
	if err != nil {
		return nil, fmt.Errorf("stack: generate container suffix: %w", err)
	}

	pgName := fmt.Sprintf("eshu-conf-%s-%s-pg", label, suffix)
	neo4jName := fmt.Sprintf("eshu-conf-%s-%s-neo4j", label, suffix)

	s := &Stack{
		Label:         label,
		Keep:          cfg.Keep,
		PostgresDSN:   fmt.Sprintf("postgresql://%s:%s@127.0.0.1:%d/%s?sslmode=disable", defaultPostgresUser, defaultPostgresPassword, ports[0], defaultPostgresDB),
		Neo4jURI:      fmt.Sprintf("bolt://127.0.0.1:%d", ports[1]),
		Neo4jUser:     defaultNeo4jUser,
		Neo4jPassword: defaultNeo4jPassword,
		Neo4jDatabase: defaultNeo4jDatabase,
		PostgresName:  pgName,
		Neo4jName:     neo4jName,
		PostgresPort:  ports[0],
		Neo4jBoltPort: ports[1],
		Neo4jHTTPPort: ports[2],
		readyTimeout:  timeout,
	}

	if err := runDocker(ctx,
		"run", "-d",
		"--name", pgName,
		"-p", fmt.Sprintf("127.0.0.1:%d:5432", ports[0]),
		"-e", "POSTGRES_USER="+defaultPostgresUser,
		"-e", "POSTGRES_PASSWORD="+defaultPostgresPassword,
		"-e", "POSTGRES_DB="+defaultPostgresDB,
		pgImage,
	); err != nil {
		return nil, fmt.Errorf("stack: start postgres container %s: %w", pgName, err)
	}

	if err := runDocker(ctx,
		"run", "-d",
		"--name", neo4jName,
		"-p", fmt.Sprintf("127.0.0.1:%d:7687", ports[1]),
		"-p", fmt.Sprintf("127.0.0.1:%d:7474", ports[2]),
		"-e", fmt.Sprintf("NEO4J_AUTH=%s/%s", defaultNeo4jUser, defaultNeo4jPassword),
		"-e", "NEO4J_PLUGINS=[]",
		"-e", "NEO4J_server_memory_heap_max__size=512m",
		neo4jImage,
	); err != nil {
		_ = removeContainers(pgName)
		return nil, fmt.Errorf("stack: start neo4j container %s: %w", neo4jName, err)
	}

	if err := s.waitForReady(ctx); err != nil {
		if !s.Keep {
			_ = removeContainers(pgName, neo4jName)
		}
		return nil, err
	}
	return s, nil
}

// Close removes Docker containers created by Start unless Keep is true.
func (s *Stack) Close() error {
	if s == nil {
		return nil
	}
	s.closeOnce.Do(func() {
		if s.NoDocker || s.Keep {
			return
		}
		s.closeErr = removeContainers(s.PostgresName, s.Neo4jName)
	})
	return s.closeErr
}

// RestartGraph restarts the managed Neo4j container in place and waits until
// Bolt queries succeed again.
func (s *Stack) RestartGraph(ctx context.Context) error {
	if s.NoDocker {
		return errors.New("stack: cannot restart graph backend in no-docker mode")
	}
	if err := runDocker(ctx, "restart", s.Neo4jName); err != nil {
		return fmt.Errorf("stack: restart neo4j container %s: %w", s.Neo4jName, err)
	}
	return s.waitForNeo4j(ctx)
}

// OpenPostgres opens a database/sql connection pool to this stack's Postgres.
func (s *Stack) OpenPostgres(ctx context.Context) (*sql.DB, error) {
	db, err := sql.Open("pgx", s.PostgresDSN)
	if err != nil {
		return nil, fmt.Errorf("stack: open postgres: %w", err)
	}
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("stack: ping postgres: %w", err)
	}
	return db, nil
}

// OpenNeo4j opens and verifies a Neo4j Bolt driver for this stack.
func (s *Stack) OpenNeo4j(ctx context.Context) (neo4j.DriverWithContext, error) {
	driver, err := neo4j.NewDriverWithContext(
		s.Neo4jURI,
		neo4j.BasicAuth(s.Neo4jUser, s.Neo4jPassword, ""),
	)
	if err != nil {
		return nil, fmt.Errorf("stack: create neo4j driver: %w", err)
	}
	if err := driver.VerifyConnectivity(ctx); err != nil {
		_ = driver.Close(context.Background())
		return nil, fmt.Errorf("stack: verify neo4j connectivity: %w", err)
	}
	return driver, nil
}

// Env returns a process environment slice pinned to this stack's Postgres and
// Neo4j endpoints so ambient developer shell variables cannot redirect traffic
// to another database.
func (s *Stack) Env(extra ...string) []string {
	overrides := map[string]string{
		"ESHU_GRAPH_BACKEND":     "neo4j",
		"ESHU_POSTGRES_DSN":      s.PostgresDSN,
		"ESHU_FACT_STORE_DSN":    s.PostgresDSN,
		"ESHU_CONTENT_STORE_DSN": s.PostgresDSN,
		"ESHU_NEO4J_URI":         s.Neo4jURI,
		"NEO4J_URI":              s.Neo4jURI,
		"ESHU_NEO4J_USERNAME":    s.Neo4jUser,
		"NEO4J_USERNAME":         s.Neo4jUser,
		"ESHU_NEO4J_PASSWORD":    s.Neo4jPassword,
		"NEO4J_PASSWORD":         s.Neo4jPassword,
		"ESHU_NEO4J_DATABASE":    s.Neo4jDatabase,
		"NEO4J_DATABASE":         s.Neo4jDatabase,
		"DEFAULT_DATABASE":       s.Neo4jDatabase,
		"ESHU_LISTEN_ADDR":       "127.0.0.1:0",
		"ESHU_METRICS_ADDR":      "127.0.0.1:0",
	}
	drop := map[string]bool{
		"ESHU_PPROF_ADDR":               true,
		"ESHU_IFA_FAULT_SCRIPT":         true,
		"ESHU_IFA_LEASE_EXPIRY_BARRIER": true,
	}
	for _, kv := range extra {
		if key, val, ok := strings.Cut(kv, "="); ok {
			overrides[key] = val
			delete(drop, key)
		}
	}

	env := make([]string, 0, len(os.Environ())+len(overrides))
	for _, kv := range os.Environ() {
		key, _, ok := strings.Cut(kv, "=")
		if !ok || drop[key] {
			continue
		}
		if _, replaced := overrides[key]; replaced {
			continue
		}
		env = append(env, kv)
	}
	for key, val := range overrides {
		env = append(env, key+"="+val)
	}
	return env
}

func (s *Stack) waitForReady(ctx context.Context) error {
	if err := s.waitForPostgres(ctx); err != nil {
		return err
	}
	return s.waitForNeo4j(ctx)
}

func (s *Stack) waitForPostgres(ctx context.Context) error {
	deadline := time.Now().Add(s.readyTimeout)
	var lastErr error
	for time.Now().Before(deadline) {
		probeCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		db, err := sql.Open("pgx", s.PostgresDSN)
		if err == nil {
			var one int
			err = db.QueryRowContext(probeCtx, "SELECT 1").Scan(&one)
			_ = db.Close()
		}
		cancel()
		if err == nil {
			return nil
		}
		lastErr = err
		select {
		case <-ctx.Done():
			return fmt.Errorf("stack: wait for postgres canceled: %w", ctx.Err())
		case <-time.After(500 * time.Millisecond):
		}
	}
	return fmt.Errorf("stack: postgres did not become ready within %s: %w", s.readyTimeout, lastErr)
}

func (s *Stack) waitForNeo4j(ctx context.Context) error {
	deadline := time.Now().Add(s.readyTimeout)
	var lastErr error
	for time.Now().Before(deadline) {
		probeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		err := probeNeo4jOnce(probeCtx, s.Neo4jURI, s.Neo4jUser, s.Neo4jPassword, s.Neo4jDatabase)
		cancel()
		if err == nil {
			return nil
		}
		lastErr = err
		select {
		case <-ctx.Done():
			return fmt.Errorf("stack: wait for neo4j canceled: %w", ctx.Err())
		case <-time.After(1 * time.Second):
		}
	}
	return fmt.Errorf("stack: neo4j did not become ready within %s: %w", s.readyTimeout, lastErr)
}

func probeNeo4jOnce(ctx context.Context, uri, user, password, database string) error {
	driver, err := neo4j.NewDriverWithContext(uri, neo4j.BasicAuth(user, password, ""))
	if err != nil {
		return fmt.Errorf("create driver: %w", err)
	}
	defer func() { _ = driver.Close(context.Background()) }()

	if err := driver.VerifyConnectivity(ctx); err != nil {
		return fmt.Errorf("verify connectivity: %w", err)
	}
	session := driver.NewSession(ctx, neo4j.SessionConfig{
		AccessMode:   neo4j.AccessModeWrite,
		DatabaseName: database,
	})
	defer func() { _ = session.Close(ctx) }()

	result, err := session.Run(ctx, "RETURN 1 AS ok", nil)
	if err != nil {
		return fmt.Errorf("run readiness query: %w", err)
	}
	if _, err := result.Consume(ctx); err != nil {
		return fmt.Errorf("consume readiness query: %w", err)
	}
	return nil
}

func resolveImage(explicit, envKey, fallback string) string {
	if s := strings.TrimSpace(explicit); s != "" {
		return s
	}
	if s := strings.TrimSpace(os.Getenv(envKey)); s != "" {
		return s
	}
	return fallback
}

func allocateDistinctPorts(count int) ([]int, error) {
	listeners := make([]net.Listener, 0, count)
	ports := make([]int, 0, count)
	defer func() {
		for _, ln := range listeners {
			_ = ln.Close()
		}
	}()
	for range count {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return nil, fmt.Errorf("listen on ephemeral port: %w", err)
		}
		listeners = append(listeners, ln)
		tcpAddr, ok := ln.Addr().(*net.TCPAddr)
		if !ok {
			return nil, fmt.Errorf("unexpected listener address type %T", ln.Addr())
		}
		ports = append(ports, tcpAddr.Port)
	}
	return ports, nil
}

func sanitizeLabel(raw string) string {
	raw = strings.ToLower(strings.TrimSpace(raw))
	if raw == "" {
		return "cell"
	}
	var b strings.Builder
	for _, r := range raw {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		return "cell"
	}
	if len(out) > 24 {
		return out[:24]
	}
	return out
}

func randomHex(numBytes int) (string, error) {
	buf := make([]byte, numBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("read random bytes: %w", err)
	}
	return hex.EncodeToString(buf), nil
}

func runDocker(ctx context.Context, args ...string) error {
	// #nosec G204 -- arguments are fixed docker subcommands and sanitized container names/ports.
	cmd := exec.CommandContext(ctx, "docker", args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("docker %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}

func removeContainers(names ...string) error {
	var valid []string
	for _, name := range names {
		if strings.TrimSpace(name) != "" {
			valid = append(valid, name)
		}
	}
	if len(valid) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	args := append([]string{"rm", "-f"}, valid...)
	// #nosec G204 -- container names are generated internally by Start.
	cmd := exec.CommandContext(ctx, "docker", args...)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("docker rm -f %s: %w: %s", strings.Join(valid, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}
