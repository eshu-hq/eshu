// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package stack

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
)

const (
	// DefaultPostgresImage is the default Postgres Docker image used for isolated
	// end-to-end runs.
	DefaultPostgresImage = "postgres:18-alpine"
	// DefaultNeo4jImage is the default Neo4j Docker image used for isolated
	// end-to-end runs.
	DefaultNeo4jImage = "neo4j:5-community"
	// DefaultPostgresUser is the Postgres role created in managed containers.
	DefaultPostgresUser = "eshu"
	// DefaultPostgresPassword is the local-only password used in managed
	// containers.
	// #nosec G101 -- disposable local E2E Docker Postgres password, never used in production.
	DefaultPostgresPassword = "e2e-local-password"
	// DefaultPostgresDatabase is the Postgres database created in managed
	// containers.
	DefaultPostgresDatabase = "eshu"
	// DefaultNeo4jUser is the default Neo4j username.
	DefaultNeo4jUser = "neo4j"
	// DefaultNeo4jPassword is the local-only Neo4j password used in managed
	// containers.
	// #nosec G101 -- disposable local E2E Docker Neo4j password, never used in production.
	DefaultNeo4jPassword = "e2e-local-password"
	// DefaultNeo4jDatabase is the canonical Neo4j database name.
	DefaultNeo4jDatabase = "neo4j"
)

// CommandRunner executes external CLI commands such as docker. It is exposed as
// a test seam so lifecycle logic can be unit-tested without invoking Docker.
type CommandRunner interface {
	Run(ctx context.Context, name string, args ...string) (string, error)
}

type execRunner struct{}

func (execRunner) Run(ctx context.Context, name string, args ...string) (string, error) {
	// #nosec G204 -- fixed docker binary with program-constructed arguments.
	cmd := exec.CommandContext(ctx, name, args...)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		return out.String(), fmt.Errorf("%s %s: %w (output: %s)", name, strings.Join(args, " "), err, strings.TrimSpace(out.String()))
	}
	return strings.TrimSpace(out.String()), nil
}

// Config configures how Start brings up or connects to Postgres and Neo4j.
type Config struct {
	// NoDocker connects to pre-existing backing services instead of launching
	// Docker containers.
	NoDocker bool
	// Keep skips docker rm -f cleanup in Close for post-failure inspection.
	Keep bool

	// PostgresImage overrides DefaultPostgresImage in Docker mode.
	PostgresImage string
	// Neo4jImage overrides DefaultNeo4jImage in Docker mode.
	Neo4jImage string

	// PostgresDSN is required in NoDocker mode.
	PostgresDSN string
	// Neo4jURI is required in NoDocker mode.
	Neo4jURI string
	// Neo4jUser defaults to DefaultNeo4jUser.
	Neo4jUser string
	// Neo4jPassword defaults to DefaultNeo4jPassword.
	Neo4jPassword string
	// Neo4jDatabase defaults to DefaultNeo4jDatabase.
	Neo4jDatabase string

	// ReadyTimeout bounds host-side Postgres and Neo4j readiness checks.
	ReadyTimeout time.Duration

	// Runner overrides docker execution (used in unit tests).
	Runner CommandRunner
	// WaitPostgresFn overrides WaitPostgres (used in unit tests).
	WaitPostgresFn func(ctx context.Context, dsn string, timeout time.Duration) error
	// WaitNeo4jFn overrides WaitNeo4j (used in unit tests).
	WaitNeo4jFn func(ctx context.Context, uri, user, password string, timeout time.Duration) error
}

// Endpoints holds the resolved host-side connection parameters for Postgres and
// Neo4j.
type Endpoints struct {
	PostgresDSN   string
	Neo4jURI      string
	Neo4jHTTPURL  string
	Neo4jUser     string
	Neo4jPassword string
	Neo4jDatabase string
}

// Stack tracks running backing services and handles deterministic cleanup.
type Stack struct {
	Endpoints  Endpoints
	Containers []string
	keep       bool
	runner     CommandRunner
	closeOnce  sync.Once
}

// ReserveFreePort asks the OS for a free loopback TCP port on 127.0.0.1.
func ReserveFreePort() (int, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, fmt.Errorf("stack: reserve loopback port: %w", err)
	}
	defer func() { _ = ln.Close() }()
	addr, ok := ln.Addr().(*net.TCPAddr)
	if !ok {
		return 0, errors.New("stack: unexpected non-TCP listener address")
	}
	return addr.Port, nil
}

