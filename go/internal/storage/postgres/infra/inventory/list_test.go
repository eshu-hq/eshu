// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package inventory

import (
	"context"
	"strings"
	"testing"
)

func TestIaCSummarySQLMapsTerraformBackend(t *testing.T) {
	t.Parallel()

	if count := strings.Count(iacSummarySQL, "WHEN 'TerraformBackend' THEN 'backend'"); count < 4 {
		t.Fatalf("iacSummarySQL TerraformBackend mappings = %d, want >= 4", count)
	}
}

func TestSearchIaCEntitiesRejectsEmptyLabel(t *testing.T) {
	t.Parallel()

	if _, err := SearchIaCEntities(context.Background(), nil, IaCSearch{Limit: 10}); err == nil {
		t.Fatal("SearchIaCEntities with empty label succeeded, want error")
	}
}
