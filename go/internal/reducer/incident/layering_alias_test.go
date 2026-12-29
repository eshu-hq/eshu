// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package incident

import (
	"reflect"
	"testing"

	incidentcontract "github.com/eshu-hq/eshu/go/internal/contract/incident"
)

func TestIncidentContractAliases(t *testing.T) {
	t.Parallel()

	if reflect.TypeOf(IncidentRoutingDeclaredEvidence{}) != reflect.TypeOf(incidentcontract.IncidentRoutingDeclaredEvidence{}) {
		t.Fatal("IncidentRoutingDeclaredEvidence must alias contract/incident")
	}
	if reflect.TypeOf(AppliedPagerDutyServiceRouting{}) != reflect.TypeOf(incidentcontract.AppliedPagerDutyServiceRouting{}) {
		t.Fatal("AppliedPagerDutyServiceRouting must alias contract/incident")
	}
}
