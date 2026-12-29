// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package webhook holds the provider-neutral trigger DTOs shared by the
// webhook intake API, the git-host collector, and the Postgres trigger
// stores.
//
// Provider signature verification and payload normalization live in the
// extracted webhook listener satellite, which submits normalized triggers
// to core over the intake API (internal/workflow/webhook/intake). This package
// deliberately stops before persistence or queue handoff: Trigger
// describes a repository-refresh decision, IncidentFreshnessTrigger an
// incident-source refresh decision, and ActionsTrigger a bounded workflow
// wake-up identity. Stored variants add the durable status fields owned
// by storage implementations. A verified webhook is a wake-up signal for
// normal collection, not graph truth.
package webhook
