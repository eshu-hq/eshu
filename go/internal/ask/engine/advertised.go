// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package engine

import (
	"encoding/json"
	"unicode/utf8"

	"github.com/eshu-hq/eshu/go/internal/ask/provider"
	"github.com/eshu-hq/eshu/go/internal/query/ask"
)

// errRefusedNotAdvertised is the TraceEntry.Err recorded when the model names a
// tool the engine did not advertise to the provider.
const errRefusedNotAdvertised = "refused: tool not advertised"

// limitationUnadvertisedTool is the fixed answer limitation recorded once per
// Ask when at least one model tool call named an unadvertised tool. It never
// echoes the model-supplied name.
const limitationUnadvertisedTool = "refused a tool call the engine did not advertise"

// maxLoggedToolNameBytes caps the model-supplied tool name written to the
// refusal log so a hostile or garbled name cannot bloat log lines.
const maxLoggedToolNameBytes = 128

// advertisedNames returns the exact-name set of the tools the engine hands to
// the provider adapter. Membership is exact: no case folding or trimming, so a
// casing or whitespace variant of an advertised name is not advertised.
func advertisedNames(tools []provider.Tool) map[string]struct{} {
	names := make(map[string]struct{}, len(tools))
	for _, t := range tools {
		names[t.Name] = struct{}{}
	}
	return names
}

// isAdvertised reports whether name is one of the tools the engine advertised.
// An engine with no advertised tools advertises nothing, so every call is
// refused.
func (e *Engine) isAdvertised(name string) bool {
	_, ok := e.advertised[name]
	return ok
}

// refuseUnadvertisedCall records the refusal of a tool call whose name the
// engine never advertised: a fixed limitation, an unsupported trace entry, and a
// warn log. It returns the trace entry and the bounded refusal tool-result
// message that keeps the provider thread valid, so the loop continues and the
// call still counts toward MaxToolCallsPerTurn and MaxIterations. The runner is
// never invoked for such a call (issue #11840).
func (e *Engine) refuseUnadvertisedCall(call provider.ToolCall, ans *Answer) (TraceEntry, provider.Message) {
	ans.Limitations = appendLimitation(ans.Limitations, limitationUnadvertisedTool)
	te := TraceEntry{
		Tool:       call.Name,
		Args:       call.Arguments,
		Supported:  false,
		TruthClass: ask.AnswerTruthUnsupported,
		Err:        errRefusedNotAdvertised,
	}
	ans.Trace = append(ans.Trace, te)
	e.log().Warn("ask: refused unadvertised tool call before dispatch",
		"tool", truncateOnRune(call.Name, maxLoggedToolNameBytes),
		"reason", "not_advertised")
	return te, provider.Message{
		Role:       provider.RoleTool,
		ToolCallID: call.ID,
		ToolName:   call.Name,
		Text:       unadvertisedToolResult(),
	}
}

// truncateOnRune returns s cut to at most maxBytes bytes without splitting a
// UTF-8 sequence: it backs off to the start of the rune that would straddle the
// limit.
func truncateOnRune(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	n := maxBytes
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// unadvertisedToolResult is the bounded JSON tool-result fed back to the model
// for an unadvertised tool name. Its shape matches refusalToolResult.
func unadvertisedToolResult() string {
	b, err := json.Marshal(map[string]any{
		"refused":   true,
		"supported": false,
		"reason":    "tool not advertised; call only the tools provided in this session",
	})
	if err != nil {
		return `{"refused":true,"supported":false}`
	}
	return string(b)
}
