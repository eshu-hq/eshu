// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ssmhost

import (
	"reflect"
	"testing"

	factsssm "github.com/eshu-hq/eshu/go/internal/contract/aws/ssmhost"
)

func TestSSMHostAliases(t *testing.T) {
	t.Parallel()

	if reflect.TypeOf(Bounds{}) != reflect.TypeOf(factsssm.Bounds{}) {
		t.Fatal("Bounds must alias contract/aws/ssmhost.Bounds")
	}
	if reflect.TypeOf(HostStreamAssessment{}) != reflect.TypeOf(factsssm.HostStreamAssessment{}) {
		t.Fatal("HostStreamAssessment must alias contract/aws/ssmhost.HostStreamAssessment")
	}
}
