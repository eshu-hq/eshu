// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

import (
	"reflect"
	"testing"

	cloudtfstate "github.com/eshu-hq/eshu/go/internal/contract/cloud/tfstate"
)

func TestCloudTFStateContractAliases(t *testing.T) {
	t.Parallel()

	if TerraformStateCloudNodesNotReadyFailureClass != cloudtfstate.TerraformStateCloudNodesNotReadyFailureClass {
		t.Fatal("failure class diverged from contract/cloud/tfstate")
	}
	if reflect.TypeOf(ActiveStateARNMatch{}) != reflect.TypeOf(cloudtfstate.ActiveStateARNMatch{}) {
		t.Fatal("ActiveStateARNMatch must alias contract/cloud/tfstate.ActiveStateARNMatch")
	}
	if reflect.TypeOf(CrossStackQuery{}) != reflect.TypeOf(cloudtfstate.CrossStackQuery{}) {
		t.Fatal("CrossStackQuery must alias contract/cloud/tfstate.CrossStackQuery")
	}
}
