// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package repo

import "testing"

func TestCrossRepoContracts(t *testing.T) {
	if len(ProducerDeadLetteredFailureClasses()) != 2 {
		t.Fatal("expected 2 dead-lettered classes")
	}
	if len(ProducerMissingFailureClasses()) != 2 {
		t.Fatal("expected 2 missing classes")
	}
	if domains := OwnGateConsumerDomains[string](); len(domains) != 2 {
		t.Fatalf("OwnGateConsumerDomains = %v", domains)
	}
}
