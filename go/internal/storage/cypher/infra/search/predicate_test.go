// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package search_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/cypher/infra/search"
)

// TestInfraSearchKeyFieldsPinCanonicalSet pins the 12 canonical infra search
// fields and verifies the coalesce order for resource_type/data_type.
func TestInfraSearchKeyFieldsPinCanonicalSet(t *testing.T) {
	t.Parallel()

	want := []string{
		"account_id", "arn", "config_path", "data_type", "id", "kind",
		"name", "region", "resource_id", "resource_type", "service_kind", "source",
	}
	got := search.Fields()
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Fatalf("search.Fields() = %v, want %v", got, want)
	}
	if !strings.Contains(search.Clause("n"), "coalesce(n.resource_type, n.data_type)") {
		t.Fatal("clause does not coalesce resource_type before data_type")
	}
}
