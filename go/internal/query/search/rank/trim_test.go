// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package rank_test

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/search/rank"
)

func TestPageBlockCarriesTheWalkState(t *testing.T) {
	t.Parallel()
	window := testWindow(30)
	window.LexicalTruncated = true
	page, err := rank.Walk(window, reverseScores(window), rank.StartToken, 10)
	if err != nil {
		t.Fatalf("Walk error = %v", err)
	}
	block := page.Block()
	for key, want := range map[string]any{
		"lane":              rank.LaneContent,
		"order":             rank.OrderHybrid,
		"ranked":            true,
		"page_cursor":       page.PageCursor,
		"next_cursor":       page.NextCursor,
		"position":          10,
		"window_rows":       30,
		"window_size":       rank.WindowSize,
		"window_end":        false,
		"lexical_truncated": true,
		"excluded_rows":     0,
	} {
		if block[key] != want {
			t.Fatalf("block[%q] = %v, want %v", key, block[key], want)
		}
	}
}

func TestPageBlockOmitsTheNextCursorAtWindowEnd(t *testing.T) {
	t.Parallel()
	page, err := rank.Walk(testWindow(5), nil, rank.StartToken, 10)
	if err != nil {
		t.Fatalf("Walk error = %v", err)
	}
	block := page.Block()
	if _, present := block["next_cursor"]; present {
		t.Fatalf("block carries next_cursor at window end: %v", block)
	}
	if block["window_end"] != true || block["ranked"] != true {
		t.Fatalf("window_end = %v, want true", block["window_end"])
	}
}
