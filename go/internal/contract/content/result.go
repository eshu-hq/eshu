// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package content

// Result reports the counts and fingerprint-change flag of one content-store
// projection write.
type Result struct {
	ScopeID             string
	GenerationID        string
	RecordCount         int
	EntityCount         int
	RepositoryRefCount  int
	DeletedCount        int
	FingerprintsChanged bool
}
