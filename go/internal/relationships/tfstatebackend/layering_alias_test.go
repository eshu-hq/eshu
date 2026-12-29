// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstatebackend

import (
	"reflect"
	"testing"

	tfstateresolver "github.com/eshu-hq/eshu/go/internal/tfstate/resolver"
)

func TestTFStateBackendResolverAlias(t *testing.T) {
	t.Parallel()

	if reflect.TypeOf(StateKeyOwner{}) != reflect.TypeOf(tfstateresolver.StateKeyOwner{}) {
		t.Fatal("StateKeyOwner must alias tfstate/resolver.StateKeyOwner")
	}
}
