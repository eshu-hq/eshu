// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package stack manages isolated Postgres and Neo4j backing services for the
// end-to-end integration runner.
//
// In Docker mode (the default), Start allocates free ephemeral loopback ports,
// launches uniquely named Postgres and Neo4j containers without depending on
// any external compose repository, proves host-side SQL and Bolt readiness,
// and tears down containers unconditionally in Close unless Keep is enabled.
//
// In external mode (NoDocker: true), Start validates caller-supplied DSN and
// Bolt credentials and verifies host-side readiness against the existing
// service containers.
package stack
