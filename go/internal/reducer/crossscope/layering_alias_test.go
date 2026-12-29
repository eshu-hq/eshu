// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package crossscope

import (
	"reflect"
	"testing"

	crossscopecontract "github.com/eshu-hq/eshu/go/internal/contract/cross/scope"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

func TestCrossScopeContractAliases(t *testing.T) {
	t.Parallel()

	if ReadinessWaitMaxKeys != crossscopecontract.ReadinessWaitMaxKeys {
		t.Fatal("ReadinessWaitMaxKeys diverged from contract/cross/scope")
	}
	if reflect.TypeOf(ReadinessWait{}) != reflect.TypeOf(crossscopecontract.ReadinessWait[reducercontract.Domain]{}) {
		t.Fatal("ReadinessWait must alias contract/cross/scope.ReadinessWait[reducercontract.Domain]")
	}
}
