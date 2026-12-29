// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"reflect"
	"testing"

	reducerrootcontract "github.com/eshu-hq/eshu/go/internal/contract/reducer"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

func TestBatchAckSupersededErrorAlias(t *testing.T) {
	t.Parallel()

	if reflect.TypeOf(BatchAckSupersededError{}) != reflect.TypeOf(reducerrootcontract.BatchAckSupersededError[reducercontract.Intent]{}) {
		t.Fatal("BatchAckSupersededError must alias contract/reducer.BatchAckSupersededError[reducercontract.Intent]")
	}
}
