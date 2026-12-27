// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package main runs the core eshu binary: the Cobra-based administrative,
// repair, component extension-host, local-host/graph supervisor, bootstrap
// indexing, and runtime-launcher utility for Eshu.
//
// User-facing query, discovery, analysis, onboarding, security-scan, and
// report CLI commands moved to the standalone eshu-hq/eshu-cli repository
// (#8874, #9671).
//
// The core binary registers root flags (`--database`, `--visual`, `--version`,
// `-v`) and the retained core command surface:
//   - admin/operator workflows (`admin collector-failure|facts|initial-credential|nvd-baseline|reindex|reopen-setup|repository|reset-initial-credential|scope|tuning-report`)
//   - local component extension-host and core admission/grant/conformance
//     commands (`component init collector|inspect|verify|install|conform|index verify|list|enable|disable|uninstall|export-instances|grant|revoke-grant|grants|inventory|diagnostics|extraction-readiness|schema-versions`)
//     including #8909 grant-gated manifest inspection, verification, and
//     fixture conformance with stable JSON output, classified errors, and
//     dry-run planning
//   - local graph sidecar and supervisor lifecycle (`graph logs|start|status|stop|upgrade`,
//     `watch` / `w`, hidden `local-host watch|mcp-stdio|handshake|session|bootstrap-index`), plus managed backend
//     installation (`install nornicdb`) with its pinned filesystem seam and
//     fail-closed source policy
//   - local SQLite code-graph utilities (`local index` over
//     `internal/storage/localgraph`, `local mcp` delegating stdio serving to
//     `eshu-mcp --transport stdio --local-sqlite`, and `local hooks
//     install|snippet` over `internal/localhooks`)
//   - core runtime and bootstrap launchers (`index` execing `eshu-bootstrap-index`,
//     `mcp start` attaching stdio/HTTP MCP transports to the active local owner
//     or execing `eshu-mcp-server`, `api start`, and `serve start` execing
//     `eshu-api`)
//   - standard Cobra root plumbing (`version`, `help`, `completion`)
//
// Its local-authoritative graph path acquires owner.lock, reclaims ownerless
// live Postgres only after PID, socket, and protocol probes agree, clears
// rebuildable local authoritative Postgres, graph, and filesystem-selector
// state, starts embedded NornicDB by default, allows external process mode
// only when ESHU_NORNICDB_RUNTIME=process is explicit, injects workspace-scoped
// Bolt credentials and CPU-count worker defaults into child services, keeps
// noisy child runtime logs in workspace log files by default while rendering a
// Bubble Tea known-work progress panel from the shared status store on
// terminals, and hands off to Go runtime binaries discovered through PATH.
// Exit codes reflect the underlying Cobra command result or typed
// commandExitError code.
package main
