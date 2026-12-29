// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package intent

import (
	"reflect"
	"testing"

	projectorcontract "github.com/eshu-hq/eshu/go/internal/contract/projector"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

func TestReducerIntentContractAlias(t *testing.T) {
	t.Parallel()

	if reflect.TypeOf(ReducerIntent{}) != reflect.TypeOf(projectorcontract.ReducerIntent[reducercontract.Domain]{}) {
		t.Fatal("ReducerIntent must alias contract/projector.ReducerIntent[reducercontract.Domain]")
	}
}
