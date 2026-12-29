// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package search_test

import (
	"context"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
)

func TestCopySearchIndexTermsToTableSkipsEmptyRows(t *testing.T) {
	t.Parallel()

	copied, err := (postgres.SQLDB{}).CopySearchIndexTerms(
		context.Background(),
		"scope-1",
		"gen-1",
		nil,
		nil,
		nil,
		nil,
	)
	if err != nil {
		t.Fatalf("CopySearchIndexTerms error = %v", err)
	}
	if copied != 0 {
		t.Fatalf("copied = %d, want 0", copied)
	}
}

func TestCopySearchIndexTermsToTableChecksAlignmentBeforeEmptySkip(t *testing.T) {
	t.Parallel()

	_, err := (postgres.SQLDB{}).CopySearchIndexTerms(
		context.Background(),
		"scope-1",
		"gen-1",
		[]string{"doc-1"},
		nil,
		nil,
		nil,
	)
	if err == nil {
		t.Fatal("CopySearchIndexTerms error = nil, want alignment error")
	}
	if !strings.Contains(err.Error(), "requires aligned slices") {
		t.Fatalf("CopySearchIndexTerms error = %v, want aligned-slices message", err)
	}
}
