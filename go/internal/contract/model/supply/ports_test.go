// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package supply

import "testing"

// TestSupplyPortsPinContractLiterals pins the exact Layer 0 literals the
// storage adapters embed in SQL and payload keys, so a silent value drift
// between the contract and the Postgres readers fails here instead of in
// production.
func TestSupplyPortsPinContractLiterals(t *testing.T) {
	t.Parallel()

	if PayloadKeyFanOutOwed != "fanout_owed" {
		t.Fatalf("PayloadKeyFanOutOwed = %q, want %q", PayloadKeyFanOutOwed, "fanout_owed")
	}
	if FactKindFileReachabilityDigest != "reducer_file_reachability_digest" {
		t.Fatalf("FactKindFileReachabilityDigest = %q, want %q", FactKindFileReachabilityDigest, "reducer_file_reachability_digest")
	}
	if PayloadKeyFileReachabilityDigestFileIDs != "folded_file_ids" {
		t.Fatalf("PayloadKeyFileReachabilityDigestFileIDs = %q, want %q", PayloadKeyFileReachabilityDigestFileIDs, "folded_file_ids")
	}
	if FanOutStampSentinel != "*" {
		t.Fatalf("FanOutStampSentinel = %q, want %q", FanOutStampSentinel, "*")
	}
	if FanOutOriginCVEIDCap != 200 {
		t.Fatalf("FanOutOriginCVEIDCap = %d, want 200", FanOutOriginCVEIDCap)
	}
	if TriggerReasonSuppression != "suppression" {
		t.Fatalf("TriggerReasonSuppression = %q, want %q", TriggerReasonSuppression, "suppression")
	}
	if GoEvidenceCauseLockTimeout != "lock_timeout" {
		t.Fatalf("GoEvidenceCauseLockTimeout = %q, want %q", GoEvidenceCauseLockTimeout, "lock_timeout")
	}
	if SecurityAlertScopePrefix != "security_alert" {
		t.Fatalf("SecurityAlertScopePrefix = %q, want %q", SecurityAlertScopePrefix, "security_alert")
	}
	if SupplyChainImpactWriteSupersededFailureClass != "supply_chain_impact_write_superseded" {
		t.Fatalf("SupplyChainImpactWriteSupersededFailureClass = %q", SupplyChainImpactWriteSupersededFailureClass)
	}
	if ManifestGenerationActive != "active" {
		t.Fatalf("ManifestGenerationActive = %q, want %q", ManifestGenerationActive, "active")
	}
	if FanOutEnqueued != "enqueued" {
		t.Fatalf("FanOutEnqueued = %q, want %q", FanOutEnqueued, "enqueued")
	}
	if SupplyChainImpactPossiblyAffected != "possibly_affected" {
		t.Fatalf("SupplyChainImpactPossiblyAffected = %q, want %q", SupplyChainImpactPossiblyAffected, "possibly_affected")
	}
	if PayloadKeyTrigger != "trigger" {
		t.Fatalf("PayloadKeyTrigger = %q, want %q", PayloadKeyTrigger, "trigger")
	}
}
