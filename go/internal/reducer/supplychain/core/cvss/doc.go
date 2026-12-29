// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package cvss re-exports the canonical CVSS contract
// (go/internal/contract/model/supply/cvss) under its historic import path so
// existing reducer callers keep compiling unchanged. New code should import
// the contract package directly; this package adds no behavior and owns no
// tables.
package cvss
