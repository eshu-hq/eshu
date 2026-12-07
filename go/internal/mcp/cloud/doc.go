// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package cloudtools defines the MCP registrations for cloud inventory,
// cloud resource list/summary, DNS record readback, SSM host inventory, and
// runtime-drift reads.
//
// InventoryTools, RuntimeDriftTools, SSMHostInventoryTools, ResourceTools,
// and DNSRecordTools return fresh definitions in their canonical local order.
// The parent mcp package owns global registration order, route resolution,
// dispatch, authorization, response envelopes, and telemetry.
package cloudtools
