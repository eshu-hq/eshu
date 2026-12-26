// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localsupervisor

import "time"

// How long the supervisor waits on a local graph backend, plus the settings
// that decide where health probes connect and which database name child
// services open. graph.go, host.go, and lifecycle.go read from here.
const (
	// GraphHealthTimeout bounds one health probe: the HTTP GET /health request,
	// and separately the Bolt dial plus its handshake reply. A probe that
	// overruns it counts as unhealthy. It is a per-attempt bound, not a
	// readiness budget — stop retries probes against its own deadline.
	GraphHealthTimeout = 1 * time.Second

	// GraphShutdownTimeout bounds one backend stop. StopManagedGraph gives the
	// in-process shutdown hook, or a SIGTERMed child, this long before killing
	// it; stopping a backend recorded by another owner waits this long for it to
	// stop answering health probes; and `eshu graph stop` reuses it as the
	// deadline for the owner, or its backend, to go away before reporting that
	// it did not stop.
	GraphShutdownTimeout = 10 * time.Second

	// localGraphBindAddress is the loopback address health probes fall back to
	// when an owner record carries no address.
	localGraphBindAddress = "127.0.0.1"

	// localGraphDefaultUsername is the fallback username used when an owner
	// record carries a password but no username.
	localGraphDefaultUsername = "neo4j"

	// GraphDatabaseName is the canonical Neo4j database name the supervisor
	// hands to child services as ESHU_NEO4J_DATABASE, NEO4J_DATABASE, and
	// DEFAULT_DATABASE when a managed graph record supplies connection details.
	GraphDatabaseName = "neo4j"
)
