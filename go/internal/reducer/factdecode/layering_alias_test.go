// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package factdecode

import (
	"reflect"
	"testing"

	factdecodecontract "github.com/eshu-hq/eshu/go/internal/contract/fact/decode"
)

func TestFactDecodeErrorAlias(t *testing.T) {
	t.Parallel()

	if reflect.TypeOf(FactDecodeError{}) != reflect.TypeOf(factdecodecontract.FactDecodeError{}) {
		t.Fatal("FactDecodeError must alias contract/fact/decode.FactDecodeError")
	}
}
