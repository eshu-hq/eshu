// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package dns persists canonical :DNSRecord nodes and (:DNSRecord)-[:IN_ZONE|ROUTES_TO]->(:CloudResource)
// graph edges through storage/cypher's Executor seam (#12224).
//
// Writes follow node-then-edge batching with MATCH-MATCH-MERGE for edges so
// missing :CloudResource endpoints are never fabricated. Retractions anchor on
// indexed :DNSRecord properties (uid or scope_id) outside CALL { WITH d ... } so
// Neo4j plans NodeUniqueIndexSeek/NodeIndexSeek rather than scanning, and execute
// sequentially via autocommit Executor.Execute rather than ExecuteGroup.
package dns
