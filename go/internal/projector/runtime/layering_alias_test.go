// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package runtime

import (
	"reflect"
	"testing"

	projectorcontract "github.com/eshu-hq/eshu/go/internal/contract/projector"
)

func TestProjectionRuntimeContractAliases(t *testing.T) {
	t.Parallel()

	if reflect.TypeOf(Result{}) != reflect.TypeOf(projectorcontract.Result{}) {
		t.Fatal("Result must alias contract/projector.Result")
	}
	if reflect.TypeOf(DeltaProjectionContext{}) != reflect.TypeOf(projectorcontract.DeltaProjectionContext{}) {
		t.Fatal("DeltaProjectionContext must alias contract/projector.DeltaProjectionContext")
	}
}
