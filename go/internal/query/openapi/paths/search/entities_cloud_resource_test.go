// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package search

import (
	"strings"
	"testing"
)

func TestEntitiesPathDocumentsCloudResourceResolution(t *testing.T) {
	t.Parallel()

	for _, want := range []string{
		"cloud_resource",
		"resource_id",
		"ARN",
	} {
		if !strings.Contains(Entities, want) {
			t.Errorf("Entities OpenAPI fragment missing %q", want)
		}
	}
}
