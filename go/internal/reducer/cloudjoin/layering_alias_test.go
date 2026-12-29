// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudjoin

import (
	"reflect"
	"testing"

	cloudjoincontract "github.com/eshu-hq/eshu/go/internal/contract/cloud/join"
	"github.com/eshu-hq/eshu/go/internal/facts"
)

func TestCloudJoinContractAliases(t *testing.T) {
	t.Parallel()

	if DefaultECSTfstateLookupCap != cloudjoincontract.DefaultECSTfstateLookupCap {
		t.Fatal("DefaultECSTfstateLookupCap diverged from contract/cloud/join")
	}
	if reflect.TypeOf(SiblingTargetSnapshot{}) != reflect.TypeOf(cloudjoincontract.SiblingTargetSnapshot[facts.Envelope]{}) {
		t.Fatal("SiblingTargetSnapshot must alias contract/cloud/join.SiblingTargetSnapshot[facts.Envelope]")
	}
}
