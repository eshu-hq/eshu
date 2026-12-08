// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package ssm indexes active AWS SSM host application and platform fact
// envelopes per EC2 managed node and joins coherent, fresh inventory streams
// against NVD CPE 2.3 affected-product records for supply-chain impact.
//
// Reads delegate decoding, tuple isolation, staleness, and conflict verdicts to
// go/internal/storage/postgres/facts/ssmhost without inspecting raw payloads
// directly. Conflicted, stale, tombstoned, or input_invalid host streams fail
// closed and never emit false vulnerability findings.
package ssm
