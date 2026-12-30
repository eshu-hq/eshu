// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package compound implements Phase 3 compound host risk detection
// inside DomainAWSRelationshipMaterialization (#12306).
//
// After Phase 1 canonical AWS relationship edges and Phase 2 EXPOSED_VIA /
// indirect exposure commit cleanly under readiness gating, CommitToxicCombinations
// reads bounded, indexed graph risk signals for EC2 hosts in the committed
// scope via [Writer], evaluates deterministic compound risk rules in
// [EvaluateHostSignals], and writes/retracts :ToxicCombinationFinding nodes and
// :INVOLVES_RESOURCE edges under EvidenceSource ("reducer/toxic-combination").
package compound
