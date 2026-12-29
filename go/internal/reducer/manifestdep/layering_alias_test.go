// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package manifestdep

import (
	"reflect"
	"testing"

	pkgowner "github.com/eshu-hq/eshu/go/internal/contract/pkg/owner"
)

func TestOwnerDeclarationAlias(t *testing.T) {
	t.Parallel()

	if reflect.TypeOf(OwnerDeclaration{}) != reflect.TypeOf(pkgowner.OwnerDeclaration{}) {
		t.Fatal("OwnerDeclaration must alias contract/pkg/owner.OwnerDeclaration")
	}
}