// Start either connects to externally managed services (when cfg.NoDocker is
// true) or starts isolated Postgres and Neo4j Docker containers bound to free
// loopback ports, then verifies host-side readiness for both.
func Start(ctx context.Context, cfg Config) (*Stack, error) {
	runner := cfg.Runner
	if runner == nil {
		runner = execRunner{}
	}
	waitPG := cfg.WaitPostgresFn
	if waitPG == nil {
		waitPG = WaitPostgres
	}
	waitNeo := cfg.WaitNeo4jFn
	if waitNeo == nil {
		waitNeo = WaitNeo4j
	}
	readyTimeout := cfg.ReadyTimeout
	if readyTimeout <= 0 {
		readyTimeout = DefaultReadyTimeout
	}
	neoUser := cfg.Neo4jUser
	if neoUser == "" {
		neoUser = DefaultNeo4jUser
	}
	neoPass := cfg.Neo4jPassword
	if neoPass == "" {
		neoPass = DefaultNeo4jPassword
	}
	neoDB := cfg.Neo4jDatabase
	if neoDB == "" {
		neoDB = DefaultNeo4jDatabase
	}

	if cfg.NoDocker {
		if strings.TrimSpace(cfg.PostgresDSN) == "" {
			return nil, errors.New("stack: -postgres-dsn is required when -no-docker is set")
		}
		if strings.TrimSpace(cfg.Neo4jURI) == "" {
			return nil, errors.New("stack: -neo4j-uri is required when -no-docker is set")
		}
		st := &Stack{
			Endpoints: Endpoints{
				PostgresDSN:   cfg.PostgresDSN,
				Neo4jURI:      cfg.Neo4jURI,
				Neo4jUser:     neoUser,
				Neo4jPassword: neoPass,
				Neo4jDatabase: neoDB,
			},
			keep:   cfg.Keep,
			runner: runner,
		}
		if err := waitPG(ctx, st.Endpoints.PostgresDSN, readyTimeout); err != nil {
			return nil, err
		}
		if err := waitNeo(ctx, st.Endpoints.Neo4jURI, st.Endpoints.Neo4jUser, st.Endpoints.Neo4jPassword, readyTimeout); err != nil {
			return nil, err
		}
		return st, nil
	}

	pgImage := cfg.PostgresImage
	if pgImage == "" {
		pgImage = DefaultPostgresImage
	}
	neoImage := cfg.Neo4jImage
	if neoImage == "" {
		neoImage = DefaultNeo4jImage
	}

	pgPort, err := ReserveFreePort()
	if err != nil {
		return nil, err
	}
	boltPort, err := ReserveFreePort()
	if err != nil {
		return nil, err
	}
	httpPort, err := ReserveFreePort()
	if err != nil {
		return nil, err
	}

	suffix, err := randomHex(4)
	if err != nil {
		return nil, err
	}
	pid := os.Getpid()
	pgName := fmt.Sprintf("eshu-e2e-pg-%d-%s", pid, suffix)
	neoName := fmt.Sprintf("eshu-e2e-neo4j-%d-%s", pid, suffix)

	st := &Stack{
		Endpoints: Endpoints{
			PostgresDSN:   fmt.Sprintf("postgresql://%s:%s@127.0.0.1:%d/%s?sslmode=disable", DefaultPostgresUser, DefaultPostgresPassword, pgPort, DefaultPostgresDatabase),
			Neo4jURI:      fmt.Sprintf("bolt://127.0.0.1:%d", boltPort),
			Neo4jHTTPURL:  fmt.Sprintf("http://127.0.0.1:%d", httpPort),
			Neo4jUser:     neoUser,
			Neo4jPassword: neoPass,
			Neo4jDatabase: neoDB,
		},
		keep:   cfg.Keep,
		runner: runner,
	}

	cleanupOnErr := func() {
		if !st.keep {
			_ = st.Close(context.Background())
		}
	}

	if _, err := runner.Run(ctx, "docker",
		"run", "-d",
		"--name", pgName,
		"-p", fmt.Sprintf("127.0.0.1:%d:5432", pgPort),
		"-e", "POSTGRES_USER="+DefaultPostgresUser,
		"-e", "POSTGRES_PASSWORD="+DefaultPostgresPassword,
		"-e", "POSTGRES_DB="+DefaultPostgresDatabase,
		pgImage,
		"-c", "max_connections=200",
	); err != nil {
		return nil, fmt.Errorf("stack: start postgres container: %w", err)
	}
	st.Containers = append(st.Containers, pgName)

	if _, err := runner.Run(ctx, "docker",
		"run", "-d",
		"--name", neoName,
		"-p", fmt.Sprintf("127.0.0.1:%d:7687", boltPort),
		"-p", fmt.Sprintf("127.0.0.1:%d:7474", httpPort),
		"-e", fmt.Sprintf("NEO4J_AUTH=%s/%s", neoUser, neoPass),
		"-e", "NEO4J_server_memory_heap_initial__size=512m",
		"-e", "NEO4J_server_memory_heap_max__size=1G",
		"-e", "NEO4J_server_memory_pagecache_size=256m",
		neoImage,
	); err != nil {
		cleanupOnErr()
		return nil, fmt.Errorf("stack: start neo4j container: %w", err)
	}
	st.Containers = append(st.Containers, neoName)

	if err := waitPG(ctx, st.Endpoints.PostgresDSN, readyTimeout); err != nil {
		cleanupOnErr()
		return nil, err
	}
	if err := waitNeo(ctx, st.Endpoints.Neo4jURI, st.Endpoints.Neo4jUser, st.Endpoints.Neo4jPassword, readyTimeout); err != nil {
		cleanupOnErr()
		return nil, err
	}
	return st, nil
}

// Close removes any Docker containers started by Start unless Keep was enabled.
// Close is safe to call multiple times.
func (s *Stack) Close(ctx context.Context) error {
	if s == nil || s.keep || len(s.Containers) == 0 {
		return nil
	}
	var firstErr error
	s.closeOnce.Do(func() {
		for _, name := range s.Containers {
			if _, err := s.runner.Run(ctx, "docker", "rm", "-f", name); err != nil && firstErr == nil {
				firstErr = fmt.Errorf("stack: remove container %q: %w", name, err)
			}
		}
	})
	return firstErr
}

func randomHex(n int) (string, error) {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("stack: generate random suffix: %w", err)
	}
	return hex.EncodeToString(buf), nil
}
