// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"

	"github.com/eshu-hq/eshu/go/internal/graph"
	runtimecfg "github.com/eshu-hq/eshu/go/internal/runtime"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
	cyphercanonicalwriter "github.com/eshu-hq/eshu/go/internal/storage/cypher/canonical/writer"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/infra/search"
	pgrel "github.com/eshu-hq/eshu/go/internal/storage/postgres/relationship"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// bootstrapCanonicalWriterConfig captures canonical writer tuning for the
// one-shot bootstrap path on Neo4j.
type bootstrapCanonicalWriterConfig struct {
	GraphBackend runtimecfg.GraphBackend
}

// configureBootstrapCanonicalWriter applies the canonical writer shape used
// during one-shot bootstrap indexing on Neo4j: row-scoped batched entity
// containment inside entity upserts.
func configureBootstrapCanonicalWriter(
	writer *cyphercanonicalwriter.CanonicalNodeWriter,
	config bootstrapCanonicalWriterConfig,
) *cyphercanonicalwriter.CanonicalNodeWriter {
	if writer == nil {
		return nil
	}
	writer = writer.WithEntityContainmentInEntityUpsert()
	if config.GraphBackend == runtimecfg.GraphBackendNeo4j {
		writer = writer.WithBatchedEntityContainmentInEntityUpsert()
	}
	return writer
}

// newBootstrapCanonicalNodeWriter builds the canonical writer with the #7245
// infra search key dialect resolved from the configured graph backend.
func newBootstrapCanonicalNodeWriter(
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

// bootstrapRetiredRepositoryObserver invalidates the
// deployable_unit_correlation reopen fingerprints of every repository the
// path-conflict retirement deleted (#8316), so a later maintenance pass
// re-opens the items that lost edges with the retired node.
func bootstrapRetiredRepositoryObserver(database bootstrapDB) sourcecypher.RetiredRepositoryObserver {
	fingerprints := pgrel.NewRelationshipStore(database)
	return func(ctx context.Context, repoIDs []string) error {
		_, err := fingerprints.InvalidateDeployableUnitReopenFingerprintsForRepos(ctx, repoIDs)
		return err
	}
}
