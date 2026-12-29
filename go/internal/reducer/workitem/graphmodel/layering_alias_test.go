// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package graphmodel

import (
	"reflect"
	"testing"

	incidentcontract "github.com/eshu-hq/eshu/go/internal/contract/incident"
)

func TestIncidentURLAlias(t *testing.T) {
	t.Parallel()

	if reflect.TypeOf(IncidentURL{}) != reflect.TypeOf(incidentcontract.IncidentURL{}) {
		t.Fatal("IncidentURL must alias contract/incident.IncidentURL")
	}
}
