// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package advisory provides AdvisoryGroupWriter, which reconciles canonical
// AdvisoryGroup nodes and Repository-to-AdvisoryGroup AFFECTED_BY edges with
// conditional SET idempotency and empty-group cleanup.
package advisory
