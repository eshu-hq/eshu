// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package deadclient bounds how long a PostgreSQL session keeps its locks
// after its client stops answering (#12610).
//
// A client whose host or network dies sends no TCP reset, so the server does
// not learn it is gone. idle_in_transaction_session_timeout does not cover the
// case where the client dies inside a pipeline, because PostgreSQL arms that
// timer only when it sends ReadyForQuery, which follows Sync. Bound therefore
// sets the session's TCP keepalive and user timeout settings as startup
// parameters: the server probes a silent client and ends the session, which
// releases every lock it holds.
//
// The bound does not catch a client that is alive but stuck: its kernel still
// answers the probes. It also has no effect on a Unix-domain socket, and a
// connection pooler between Eshu and PostgreSQL may reject the parameters; set
// ESHU_POSTGRES_DEAD_CLIENT_TIMEOUT=0 there.
package deadclient
