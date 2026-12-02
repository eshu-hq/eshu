// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package audit checks that a query read uses only the stores its
// capability declared in the capability matrix (the answering_stores field,
// #10880 acceptance criterion 1).
//
// Two checks share one classifier. A Recorder is a db.ReadStore that captures
// the exact SQL and bind arguments a production store issues, so a probe can
// drive a store through each gate and grant branch and Classify the result into
// store tokens; Undeclared compares them to the declaration. Census walks the
// non-test Go files under a directory and classifies every SQL string literal
// per package, so a package cannot read an undeclared store by not having a
// probe. The tests live in this package and read the real matrix.
//
// A GraphRecorder captures the Cypher a production graph store sends. Its Run
// and RunSingle methods match querycontract.GraphQuery, so it satisfies that
// port structurally, and ClassifyGraph attributes each read to StoreGraph.
// Content-store reads need no second recorder: the production content store
// reads Postgres through a db.ReadStore, so a Recorder under it captures the
// real statements and Classify attributes each one, which keeps a port method
// that reads no content table from being charged to content_search. Union
// merges the SQL and graph results for one declaration.
//
// A handler probe drives a production HTTP handler through one route with both
// recorders behind it and compares everything the route read to the capability
// declaration. Each route runs as an unscoped caller with no auth context and
// again under each scoped grant (a scoped token with repository and scope ids,
// one with scope ids only, and a browser session), because a grant can add a
// visibility read the unscoped caller skips. Each route runs once with the
// Recorder answering as an empty database does (OneRowClass: an EXISTS, a
// set_config or an ungrouped count gets its one row) and once with the graph
// answering one row, and runs again in the Found state when an EXISTS answered
// false, so the reads behind a found entity are audited too. A capability that declares only status_fixed (no
// Eshu store) is driven by a no-store probe instead, which fails on any
// recorded SQL or graph read in any of those states. A capability that
// declares only delegated (its handler dispatches other capabilities'
// read-only MCP tools in-process) joins that kind through its production
// constructor, and must also dispatch at least one inner request, each on a
// registered route and equal to what the MCP router builds for the tool. Each
// probed handler is wired with every port serve_router.go sets, and a guard
// test fails when a probe leaves one unset without a stated reason. A
// capability counts as probed only when its probes drive every route that
// serves it; a test derives those routes from the handler source and the
// matrix tools. The handler honesty test also takes every request shape it
// derives from each capability's MCP tool schemas (the router's probe
// arguments, each enum and boolean value, a later page, and each dropped
// property), replays it through the wired handlers in every auth state above,
// and audits the reads against the tool's capability, so a derived shape no
// hand-written probe drives (a repository name selector that falls back to the
// graph) cannot read an undeclared store unnoticed. Other argument values, a
// real cursor and the reads listed under the README's limits are not replayed.
// README.md holds the classifier, the waivers and the limits; PROBES.md holds
// the handler-probe, wiring, route coverage, tool replay and no-store detail.
//
// Query text is built at init from package variables and helper calls, and a
// fact kind often arrives only as a bind argument, so the recorded statement is
// the primary evidence and the source census is the floor. The classifier fails
// closed (a census fragment whose shape the gate cannot match but that names
// a store-bearing relation is unresolved rather than skipped unseen, save
// the README-noted non-first FROM-list-item escape): a fact_records
// read whose kind cannot be resolved, every statement
// shape it cannot parse, and a recorded write statement no mutationWrites pin
// names are reported as unresolved rather than dropped. A structural table
// (a lifecycle or authority join) is recorded in Used.Structural with no store
// token; a structuralAnswers entry promotes it to read_table:<table> for one
// capability, and UndeclaredFor is the one comparison that applies those
// promotions.
// ClassifyGraph fails closed the same way on a blank statement, an unterminated
// literal or comment, and a write clause sent through the read-only port. The
// census is a package-union floor and cannot attribute a read to one
// capability; see "Why the package-union floor is sufficient" in README.md
// for why that floor holds and which residuals it accepts (sibling masking
// and the non-first FROM-list-item admission escape).
package audit
