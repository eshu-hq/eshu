// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package containerimage

import (
	"reflect"
	"testing"

	ociidentity "github.com/eshu-hq/eshu/go/internal/contract/oci/identity"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

// ShouldEmitIdentityCompletion adapts reducercontract.Result to the Layer 0
// identity completion gate for package tests.
func ShouldEmitIdentityCompletion(result reducercontract.Result) bool {
	return ociidentity.ShouldEmitIdentityCompletion(
		result.Status == reducercontract.ResultStatusSuperseded,
		result.SubSignals,
	)
}

func TestContainerImageContractAliases(t *testing.T) {
	t.Parallel()

	if SupportChangedSignal != ociidentity.SupportChangedSignal {
		t.Fatal("SupportChangedSignal diverged from contract/oci/identity")
	}
	if reflect.TypeOf(ContainerImageIdentityPriorSupport{}) != reflect.TypeOf(ociidentity.ContainerImageIdentityPriorSupport{}) {
		t.Fatal("ContainerImageIdentityPriorSupport must alias contract/oci/identity")
	}
}
