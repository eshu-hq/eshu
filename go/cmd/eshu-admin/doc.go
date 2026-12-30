// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package main runs the eshu-admin binary: the Cobra-based administrative,
// repair, and component extension-host utility for Eshu core.
//
// User-facing query, discovery, analysis, onboarding, security-scan, and
// report CLI commands moved to the standalone eshu-hq/eshu-cli repository.
// The local runtime surface (embedded SQLite code graph, embedded Postgres,
// local-host supervisor, and the service launchers that drove them) was
// removed in the pure-Go core excision; run `eshu-api`,
// `eshu-mcp-server`, and `eshu-bootstrap-index` directly instead.
//
// The binary registers the `--database` persistent flag, `--version`/`-v`,
// and the retained core command surface:
//   - operator workflows registered at the top level
//     (`collector-failure|facts|initial-credential|nvd-baseline|reindex|reopen-setup|repository|reset-initial-credential|scope|tuning-report`),
//     with the same tree kept under a hidden `admin` alias so the old
//     `eshu-admin admin ...` paths keep working
//   - `status [--format text|json]`, the one-shot status report renderer
//     that used to ship as the standalone eshu-admin-status binary; it opens
//     Postgres through the runtime config helpers and prints the shared
//     status report
//   - local component extension-host and core admission/grant/conformance
//     commands (`component init collector|inspect|verify|install|conform|index verify|list|enable|disable|uninstall|export-instances|grant|revoke-grant|grants|inventory|diagnostics|extraction-readiness|schema-versions`)
//     including grant-gated manifest inspection, verification, and
//     fixture conformance with stable JSON output, classified errors, and
//     dry-run planning
//   - standard Cobra root plumbing (`version`, `help`, `completion`)
//
// Exit codes reflect the underlying Cobra command result or typed
// commandExitError code.
package main
