// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package incidentfinding

import (
	"reflect"
	"testing"

	incidentfindingcontract "github.com/eshu-hq/eshu/go/internal/contract/incident/finding"
)

func TestIncidentFindingContractAliases(t *testing.T) {
	t.Parallel()

	if reflect.TypeOf(IncidentEvidence{}) != reflect.TypeOf(incidentfindingcontract.IncidentEvidence{}) {
		t.Fatal("IncidentEvidence must alias contract/incident/finding.IncidentEvidence")
	}
	if reflect.TypeOf(KeyRow{}) != reflect.TypeOf(incidentfindingcontract.KeyRow{}) {
		t.Fatal("KeyRow must alias contract/incident/finding.KeyRow")
	}
}
