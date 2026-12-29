// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package factload

import factloadcontract "github.com/eshu-hq/eshu/go/internal/contract/fact/load"

// WorkloadCandidateSignalKeys names the parsed_file_data keys that can feed
// workload-candidate signals in reducer.ExtractWorkloadCandidates.
var WorkloadCandidateSignalKeys = factloadcontract.WorkloadCandidateSignalKeys

// WorkloadCandidateArrayBucketKeys are the signal keys extraction reads as
// a list and counts only when it is non-empty.
var WorkloadCandidateArrayBucketKeys = factloadcontract.WorkloadCandidateArrayBucketKeys

// WorkloadCandidatePresenceKeys are the signal keys extraction counts when
// the value renders to a non-blank string other than the nil marker.
var WorkloadCandidatePresenceKeys = factloadcontract.WorkloadCandidatePresenceKeys

// WorkloadCandidateTokenKeys are the signal keys extraction counts only when
// the trimmed string value equals a known artifact type.
var WorkloadCandidateTokenKeys = factloadcontract.WorkloadCandidateTokenKeys

// WorkloadCandidateProbe is an optional fast path for loaders that can tell
// cheaply whether one scope generation may hold workload candidates, before
// anyone pays for the bulk fact load.
type WorkloadCandidateProbe = factloadcontract.WorkloadCandidateProbe
