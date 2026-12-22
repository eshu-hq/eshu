// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package contract

import (
	"strings"
	"testing"
)

func TestContentSearchIndexFinalizeSpanConstant(t *testing.T) {
	t.Parallel()

	if SpanContentSearchIndexFinalize == "" {
		t.Fatal("SpanContentSearchIndexFinalize must be non-empty")
	}
	if !strings.HasPrefix(SpanContentSearchIndexFinalize, "content_search_index.") {
		t.Fatalf("SpanContentSearchIndexFinalize = %q, want content_search_index. prefix", SpanContentSearchIndexFinalize)
	}
	if SpanContentSearchIndexFinalize != "content_search_index.finalize" {
		t.Fatalf("SpanContentSearchIndexFinalize = %q, want %q", SpanContentSearchIndexFinalize, "content_search_index.finalize")
	}
}
