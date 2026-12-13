// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package readmodel defines MCP tool schemas and internal HTTP request
// routing for the supply-chain advisory catalog/detail parity tools and the
// migration 497 supply-chain read-model browse tools:
//   - list_advisories -> GET /api/v0/supply-chain/advisories
//   - get_vulnerability_detail -> GET /api/v0/supply-chain/vulnerabilities/{advisory_id}
//   - list_sbom_components -> GET /api/v0/supply-chain/sbom-components
//   - list_code_scanning_alerts -> GET /api/v0/supply-chain/code-scanning/alerts
//   - list_secret_scanning_alerts -> GET /api/v0/supply-chain/secret-scanning/alerts
package readmodel
