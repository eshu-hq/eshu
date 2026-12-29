// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package eshusearch

import (
	"reflect"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/searchdocs"
)

func TestSearchDocumentProjectionInputAlias(t *testing.T) {
	t.Parallel()

	if reflect.TypeOf(SearchDocumentProjectionInput{}) != reflect.TypeOf(searchdocs.ProjectionInput{}) {
		t.Fatal("SearchDocumentProjectionInput must alias searchdocs.ProjectionInput")
	}
}
