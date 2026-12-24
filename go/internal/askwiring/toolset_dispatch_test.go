// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package askwiring

import (
	"context"
	"io"
	"net/http"
	"sync"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/ask/engine"
	"github.com/eshu-hq/eshu/go/internal/ask/provider"
)

// recursiveAskAdapter names the "ask" tool (in mcp.ReadOnlyTools but filtered
// out by toolsetExcludingAsk) alongside an advertised read tool on its first
// turn, then finishes.
type recursiveAskAdapter struct{ calls int }

func (a *recursiveAskAdapter) Complete(_ context.Context, _ []provider.Message, _ []provider.Tool) (provider.Completion, error) {
	a.calls++
	if a.calls == 1 {
		return provider.Completion{ToolCalls: []provider.ToolCall{
			{ID: "c-ask", Name: "ask", Arguments: map[string]any{"question": "recurse"}},
			{ID: "c-find", Name: "find_code", Arguments: map[string]any{"query": "x", "repo_id": "r"}},
		}}, nil
	}
	return provider.Completion{Text: "done"}, nil
}

func (*recursiveAskAdapter) ModelID() string { return "fake-provider" }

// TestToolsetExcludingAskBlocksRecursiveDispatch drives the production toolset
// and the real in-process MCP runner: a model that names "ask" must not reach
// POST /api/v0/ask, while the advertised find_code call in the same turn still
// reaches its route (issue #11840).
func TestToolsetExcludingAskBlocksRecursiveDispatch(t *testing.T) {
	t.Parallel()

	var mu sync.Mutex
	paths := map[string]int{}
	leaf := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths[r.URL.Path]++
		mu.Unlock()
		_, _ = io.WriteString(w, `{"data":{"matches":[]},"truth":null,"error":null}`)
	})
	runner := engine.NewToolRunner(leaf, "Bearer test", nil)
	adapter := &recursiveAskAdapter{}
	eng, err := engine.New(adapter, runner, toolsetExcludingAsk(nil), engine.DefaultOptions())
	if err != nil {
		t.Fatalf("engine.New: %v", err)
	}

	ans, err := eng.Ask(context.Background(), "find code x")
	if err != nil {
		t.Fatalf("Ask: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if paths["/api/v0/ask"] != 0 {
		t.Fatalf("POST /api/v0/ask reached %d times; the engine must not dispatch the unadvertised ask tool", paths["/api/v0/ask"])
	}
	if paths["/api/v0/code/search"] != 1 {
		t.Fatalf("find_code route hits = %d, want 1 (paths=%v)", paths["/api/v0/code/search"], paths)
	}
	var askRefused bool
	for _, te := range ans.Trace {
		if te.Tool == "ask" && !te.Supported && te.Err != "" {
			askRefused = true
		}
	}
	if !askRefused {
		t.Fatalf("trace %+v has no refused entry for ask", ans.Trace)
	}
}
