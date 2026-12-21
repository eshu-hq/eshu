// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package call holds the code-call dispatcher: row extraction from parser
// file facts, generic resolution dispatch, explicit per-language resolver
// wiring, Python metaclass edge extraction (delegated to
// code/call/python), and the shared-intent rows and refresh-partition keys
// the code-call projection runner consumes (issue #6061, moved under #6609,
// nested by language under #6609's follow-up language-nesting decision).
//
// The entity-index substrate lives in code/call/shared, and each parser
// language's call resolver lives in its own leaf package under code/call
// (code/call/golang, code/call/java, code/call/javascript, and so on).
// languages.go wires each leaf's exported resolver list into
// codeCallLanguageResolvers under the language key(s) parser output uses;
// there is no init()-time registration left in this family. No leaf imports
// this package, and code/call/shared imports no leaf.
//
// The reducer tree imports this package as codecall. [materialization]
// (code/call/materialization, issue #6061) holds the handler
// (materialization.Handler),
// which calls ExtractAllRelationshipRowsWithIndex, BuildFileScopesByRepoID,
// BuildRefreshIntentsWithDeltaFileScopes, and BuildSharedIntentRows here and
// composes the result with the symbol-runtime builders that moved with it
// (materialization.BuildIntentRows). [projection] (code/call/projection)
// holds the code-call projection runner, which imports this package directly
// for PartitionKeyVersion, PayloadBool, the evidence-source constants, and
// AcceptanceScanLimit. External callers use codecall.ExtractRows and
// codecall.ExtractAllRelationshipRows directly (#6626).
//
// shared.EntityIndex is the shared substrate: the resolvers, the materialization
// helpers, and [materialization]'s handles_route, runs_in, invokes_cloud_action,
// and symbol-runtime builders all resolve code entities through it. It is built
// once per materialization pass by shared.BuildEntityIndex (or returned by
// ExtractAllRelationshipRowsWithIndex) and is read-only after construction;
// its language-specific fields stay unexported and are read through accessor
// methods so the invariant survives the package boundary.
//
// Delta contract (#10023): delta rows and refresh intents bind by caller
// file, and a usable delta scope holds exactly the changed paths, so a
// delta that changes only a callee's file neither retracts nor rewrites
// CALLS edges from unchanged caller files — the reader overlay loads
// definitions referenced by changed files and has no reverse caller read.
// Such an edge is repaired at the repository's next full generation (the
// reconcile sweep, ESHU_REPO_RECONCILE_INTERVAL_HOURS default 24 and off at
// 0, or an operator POST /api/v0/admin/reindex forcing the same full
// pass); there is no dedicated repair job, and the code-call reducer owns
// the re-emission. See README.md, "Callee changed, caller unchanged".
//
// Dependency rule: from the reducer tree this package imports code/call/shared
// and the code/call language leaves, plus the shared tier (contract, factload,
// factdecode, schemadecode, sharedintent, payloadcore); outside it, facts,
// codeprovenance, the SDK factschema, and the standard library. It never
// imports the parent reducer package. File names carry no family prefix: the
// directory already says code/call, so code_call_materialization_extract.go
// became extract.go and code_call_language_dart_resolver.go became
// dart/resolver.go under its language leaf.
package call
