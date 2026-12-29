// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import (
	"reflect"
	"testing"

	collectorcontract "github.com/eshu-hq/eshu/go/internal/contract/collector"
)

func TestCollectorContractAliases(t *testing.T) {
	t.Parallel()

	if reflect.TypeOf(CommitDisposition{}) != reflect.TypeOf(collectorcontract.CommitDisposition{}) {
		t.Fatal("CommitDisposition must alias contract/collector.CommitDisposition")
	}
	if reflect.TypeOf(GenerationDeadLetter{}) != reflect.TypeOf(collectorcontract.GenerationDeadLetter{}) {
		t.Fatal("GenerationDeadLetter must alias contract/collector.GenerationDeadLetter")
	}
	if reflect.TypeOf(GenerationStateWriter(nil)) != reflect.TypeOf(collectorcontract.GenerationStateWriter(nil)) {
		t.Fatal("GenerationStateWriter must alias contract/collector.GenerationStateWriter")
	}
}
