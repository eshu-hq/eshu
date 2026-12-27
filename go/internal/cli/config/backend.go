// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package config

import (
	"fmt"
	"strings"
)

// ConfigureDatabaseBackend persists the graph-backend selection behind
// `eshu config db <backend>` and returns the canonical backend name it wrote.
//
// rawBackend is trimmed and lower-cased first. Only "neo4j" is supported;
// three keys move together because the runtime reads all three --
// ESHU_GRAPH_BACKEND selects the driver while DEFAULT_DATABASE and
// ESHU_NEO4J_DATABASE name the database inside it -- so leaving any of them
// behind would point the CLI at one backend and the driver at another.
//
// An unsupported backend (including retired "nornicdb" / "nornic" values)
// returns an error stating that Neo4j is the only supported graph backend and
// writes nothing.
func ConfigureDatabaseBackend(rawBackend string) (string, error) {
	backend := strings.ToLower(strings.TrimSpace(rawBackend))
	switch backend {
	case "neo4j":
		if err := SetValue("ESHU_GRAPH_BACKEND", "neo4j"); err != nil {
			return "", err
		}
		if err := SetValue("DEFAULT_DATABASE", "neo4j"); err != nil {
			return "", err
		}
		if err := SetValue("ESHU_NEO4J_DATABASE", "neo4j"); err != nil {
			return "", err
		}
		return "neo4j", nil
	default:
		return "", fmt.Errorf("invalid backend: %s (neo4j is the only supported graph backend)", backend)
	}
}
