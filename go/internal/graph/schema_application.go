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
	// graphSchemaNeo4jFingerprint and graphSchemaNornicDBFingerprint are the
	// current schema digests. They cover the graphWriteIdentityContract section
	// as well as the DDL.
	//
	// The current values are the #8168 Module import_key cutover (the
	// module_import_key constraint plus the Module=import_key identity line)
	// with the additive #5385 T4 endpoint_repo_id index on top, plus the
	// additive #8659 file_repo_id and parameter_path indexes: file_repo_id
	// backs the retirement G5f File retract's repo anchor on both
	// backends, parameter_path backs the G5p Parameter prefix seek on
	// Neo4j only (NornicDB keeps its existing nornicdb_parameter_path_lookup
	// for the same label and property), plus the #8816 RuntimeDeclaration
	// identity constraint, its (runtime, version_major) index and the
	// NornicDB repo_id lookup, which back a new reducer domain and touch no
	// existing label. The index bumps change no MERGE or MATCH identity of an
	// existing label. The bump as a whole is NOT additive, and it
	// deliberately lists no compatible predecessors (see
	// graphSchemaCompatibleFingerprints): a writer on the previous release
	// MERGEs Module on (name, lang) and never sets import_key, so it would
	// mint a second node beside every canonical one. It must stop before
	// writing, not write a graph an operator then has to repair.
	//
	// On top of that stack rides the #10411 advisory_group_id constraint,
	// additive in the #8816/#9558 shape: it backs a new reducer domain and
	// touches no existing label, so its immediate predecessor stays
	// compatible (see graphSchemaNeo4jPreAdvisoryGroupFingerprint below).
	//
	// On NornicDB only, #11535 retires the nornicdb_<t>_uid_lookup indexes on
	// top of the #10411 tip: one uid uniqueness constraint per (label, uid)
	// plus DROP INDEX guards for the retired names. No writer MERGE or MATCH
	// identity changes — writers never emit DDL and MERGE on uid, which the
	// constraint still backs — so the pre-#11535 tip stays the single
	// compatible predecessor (see graphSchemaNornicDBPre11535Fingerprint
	// below). The DDL itself is 1.5.x-gated: on pre-1.5 NornicDB the
	// constraint creates no backing index, so the new statement list must
	// only ever execute against a 1.5.x backend (rollout keeps the backend
	// pin and this dialect in lockstep).
	//
	// The previous values (graphSchemaNeo4jPreModuleImportKeyFingerprint in
	// schema_predecessors.go) were the #6102 (name, lang) cutover plus the
	// additive index bumps after it: #6541 directory_repo_id, #6793
	// tf_module/tf_output evidence_source, the Neo4j-only #7057 uid indexes,
	// the #7095/#7097 constraint retirements, #7675, and the Neo4j-only #7245
	// infra_search_key_ft index.
	// On top of that stack rides #12221 (workload_instance_evidence_source),
	// #12224 (DNSRecord uid constraint and dns_record_scope_id index), #12315
	// (cloud_resource_name), #12305 (IAMWildcardScope uid constraint and
	// iam_wildcard_scope_scope_id index), #12222 (cloud_resource_owning_repo_id
	// plus DNSRecord lookup indexes), #12306 (ToxicCombinationFinding uid
	// constraint + scope/account/severity/host_uid indexes + SSMHost instance_id
	// indexes), #12405 (CloudSecurityFinding uid constraint + lookup/retract
	// indexes), and #12417 (CloudSecurityFinding finding_type + cve_id indexes)
	// additive schema updates on both dialects: none changes existing
	// MERGE/MATCH identity, so each immediate pre-bump tip remains a compatible
	// predecessor (see schema_predecessors.go). #12231 adds the eight live
	// Kubernetes topology uid constraints and their cluster_id indexes on top
	// of #12405, and #12417 adds finding_type and cve_id indexes on
	// CloudSecurityFinding on top of #12231; #12236, #12462, #12455, #12550, the #12258
	// supply-chain graph id constraints and repository_id indexes, the #12263
	// work item and documentation graph, the #12855 CloudSecurityFinding
	// time/actor/sample indexes, and the #12857 finding_arn/finding_id indexes
	// follow (schema_predecessors.go).
	graphSchemaNeo4jFingerprint    = "a31e9b6c910596e554d8d176c1ce56b3f65acf545217a1431c755793f477192c"
	graphSchemaNornicDBFingerprint = "88a734c54b11de0bb88192129dcad9f8202cb621719dc9bea22a9ec5a985ac4f"
)

// graphSchemaPreModuleIdentityFingerprints maps a backend to the digest an
// older writer computes immediately before the #6102 Module (name, lang)
// identity cutover. PreModuleIdentitySchemaApplication reads it.
var graphSchemaPreModuleIdentityFingerprints = map[SchemaBackend]string{
	SchemaBackendNeo4j:    graphSchemaNeo4jPreModuleIdentityFingerprint,
	SchemaBackendNornicDB: graphSchemaNornicDBPreModuleIdentityFingerprint,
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
