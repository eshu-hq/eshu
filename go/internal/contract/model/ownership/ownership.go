// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ownership

// EdgeMetricKey identifies one telemetry bucket.
type EdgeMetricKey struct {
	ResourceType string
	MatchBasis   string
}

// DerivedOwnershipWriteResult reports edge counts by key.
type DerivedOwnershipWriteResult struct {
	Admitted        int
	EndpointMissing int
	AdmittedByKey   map[EdgeMetricKey]int
	MissingByKey    map[EdgeMetricKey]int
}
