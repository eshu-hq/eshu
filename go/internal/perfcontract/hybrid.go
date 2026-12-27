// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package perfcontract

// hybridRetrievalThresholds binds the hybrid retrieval production-gate numbers to
// hybrid-retrieval-production-gate.md. The local-deterministic and production
// threshold pairs are encoded directly here as the single in-code source of
// truth, pinned to the published doc phrases by TestPerformanceContractMatchesDocs.
//
// All bars are classified as EnforcementOperatorGated because the in-tree
// searchbench harness has been retired and no longer runs as a hermetic CI gate.
func hybridRetrievalThresholds() []Threshold {
	const doc = DocHybridRetrieval
	return []Threshold{
		{Name: "local_min_recall", Doc: doc, Phrase: "| Min recall | 0.60 | 0.80 |", Token: "0.60", Value: 0.60, Unit: "ratio", Enforcement: EnforcementOperatorGated},
		{Name: "prod_min_recall", Doc: doc, Phrase: "| Min recall | 0.60 | 0.80 |", Token: "0.80", Value: 0.80, Unit: "ratio", Enforcement: EnforcementOperatorGated},
		{Name: "local_min_precision", Doc: doc, Phrase: "| Min precision | 0.50 | 0.70 |", Token: "0.50", Value: 0.50, Unit: "ratio", Enforcement: EnforcementOperatorGated},
		{Name: "prod_min_precision", Doc: doc, Phrase: "| Min precision | 0.50 | 0.70 |", Token: "0.70", Value: 0.70, Unit: "ratio", Enforcement: EnforcementOperatorGated},
		{Name: "local_min_ndcg", Doc: doc, Phrase: "| Min nDCG | 0.60 | 0.80 |", Token: "0.60", Value: 0.60, Unit: "ratio", Enforcement: EnforcementOperatorGated},
		{Name: "prod_min_ndcg", Doc: doc, Phrase: "| Min nDCG | 0.60 | 0.80 |", Token: "0.80", Value: 0.80, Unit: "ratio", Enforcement: EnforcementOperatorGated},
		{Name: "local_max_p95_ms", Doc: doc, Phrase: "| Max p95 latency | 50 ms | 150 ms |", Token: "50 ms", Value: 50, Unit: "ms", Enforcement: EnforcementOperatorGated},
		{Name: "prod_max_p95_ms", Doc: doc, Phrase: "| Max p95 latency | 50 ms | 150 ms |", Token: "150 ms", Value: 150, Unit: "ms", Enforcement: EnforcementOperatorGated},
		{Name: "local_min_vector_coverage", Doc: doc, Phrase: "| Min vector coverage | 0.95 | 0.98 |", Token: "0.95", Value: 0.95, Unit: "ratio", Enforcement: EnforcementOperatorGated},
		{Name: "prod_min_vector_coverage", Doc: doc, Phrase: "| Min vector coverage | 0.95 | 0.98 |", Token: "0.98", Value: 0.98, Unit: "ratio", Enforcement: EnforcementOperatorGated},
		{Name: "false_canonical_claims", Doc: doc, Phrase: "| False canonical claims | 0 | 0 |", Token: "0", Value: 0, Unit: "count", Enforcement: EnforcementOperatorGated},
	}
}
