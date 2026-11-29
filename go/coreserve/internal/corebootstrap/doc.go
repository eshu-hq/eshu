// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Command corebootstrap applies core's Postgres schema bootstrap to a
// disposable database, so go/coreserve's DSN-gated live consumer tests run
// against the schema the go.mod-pinned parent commit ships.
//
// It lives in the nested go/coreserve module on purpose: building it there
// resolves github.com/eshu-hq/eshu/go at the version go/coreserve/go.mod
// pins, not at the checkout's working tree, which is the version eshu-api
// consumes. It reads ESHU_POSTGRES_DSN, refuses to run without the
// -disposable flag, opens the database through the pgx driver, and calls
// postgres.ApplyBootstrap with a postgres.SQLDB adapter, the same Postgres
// entry core's bootstrap-data-plane binary uses. On success it prints one
// line naming the parent version linked into the binary.
//
// scripts/run-coreserve-live-consumer.sh is the only intended caller; it
// points ESHU_POSTGRES_DSN at a fresh database on an owned, throwaway
// PostgreSQL container.
package main
