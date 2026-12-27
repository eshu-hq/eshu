// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package recorded loads canonical JSON parser fixtures recorded by the
// eshu-collector-git satellite binary (`record -file` and `record -tree`) and
// enforces SHA-256 source drift checks so core tests remain pure-Go
// (CGO_ENABLED=0) while staying pinned to authentic parser output.
package recorded
