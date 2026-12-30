// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ssmhost

import factsssm "github.com/eshu-hq/eshu/go/internal/contract/aws/ssmhost"

// HostStreamAssessment holds the typed decoded observations and stream
// freshness/coherence verdicts for one EC2 managed node without building
// Cypher graph write rows. Both ProjectHosts and downstream read/impact
// consumers share this assessment.
type HostStreamAssessment = factsssm.HostStreamAssessment

// AssessHosts aliases the Layer 0 per-host SSM stream assessment helper.
var AssessHosts = factsssm.AssessHosts
