// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package stack

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib" // pgx stdlib driver for host-side readiness checks
	"github.com/neo4j/neo4j-go-driver/v5/neo4j"
)

// DefaultReadyTimeout bounds how long host-side readiness probes wait before
// failing closed.
const DefaultReadyTimeout = 2 * time.Minute

// WaitPostgres polls dsn from the host until SELECT 1 succeeds or timeout
// expires.
func WaitPostgres(ctx context.Context, dsn string, timeout time.Duration) error {
	if timeout <= 0 {
		timeout = DefaultReadyTimeout
	}
	deadline := time.Now().Add(timeout)
	var lastErr error
	for {
		err := probePostgresOnce(ctx, dsn)
		if err == nil {
			return nil
		}
		lastErr = err
		if !time.Now().Before(deadline) {
			return fmt.Errorf("stack: postgres not ready after %s: %w", timeout, lastErr)
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("stack: postgres readiness cancelled: %w", ctx.Err())
		case <-time.After(500 * time.Millisecond):
		}
	}
}

func probePostgresOnce(ctx context.Context, dsn string) error {
	probeCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	db, err := sql.Open("pgx", dsn)
	if err != nil {
		return fmt.Errorf("stack: open postgres connection: %w", err)
	}
	defer func() { _ = db.Close() }()

	var one int
	if err := db.QueryRowContext(probeCtx, "SELECT 1").Scan(&one); err != nil {
		return fmt.Errorf("stack: query postgres readiness: %w", err)
	}
	if one != 1 {
		return fmt.Errorf("unexpected SELECT 1 result: %d", one)
	}
	return nil
}

// WaitNeo4j polls uri over Bolt from the host until VerifyConnectivity succeeds
// or timeout expires.
func WaitNeo4j(ctx context.Context, uri, user, password string, timeout time.Duration) error {
	if timeout <= 0 {
		timeout = DefaultReadyTimeout
	}
	deadline := time.Now().Add(timeout)
	var lastErr error
	for {
		err := probeNeo4jOnce(ctx, uri, user, password)
		if err == nil {
			return nil
		}
		lastErr = err
		if !time.Now().Before(deadline) {
			return fmt.Errorf("stack: neo4j not ready at %s after %s: %w", uri, timeout, lastErr)
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("stack: neo4j readiness cancelled: %w", ctx.Err())
		case <-time.After(1 * time.Second):
		}
	}
}

func probeNeo4jOnce(ctx context.Context, uri, user, password string) error {
	probeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	driver, err := neo4j.NewDriverWithContext(uri, neo4j.BasicAuth(user, password, ""))
	if err != nil {
		return fmt.Errorf("stack: open neo4j driver: %w", err)
	}
	defer func() { _ = driver.Close(context.Background()) }()

	if err := driver.VerifyConnectivity(probeCtx); err != nil {
		return fmt.Errorf("stack: verify neo4j connectivity: %w", err)
	}
	return nil
}

// WaitHTTP polls url until it returns a 2xx HTTP status or timeout expires.
func WaitHTTP(ctx context.Context, url string, timeout time.Duration) error {
	if timeout <= 0 {
		timeout = 45 * time.Second
	}
	client := &http.Client{Timeout: 3 * time.Second}
	deadline := time.Now().Add(timeout)
	var lastErr error
	for {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return fmt.Errorf("stack: build readiness request %q: %w", url, err)
		}
		resp, err := client.Do(req)
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode >= 200 && resp.StatusCode < 300 {
				return nil
			}
			lastErr = fmt.Errorf("HTTP %d", resp.StatusCode)
		} else {
			lastErr = err
		}
		if !time.Now().Before(deadline) {
			return fmt.Errorf("stack: %s not ready after %s: %w", url, timeout, lastErr)
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("stack: readiness wait for %s cancelled: %w", url, ctx.Err())
		case <-time.After(500 * time.Millisecond):
		}
	}
}
