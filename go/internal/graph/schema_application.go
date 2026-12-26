// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package graph

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
)

// SchemaApplication describes the checked-in graph schema contract that a
// runtime expects to write against.
type SchemaApplication struct {
	// Backend is the graph schema dialect covered by this application.
	Backend SchemaBackend
	// Fingerprint is the stable digest of backend, ordered schema DDL, and the
	// graph write-identity contract.
	Fingerprint string
	// StatementCount records the number of DDL statements included in the digest.
	StatementCount int
	// CompatibleFingerprints lists older writer fingerprints that may safely
	// write against this latest applied schema.
	CompatibleFingerprints []string
}

// graphWriteIdentityContract records the canonical MERGE identities graph
// writers key on that no DDL statement describes. It is hashed into the schema
// fingerprint so a writer whose identity contract disagrees with the applied
// one is refused before it writes.
//
// Why the digest needs this at all. The fingerprint decides whether an older
// writer may write against the applied schema, and a writer is unsafe when its
// write identity disagrees with the current one, not only when its DDL does.
// Issue #6102 is the case that proved it: moving the canonical import-graph
// Module key from {name} to {name, lang} changes no DDL, so an old pod computed
// the same digest, was admitted during a rolling upgrade, and its name-only
// `MATCH (m:Module {name: row.module_name})` bound both the Go and the Python
// node -- attaching a Go file's IMPORTS edge to the Python module. The edge
// survives the rollout: the canonical refresh only deletes IMPORTS edges for
// the file paths a generation projects, so a file that never changes again
// keeps it.
//
// Adding a line here is a fence, not a note. Change a canonical writer's
// MERGE/MATCH identity, add the line, and give the resulting fingerprint no
// compatible predecessors in graphSchemaCompatibleFingerprints.
var graphWriteIdentityContract = []string{
	// Canonical import-graph Module (#6102, then #8168). See
	// canonicalNodeModuleUpsertCypher and canonicalNodeImportEdgeCypher in
	// go/internal/storage/cypher. #8168 moved the key from (name, lang) to the
	// single import_key property the module_import_key constraint covers. A
	// writer on the previous release MERGEs on (name, lang) and never sets
	// import_key, so after the migration it would mint a second node beside
	// each canonical one; the line change refuses it. Semantic Module
	// entities are unaffected: they MERGE on uid, which the uid uniqueness
	// constraint already records as DDL.
	"Module=import_key",
}

// graphWriteIdentityDigestSection separates the write-identity contract from
// the DDL statements inside the fingerprint digest, so an identity line can
// never be mistaken for a schema statement and so introducing the section moves
// the digest on its own.
const graphWriteIdentityDigestSection = "graph-write-identity-contract"

const (
	// graphSchemaNeo4jFingerprint is the current Neo4j schema digest. It covers
	// the graphWriteIdentityContract section as well as the DDL.
	graphSchemaNeo4jFingerprint = "1f5a65d4c9276ab09861e523da6fe3c23d0954288ea957c467e8c774f89cb009"
)

// graphSchemaPreModuleIdentityFingerprints maps a backend to the digest an
// older writer computes immediately before the #6102 Module (name, lang)
// identity cutover. PreModuleIdentitySchemaApplication reads it.
var graphSchemaPreModuleIdentityFingerprints = map[SchemaBackend]string{
	SchemaBackendNeo4j: graphSchemaNeo4jPreModuleIdentityFingerprint,
}

// SchemaApplicationForBackend returns the graph schema fingerprint and
// compatibility set for backend.
func SchemaApplicationForBackend(backend SchemaBackend) (SchemaApplication, error) {
	statements, err := SchemaStatementsForBackend(backend)
	if err != nil {
		return SchemaApplication{}, err
	}

	fingerprint := graphSchemaFingerprint(backend, statements, graphWriteIdentityContract)
	compatible := append([]string(nil), graphSchemaCompatibleFingerprints[backend][fingerprint]...)
	if compatible == nil {
		compatible = []string{}
	}
	return SchemaApplication{
		Backend:                backend,
		Fingerprint:            fingerprint,
		StatementCount:         len(statements),
		CompatibleFingerprints: compatible,
	}, nil
}

// graphSchemaFingerprint digests backend, the ordered DDL statements, and the
// write-identity contract into the value RequireCompatible compares. It takes
// the identity contract as an argument so a test can digest a historical
// contract without mutating package state.
func graphSchemaFingerprint(backend SchemaBackend, statements, identities []string) string {
	hasher := sha256.New()
	_, _ = hasher.Write([]byte(string(backend)))
	_, _ = hasher.Write([]byte{0})
	for _, statement := range statements {
		_, _ = hasher.Write([]byte(statement))
		_, _ = hasher.Write([]byte{0})
	}
	_, _ = hasher.Write([]byte(graphWriteIdentityDigestSection))
	_, _ = hasher.Write([]byte{0})
	for _, identity := range identities {
		_, _ = hasher.Write([]byte(identity))
		_, _ = hasher.Write([]byte{0})
	}
	return hex.EncodeToString(hasher.Sum(nil))
}

// PreModuleIdentitySchemaApplication returns the schema application an older
// writer computes immediately before the #6102 Module (name, lang) identity
// cutover: the fingerprint that writer expects, and the predecessors that
// schema admitted.
//
// It exists so the compatibility gate can prove -- against the real admission
// decision rather than a restatement of it -- that such a writer is refused
// once the cutover schema is applied. Intended for tests and static contract
// checks only, like MustSchemaApplicationForBackend.
func PreModuleIdentitySchemaApplication(backend SchemaBackend) (SchemaApplication, error) {
	statements, err := SchemaStatementsForBackend(backend)
	if err != nil {
		return SchemaApplication{}, err
	}
	fingerprint, ok := graphSchemaPreModuleIdentityFingerprints[backend]
	if !ok {
		return SchemaApplication{}, fmt.Errorf("no pre-module-identity fingerprint for backend %s", backend)
	}
	compatible := append([]string(nil), graphSchemaCompatibleFingerprints[backend][fingerprint]...)
	if compatible == nil {
		compatible = []string{}
	}
	return SchemaApplication{
		Backend:                backend,
		Fingerprint:            fingerprint,
		StatementCount:         len(statements),
		CompatibleFingerprints: compatible,
	}, nil
}

// MustSchemaApplicationForBackend returns the schema application or panics.
// It is intended only for package-level tests and static contract checks.
func MustSchemaApplicationForBackend(backend SchemaBackend) SchemaApplication {
	app, err := SchemaApplicationForBackend(backend)
	if err != nil {
		panic(fmt.Sprintf("graph schema application for %s: %v", backend, err))
	}
	return app
}
