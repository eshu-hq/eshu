// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package load

import "testing"

func TestWorkloadCandidateSignalKeysPartition(t *testing.T) {
	t.Parallel()

	total := len(WorkloadCandidateArrayBucketKeys) +
		len(WorkloadCandidatePresenceKeys) +
		len(WorkloadCandidateTokenKeys)
	if total != len(WorkloadCandidateSignalKeys) {
		t.Fatalf("partition size = %d, want %d", total, len(WorkloadCandidateSignalKeys))
	}
}
