// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package search holds the Postgres stores behind Eshu's curated search
// documents and search-vector build: the active-document reader with its
// delta-overlay read path, the pending-scope listers, the document and
// vector projection-state stores, the document source loader, and the
// vector metadata and value stores with their fenced batch writes.
//
// The stores are thin SQL adapters over the db contracts leaf
// (db.ExecQueryer, db.Queryer, db.Executor). Document reads join the scope's
// active generation, and a delta-active scope resolves through the
// deltachain leaf so the overlay folds the verified lineage in SQL instead
// of loading base generations into memory. Vector scope state is a
// fence-and-CAS state machine: BeginBuilding takes a build fence,
// AdvanceDocumentCursor and FinalizeReady only land while scope, generation,
// embedding identity, projection revision, and fence all still match, so a
// stale builder can never publish over a newer build. The fenced batch
// writers revalidate that fence inside the write statement itself.
//
// This package was extracted from the postgres root package as a leaf: it
// imports only lower-layer packages (the db, deltachain, and array leaves,
// internal/pgshared helpers, search document contracts, and telemetry) and
// never the postgres root package; callers import this leaf directly. The
// nested search index retention leaf (search/index/retention) owns the BM25
// index tables' lifecycle and is a separate package.
package search
