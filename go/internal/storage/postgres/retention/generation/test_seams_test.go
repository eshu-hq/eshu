// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package generation_test

import (
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/aws/drift"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/retention/generation"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/retention/statements"
)

// Test-only bindings from root live-test names to the exported leaf seams in
// retention/generation, retention/statements, and aws/drift. Never duplicate
// shipped SQL here.
const (
	generationRetentionCandidateQuery                          = statements.CandidateQuery
	generationRetentionTargetedCandidateQuery                  = statements.TargetedCandidateLock
	generationRetentionRowCountsQuery                          = generation.RowCountsQuery
	insertGenerationRetentionEventQuery                        = generation.InsertGenerationRetentionEventQuery
	deleteSharedProjectionIntentsForGenerationsQuery           = generation.DeleteSharedProjectionIntentsForGenerationsQuery
	deleteSharedProjectionUnroutableIntentsForGenerationsQuery = generation.DeleteSharedProjectionUnroutableIntentsForGenerationsQuery
	pruneContentFileReferencesForGenerationsQuery              = generation.PruneContentFileReferencesForGenerationsQuery
	pruneContentEntitiesForGenerationsQuery                    = generation.PruneContentEntitiesForGenerationsQuery
	pruneContentFilesForGenerationsQuery                       = generation.PruneContentFilesForGenerationsQuery
	deleteScopeGenerationsForRetentionQuery                    = generation.DeleteScopeGenerationsForRetentionQuery
	generationRetentionChunkPageQuery                          = generation.ChunkPageQuery
	generationRetentionChunkDeleteFactsQuery                   = generation.ChunkDeleteFactsQuery
	generationRetentionChunkDeleteSupportsQuery                = statements.SupportsPredrainDelete
	generationRetentionChunkPruneFilesQuery                    = generation.ChunkPruneFilesQuery
	generationRetentionChunkPruneEntitiesQuery                 = generation.ChunkPruneEntitiesQuery
	generationRetentionChunkDeleteMirrorOrphansQuery           = generation.ChunkDeleteMirrorOrphansQuery
	generationRetentionKeyIndexesQuery                         = generation.KeyIndexesQuery
	generationRetentionWorkMemStatement                        = generation.WorkMemStatement
	listActiveReplatformingScopesSQL                           = drift.ListActiveReplatformingScopesSQL
	listScopedActiveReplatformingScopesSQL                     = drift.ListScopedActiveReplatformingScopesSQL
)

var (
	generationRetentionChunkPredrainReadQuery       = generation.ChunkPredrainReadQuery
	generationRetentionChunkPredrainLockQuery       = generation.ChunkPredrainLockQuery
	generationRetentionChunkPredrainFailedLockQuery = generation.ChunkPredrainFailedLockQuery
	retentionHashID                                 = generation.RetentionHashID
	execRowsAffected                                = generation.ExecRowsAffected
)
