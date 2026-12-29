// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package multicloud

import (
	"reflect"
	"testing"

	multidrift "github.com/eshu-hq/eshu/go/internal/contract/drift/multi"
)

func TestMultiCloudDriftAlias(t *testing.T) {
	t.Parallel()

	if reflect.TypeOf(Row{}) != reflect.TypeOf(multidrift.Row{}) {
		t.Fatal("Row must alias contract/drift/multi.Row")
	}
}
