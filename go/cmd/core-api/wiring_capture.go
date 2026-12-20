// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"fmt"
	"log/slog"

	neo4jdriver "github.com/neo4j/neo4j-go-driver/v5/neo4j"

	"github.com/eshu-hq/eshu/go/internal/graph/capture"
	"github.com/eshu-hq/eshu/go/internal/query"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// openCoreCapture starts differential capture (#6782) under the "api" name,
// the name eshu-local-api records under, so the golden corpus gate reads one
// API recording whichever shell served the queries. It returns a nil session
// when capture is off and fails when the flag is set without a directory.
// An enabled session is bounded in memory and on disk, and
// capture.OpenWithLogger logs a startup warning through logger naming the
// directory and byte cap (#12106), so this long-running shell never records
// statement parameters silently.
func openCoreCapture(getenv func(string) string, logger *slog.Logger) (*capture.Session, error) {
	session, err := capture.OpenWithLogger(getenv, "api", logger)
	if err != nil {
		return nil, fmt.Errorf("open differential capture: %w", err)
	}
	return session, nil
}

// closeCoreCapture closes the capture session. Records stream to disk as
// statements execute, so a failure here only surfaces a stashed streaming
// error; it is logged rather than failing shutdown.
func closeCoreCapture(session *capture.Session, logger *slog.Logger) {
	if err := session.Close(); err != nil {
		logger.Error("differential capture close failed",
			telemetry.EventAttr("runtime.shutdown.failed"), slog.String("error", err.Error()))
	}
}

// newCoreGraphReader builds the graph read seam every core query handler
// shares, decorated with differential capture when a session is open. With a
// nil session it is the plain Neo4j reader.
func newCoreGraphReader(
	driver neo4jdriver.DriverWithContext,
	database string,
	logger *slog.Logger,
	instruments *telemetry.Instruments,
	session *capture.Session,
) query.GraphQuery {
	return session.ReaderIfConfigured(query.NewNeo4jReader(
		driver,
		database,
		query.WithNeo4jReaderObservability(logger, instruments),
	))
}
