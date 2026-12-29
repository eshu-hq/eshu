// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package advisory selects winning vulnerability observations, derives CVSS
// severity provenance, evaluates source-wide advisory retractions, ranks OS
// deciding records, and groups fleet OS package and repository anchors.
//
// Multi-copy observations of the same (source, advisory_id) across ingestion
// windows elect the newest copy deterministically by source timestamp, live
// over retracted status, and fact ID tiebreak so older copies cannot mask a
// later withdrawal or score revision.
package advisory
