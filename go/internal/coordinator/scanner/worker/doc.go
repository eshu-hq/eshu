// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package worker implements the pure derived running-image planner for
// scanner_worker collector instances. It groups bounded canonical running-image
// observation pages by immutable image digest and authorization boundary into
// deterministic workflow runs, work items, and scanner image targets without
// reading Postgres or calling network endpoints.
package worker
