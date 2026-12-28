// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package projector canonical.go defines the canonical graph materialization
// types used to project labeled Neo4j nodes from fact envelopes. These types
// replace SourceLocalRecord as the projector's Neo4j write output.
package canonical

import (
	"strings"

	contractcanonical "github.com/eshu-hq/eshu/go/internal/contract/canonical"
)

// CanonicalMaterialization holds all canonical node and edge writes for one
// repository projection. Built from the same facts that produce content store
// writes. Written to Neo4j in strict phase order by CanonicalNodeWriter.
type CanonicalMaterialization = contractcanonical.CanonicalMaterialization

// FileIntentSummary carries the file-fact counts a build observed, so a
// downstream stage that only sees the materialization can still tell why it
// carries zero File rows. LiveFileFacts counts non-tombstone file facts;
// TombstonedFileFacts counts tombstone file facts. Both count input facts,
// not projected rows: quarantined or otherwise dropped live facts still
// count as live here (the drop is visible through the quarantine
// dead-letters, and the builder-level guard names them).
type FileIntentSummary = contractcanonical.FileIntentSummary

// RepositoryRow carries the canonical properties for a Repository node.
type RepositoryRow = contractcanonical.RepositoryRow

// DirectoryRow carries the canonical properties for a Directory node.
// Directories are ordered root-first by Depth so parent nodes exist before
// children during ordered writes.
type DirectoryRow = contractcanonical.DirectoryRow

// FileRow carries the canonical properties for a File node.
type FileRow = contractcanonical.FileRow

// EntityRow carries the canonical properties for a labeled entity node.
// The Label field determines the Neo4j node label (Function, Class, etc.).
type EntityRow = contractcanonical.EntityRow

// ModuleRow carries the canonical properties for a Module node.
//
// Name and Language together are the node's identity. A Go `time` and a Python
// `time` are unrelated modules that happen to share a name, so they are two
// nodes; two repositories importing the same Go `time` still share one node,
// which is the cross-repository dependency link the graph exists to provide.
// Language is deliberately part of the key rather than a first-writer-wins
// property: keying on Name alone produced one global node per name whose
// language was decided by projection batch order.
//
// An empty Language is a value, not a wildcard. A module discovered only from
// files whose language could not be determined gets its own node, one whose
// `lang` property is the empty string, and it never merges into a languaged
// one. That bounds the unknown-language case to at most one extra node per
// module name.
type ModuleRow = contractcanonical.ModuleRow

// ImportRow captures one File -> Module IMPORTS edge.
//
// ModuleLanguage is the importing file's language, and it is what resolves the
// edge's target to the right Module node now that Module identity is
// (name, language). Without it the edge statement would match every same-named
// module and attach the file to all of them.
type ImportRow = contractcanonical.ImportRow

// ParameterRow captures one Function -> Parameter HAS_PARAMETER edge.
type ParameterRow = contractcanonical.ParameterRow

// ClassMemberRow captures one Class -> Function CONTAINS edge.
type ClassMemberRow = contractcanonical.ClassMemberRow

// NestedFunctionRow captures one Function -> Function CONTAINS edge
// for nested/inner function declarations.
type NestedFunctionRow = contractcanonical.NestedFunctionRow

// entityTypeLabelMap maps content store entity_type strings to their canonical
// Neo4j node labels. Every label listed here must have corresponding schema
// support in graph/schema.go, either a constraint or an intentional index.
//
// A content-entity label with no entry here is silently skipped by
// extractEntities (the fact is written, the graph node never appears; issue
// #5531). When a bucket in content/shape's contentEntityBuckets is meant to
// reach the graph, register its label here too;
// go/internal/content/shape/bucket_sync_gate_test.go (CI gate
// content-entity-bucket-sync) checks contentEntityBuckets and this map stay in
// sync, except for a small, commented ledger (knownMissingProjectorLabels in
// that test file) of labels that are deliberately content-store-only.
//
// TerraformBlock, the CloudFormation extended labels, and PagerDutyDeclaration
// were on that ledger and now reach the graph (#5954), so they are registered
// below and removed from it.
//
// Register the entity_type key, not the bucket name. They diverge:
// cloudformation_cross_stack_imports/exports are the BUCKETS, while the
// entity_type the parser emits is cloudformation_import/export
// (go/internal/query/entity_content_types.go is the authority). A key derived
// from the bucket name compiles, passes the sync gate, and still drops every
// row — the same silent-skip this issue exists to close.
// entityTypeLabelValues is the reverse set of entityTypeLabelMap — every
// distinct Neo4j label that appears as a value. Initialised at package init
// so that EntityTypeLabel can recognise PascalCase inputs from the parser.
// EntityTypeLabel aliases the Layer 0 contract.
var EntityTypeLabel = contractcanonical.EntityTypeLabel

// EntityTypeLabelMap aliases the Layer 0 contract.
var EntityTypeLabelMap = contractcanonical.EntityTypeLabelMap

// DiscardsIncomingEntityID aliases the Layer 0 contract.
var DiscardsIncomingEntityID = contractcanonical.DiscardsIncomingEntityID

// javaSourcePackage places one file in its Java package for package-level
// import cycles (#7349); it fills ImportRow.SourcePackage above. Only Java
// files are placed: every other language keeps an empty package; each lift
// owns its own mapping (Go: #7347, TS/JS: #7348). It lives here rather than
// import_extract.go to keep that file under the 500-line cap.
//
// The file-level package_name the Java parser writes wins: it is the
// package_declaration of exactly this file. Java function items carry no
// package, so there is no bucket fallback: anything else -- no key, a
// non-string value, a file in the default package -- is unknown, never a
// guess: an invented package would collapse the wrong files together.
func javaSourcePackage(file parsedFileRef) string {
	if strings.ToLower(strings.TrimSpace(file.Language)) != "java" {
		return ""
	}
	if file.ParsedFileData == nil {
		return ""
	}
	pkg, _ := file.ParsedFileData["package_name"].(string)
	return strings.TrimSpace(pkg)
}
