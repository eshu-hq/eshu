// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package sandbox holds the process and container isolation primitives shared
// by Eshu's out-of-process extension hosts (collector and reducer).
//
// It owns four things and nothing else: environment construction
// (ScrubEnviron, KeepEnviron, ProcessEnv, OCIEnvArgs) so a host credential or
// stale trace variable never reaches an extension; bounded output capture
// (LimitedBuffer, EffectiveLimit) so an oversize stream fails closed with the
// observed size; digest-pinned, hardened `docker run` argument construction
// (OCIRunArgs: no network, read-only root, non-root user, all capabilities
// dropped, no new privileges); and process launch (RunProcess, DefaultOCIExec).
//
// The package imports only the standard library and eshu-sdk/otel, so any host
// can depend on it without pulling storage, workflow, or reducer packages. It
// carries no Postgres, Neo4j, or queue handle and never reads one.
package sandbox
