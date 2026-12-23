// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package graphadapter implements [runner.GraphPort] over the production
// graph writers, Cypher retirement statement builders, and graph reader
// (#10822 S3).
//
// It exists as a leaf package under internal/reducer/retirement so the
// runner package stays cycle-free (internal/reducer cannot import
// storage/cypher transitively through runner) while cmd/reducer stays
// within its non-test file budget.
package graphadapter
