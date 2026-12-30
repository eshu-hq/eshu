// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package testutil

import (
	"reflect"
	"testing"

	reducerderivedv1 "github.com/eshu-hq/eshu-sdk/factschema/reducerderived/v1"
)

func TestFillValuePopulatesStructFields(t *testing.T) {
	t.Parallel()

	var finding reducerderivedv1.SupplyChainImpactFinding
	FillValue(reflect.ValueOf(&finding).Elem())
	if finding.CVEID == "" {
		t.Fatalf("FillValue left CVEID empty: %+v", finding)
	}
}
