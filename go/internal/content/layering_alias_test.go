// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package content

import (
	"reflect"
	"testing"

	contentcontract "github.com/eshu-hq/eshu/go/internal/contract/content"
)

func TestContentResultAlias(t *testing.T) {
	t.Parallel()

	if reflect.TypeOf(Result{}) != reflect.TypeOf(contentcontract.Result{}) {
		t.Fatal("Result must alias contract/content.Result")
	}
}
