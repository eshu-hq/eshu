// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"github.com/eshu-hq/eshu/go/internal/graph"
	runtimecfg "github.com/eshu-hq/eshu/go/internal/runtime"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
	cyphercanonicalwriter "github.com/eshu-hq/eshu/go/internal/storage/cypher/canonical/writer"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/infra/search"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// ingesterCanonicalWriterConfig captures canonical writer tuning for Neo4j.
type ingesterCanonicalWriterConfig struct {
	GraphBackend    runtimecfg.GraphBackend
	EntityBatchSize int
}

// configureIngesterCanonicalWriter applies the Neo4j canonical writer shape:
// row-scoped batched entity containment inside entity upserts.
func configureIngesterCanonicalWriter(
	writer *cyphercanonicalwriter.CanonicalNodeWriter,
	config ingesterCanonicalWriterConfig,
) *cyphercanonicalwriter.CanonicalNodeWriter {
	if writer == nil {
		return nil
	}
	writer = writer.WithEntityContainmentInEntityUpsert()
	if config.EntityBatchSize > 0 {
		writer = writer.WithEntityBatchSize(config.EntityBatchSize)
	}
	if config.GraphBackend == runtimecfg.GraphBackendNeo4j {
		writer = writer.WithBatchedEntityContainmentInEntityUpsert()
	}
	return writer
}

// newIngesterCanonicalNodeWriter builds the canonical writer with the #7245
// infra search key dialect resolved from the configured graph backend.
func newIngesterCanonicalNodeWriter(
	executor sourcecypher.Executor,
	graphBackend runtimecfg.GraphBackend,
	batchSize int,
	instruments *telemetry.Instruments,
) (*cyphercanonicalwriter.CanonicalNodeWriter, error) {
	searchKey, err := search.DialectForBackend(graph.SchemaBackend(graphBackend))
	if err != nil {
		return nil, err
	}
	return cyphercanonicalwriter.NewCanonicalNodeWriterWithDialect(executor, batchSize, instruments, searchKey), nil
}
