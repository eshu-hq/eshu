// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package contract

import (
	"strings"
	"testing"
)

func TestKubernetesQuerySpanConstants(t *testing.T) {
	t.Parallel()

	spans := []string{
		SpanQueryKubernetesCorrelations,
		SpanQueryKubernetesResources,
		SpanQueryKubernetesResourceSummary,
		SpanQueryKubernetesTopology,
	}
	seen := make(map[string]struct{}, len(spans))
	for _, span := range spans {
		if !strings.HasPrefix(span, "query.kubernetes_") {
			t.Fatalf("span %q must use query.kubernetes_ prefix", span)
		}
		if _, dup := seen[span]; dup {
			t.Fatalf("duplicate kubernetes query span %q", span)
		}
		seen[span] = struct{}{}
	}
}
