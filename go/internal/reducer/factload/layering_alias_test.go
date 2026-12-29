// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package factload

import (
	"reflect"
	"testing"

	factloadcontract "github.com/eshu-hq/eshu/go/internal/contract/fact/load"
)

func TestFactLoadContractAliases(t *testing.T) {
	t.Parallel()

	if FactKindFile != factloadcontract.FactKindFile || FactKindRepository != factloadcontract.FactKindRepository {
		t.Fatal("factload constants diverged from contract/fact/load")
	}
	if reflect.TypeOf(ScopeGenerationPair{}) != reflect.TypeOf(factloadcontract.ScopeGenerationPair{}) {
		t.Fatal("ScopeGenerationPair must alias contract/fact/load.ScopeGenerationPair")
	}
}
