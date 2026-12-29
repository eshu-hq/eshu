// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ownership

import (
	"testing"
)

func TestLayer0OwnershipContract(t *testing.T) {
	k := EdgeMetricKey{ResourceType: "aws_instance", MatchBasis: "exact"}
	if k.ResourceType == "" {
		t.Fatalf("EdgeMetricKey must carry fields")
	}
	r := DerivedOwnershipWriteResult{Admitted: 1, AdmittedByKey: map[EdgeMetricKey]int{k: 1}}
	if r.Admitted != 1 || r.AdmittedByKey[k] != 1 {
		t.Fatalf("DerivedOwnershipWriteResult must carry counts")
	}
}
