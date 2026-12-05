// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package iac

import (
	"context"
	"strings"
	"testing"

	"go.opentelemetry.io/otel/attribute"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

// TestHandleDeadIaCBoundSpanAttributes pins the operator signal for each
// #12048 bound: a rejected request tags the dead-IaC handler span with the
// bound it hit, and a served content fallback records the bytes it loaded
// with no rejection tag.
func TestHandleDeadIaCBoundSpanAttributes(t *testing.T) {
	// Not parallel: swaps the package-global iacHandlerTracer.
	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })
	previousTracer := iacHandlerTracer
	iacHandlerTracer = provider.Tracer("iac-dead-bounds-test")
	t.Cleanup(func() { iacHandlerTracer = previousTracer })

	overScope := deadBoundsRepoIDs(deadIaCMaxRepoIDs + 1)
	big := strings.Repeat("a", int(deadIaCContentMaxBytes/2)+1)
	overBudget := deadBoundsContent{files: map[string]map[string]string{
		"repository:r_a": {"a.tf": big},
		"repository:r_b": {"b.tf": big},
	}}
	overFileLimitListed, overFileLimitBodies := buildFileLimitRepo("repository:r_files", deadFileLimit+1)
	overFileLimit := &countingDeadContentStore{
		repoFiles: map[string][]querycontract.FileContent{"repository:r_files": overFileLimitListed},
		bodies:    map[string]map[string]string{"repository:r_files": overFileLimitBodies},
	}
	cases := []struct {
		name      string
		handler   *Handler
		body      []byte
		wantBound string
		wantBytes int64
	}{
		{
			name:      "request body",
			handler:   &Handler{Content: smallDeadBoundsStore([]string{"repository:r_a"}, nil)},
			body:      paddedDeadIaCBody(t, "repository:r_a", deadIaCRequestMaxBytes+1),
			wantBound: deadIaCBoundRequestBody,
			wantBytes: -1,
		},
		{
			name:      "request body trailing bytes",
			handler:   &Handler{Content: smallDeadBoundsStore([]string{"repository:r_a"}, nil)},
			body:      deadIaCBodyWithTrailing("repository:r_a", deadIaCRequestMaxBytes+1),
			wantBound: deadIaCBoundRequestBody,
			wantBytes: -1,
		},
		{
			name:      "repo scope",
			handler:   &Handler{Content: smallDeadBoundsStore(overScope, nil)},
			body:      []byte(`{"repo_ids":["` + strings.Join(overScope, `","`) + `"]}`),
			wantBound: deadIaCBoundRepoScope,
			wantBytes: -1,
		},
		{
			name:      "file limit",
			handler:   &Handler{Content: overFileLimit},
			body:      []byte(`{"repo_id":"repository:r_files"}`),
			wantBound: deadIaCBoundFileLimit,
			wantBytes: 0,
		},
		{
			name:      "content budget",
			handler:   &Handler{Content: overBudget},
			body:      []byte(`{"repo_ids":["repository:r_a","repository:r_b"]}`),
			wantBound: deadIaCBoundContentBudget,
			wantBytes: 2 * int64(len(big)),
		},
		{
			name:      "served fallback",
			handler:   &Handler{Content: smallDeadBoundsStore([]string{"repository:r_a"}, nil)},
			body:      []byte(`{"repo_id":"repository:r_a"}`),
			wantBound: "",
			wantBytes: int64(len(deadBoundsTerraform)),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			spansBefore := len(recorder.Ended())
			serveDeadIaC(t, tc.handler, tc.body)
			ended := recorder.Ended()[spansBefore:]
			if len(ended) != 1 {
				t.Fatalf("ended spans = %d, want 1", len(ended))
			}
			attrs := map[attribute.Key]attribute.Value{}
			for _, kv := range ended[0].Attributes() {
				attrs[kv.Key] = kv.Value
			}
			gotBound := attrs[deadIaCRejectedBoundAttr].AsString()
			if gotBound != tc.wantBound {
				t.Fatalf("%s = %q, want %q", deadIaCRejectedBoundAttr, gotBound, tc.wantBound)
			}
			if tc.wantBound == deadIaCBoundRepoScope {
				if got := attrs[deadIaCRepoScopeCountAttr].AsInt64(); got != int64(len(overScope)) {
					t.Fatalf("%s = %d, want %d", deadIaCRepoScopeCountAttr, got, len(overScope))
				}
			}
			recorded := ""
			for _, event := range ended[0].Events() {
				for _, kv := range event.Attributes {
					if kv.Key == "exception.message" {
						recorded = kv.Value.AsString()
					}
				}
			}
			if tc.wantBound == deadIaCBoundContentBudget && !strings.HasPrefix(recorded, errDeadIaCContentBudgetExceeded.Error()) {
				t.Fatalf("recorded span error = %q, want it to start with %q", recorded, errDeadIaCContentBudgetExceeded.Error())
			}
			if tc.wantBound == deadIaCBoundFileLimit && !strings.HasPrefix(recorded, errDeadIaCFileLimitExceeded.Error()) {
				t.Fatalf("recorded span error = %q, want it to start with %q", recorded, errDeadIaCFileLimitExceeded.Error())
			}
			gotBytes, ok := attrs[deadIaCContentBytesAttr]
			if tc.wantBytes < 0 {
				if ok {
					t.Fatalf("%s set on a request rejected before the content load", deadIaCContentBytesAttr)
				}
				return
			}
			if !ok {
				t.Fatalf("%s not set on span", deadIaCContentBytesAttr)
			}
			if gotBytes.AsInt64() != tc.wantBytes {
				t.Fatalf("%s = %d, want %d", deadIaCContentBytesAttr, gotBytes.AsInt64(), tc.wantBytes)
			}
		})
	}
}
