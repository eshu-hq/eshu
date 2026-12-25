// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package eshulocal implements the filesystem contract for the local Eshu
// service.
//
// It owns workspace-root resolution, workspace-id derivation, the on-disk
// ${ESHU_HOME}/local/workspaces/<id>/ layout, the owner.lock flock protocol,
// and the owner.json record. It also owns embedded Postgres startup recovery:
// after owner.lock is held, StartEmbeddedPostgres can stop an ownerless live
// postmaster.pid only when PID, socket, and Postgres protocol probes agree, and
// fails closed with ErrIncompatiblePostgresVersion before starting PostgreSQL
// 18 if an existing data directory has PG_VERSION != 18.
// Health probes dial "tcp://" endpoints over TCP and legacy Unix socket paths
// over "unix". v2 writes its redacted log tail to LogsDir/postgres.log at
// Close time; the live log stays in the runtime workdir.
// The layout, ID algorithm, and single-service rules are defined by
// docs/public/reference/local-data-root-spec.md and
// docs/public/reference/local-host-lifecycle.md.
package eshulocal
