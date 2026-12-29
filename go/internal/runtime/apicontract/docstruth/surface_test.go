// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package docstruth_test

import (
	"bytes"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/eshu-hq/eshu/go/internal/runtime/apicontract/docstruth"
)

func TestCommandsFromCobraFiltersAndSortsDeterministically(t *testing.T) {
	t.Parallel()

	root := &cobra.Command{Use: "eshu"}

	watchCmd := &cobra.Command{Use: "watch [path]"}
	adminCmd := &cobra.Command{Use: "admin"}
	adminCmd.AddCommand(
		&cobra.Command{Use: "reindex"},
		&cobra.Command{Use: "facts"},
		&cobra.Command{Use: "secret-op", Hidden: true},
	)
	factsCmd, _, err := adminCmd.Find([]string{"facts"})
	if err != nil {
		t.Fatalf("adminCmd.Find(facts) error = %v", err)
	}
	factsCmd.AddCommand(
		&cobra.Command{Use: "replay <id>"},
		&cobra.Command{Use: "list"},
	)

	hiddenGroup := &cobra.Command{Use: "local-host", Hidden: true}
	hiddenGroup.AddCommand(&cobra.Command{Use: "mcp-stdio <workspace-root>"})

	helpCmd := &cobra.Command{Use: "help [command]"}
	completionCmd := &cobra.Command{Use: "completion"}
	completionCmd.AddCommand(&cobra.Command{Use: "bash"})

	emptyUseCmd := &cobra.Command{Use: "   "}

	root.AddCommand(watchCmd, adminCmd, hiddenGroup, helpCmd, completionCmd, emptyUseCmd)

	got := docstruth.CommandsFromCobra(root)
	want := []docstruth.CommandTruth{
		{Path: []string{"admin"}, AllowsArgs: false},
		{Path: []string{"admin", "facts"}, AllowsArgs: false},
		{Path: []string{"admin", "facts", "list"}, AllowsArgs: false},
		{Path: []string{"admin", "facts", "replay"}, AllowsArgs: true},
		{Path: []string{"admin", "reindex"}, AllowsArgs: false},
		{Path: []string{"watch"}, AllowsArgs: true},
	}

	if !slices.EqualFunc(got, want, commandTruthEqual) {
		t.Fatalf("CommandsFromCobra() =\n%+v\nwant:\n%+v", got, want)
	}
}

func TestCommandsFromCobraNilRoot(t *testing.T) {
	t.Parallel()

	got := docstruth.CommandsFromCobra(nil)
	if len(got) != 0 {
		t.Fatalf("CommandsFromCobra(nil) = %+v, want empty", got)
	}
}

func TestHTTPEndpointsFromOpenAPIExtractsDeduplicatesAndSorts(t *testing.T) {
	t.Parallel()

	specJSON := `{
		"openapi": "3.0.3",
		"paths": {
			"/api/v0/zebra": {
				"post": {},
				"get": {},
				"parameters": []
			},
			"/api/v0/alpha/{id}": {
				"delete": {},
				"patch": {},
				"put": {},
				"head": {},
				"options": {},
				"summary": "ignored non-method key"
			},
			"/health": {
				"get": {}
			},
			"/readyz": {
				"GET": {}
			}
		}
	}`

	got := docstruth.HTTPEndpointsFromOpenAPI(specJSON)

	// Confirm OpenAPI methods were extracted and non-method keys excluded.
	for _, want := range []docstruth.HTTPEndpointTruth{
		{Method: http.MethodDelete, Path: "/api/v0/alpha/{id}"},
		{Method: http.MethodPatch, Path: "/api/v0/alpha/{id}"},
		{Method: http.MethodPut, Path: "/api/v0/alpha/{id}"},
		{Method: http.MethodGet, Path: "/api/v0/zebra"},
		{Method: http.MethodPost, Path: "/api/v0/zebra"},
		// Runtime non-OpenAPI endpoints.
		{Method: http.MethodGet, Path: "/api/v0/docs"},
		{Method: http.MethodGet, Path: "/api/v0/redoc"},
		{Method: http.MethodGet, Path: "/health"},
		{Method: http.MethodGet, Path: "/sse"},
		{Method: http.MethodPost, Path: "/mcp"},
		{Method: http.MethodDelete, Path: "/mcp"},
		{Method: http.MethodPost, Path: "/mcp/message"},
		{Method: http.MethodGet, Path: "/healthz"},
		{Method: http.MethodGet, Path: "/readyz"},
		{Method: http.MethodGet, Path: "/admin/status"},
		{Method: http.MethodPost, Path: "/admin/replay"},
		{Method: http.MethodPost, Path: "/admin/refinalize"},
		{Method: http.MethodGet, Path: "/metrics"},
	} {
		if !slices.Contains(got, want) {
			t.Errorf("HTTPEndpointsFromOpenAPI() missing %+v", want)
		}
	}

	// Confirm non-HTTP methods (HEAD, OPTIONS, parameters, summary) are excluded.
	for _, ep := range got {
		switch ep.Method {
		case http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		default:
			t.Errorf("unexpected method in result: %+v", ep)
		}
	}

	// Confirm strict deduplication (especially overlapping /health and /readyz)
	// and deterministic (path, method) sort order.
	for i := 1; i < len(got); i++ {
		prev, cur := got[i-1], got[i]
		if prev == cur {
			t.Errorf("duplicate endpoint at index %d: %+v", i, cur)
		}
		if prev.Path > cur.Path || (prev.Path == cur.Path && prev.Method >= cur.Method) {
			t.Errorf("endpoints out of (path, method) order at index %d: %+v before %+v", i, prev, cur)
		}
	}
}

func TestHTTPEndpointsFromOpenAPIInvalidJSONReturnsRuntimeRoutes(t *testing.T) {
	t.Parallel()

	got := docstruth.HTTPEndpointsFromOpenAPI("{not valid json")
	if !slices.Contains(got, docstruth.HTTPEndpointTruth{Method: http.MethodPost, Path: "/mcp/message"}) {
		t.Fatalf("expected runtime endpoints even on invalid OpenAPI JSON, got %+v", got)
	}
	if !slices.Contains(got, docstruth.HTTPEndpointTruth{Method: http.MethodGet, Path: "/metrics"}) {
		t.Fatalf("expected /metrics in runtime endpoints, got %+v", got)
	}
}

func TestBuildMarshalCanonicalAndParseRoundTrip(t *testing.T) {
	t.Parallel()

	root := &cobra.Command{Use: "eshu"}
	root.AddCommand(
		&cobra.Command{Use: "version"},
		&cobra.Command{Use: "index [path]"},
	)

	surface := docstruth.Build(root)
	if surface.SchemaVersion != docstruth.SchemaVersion {
		t.Fatalf("SchemaVersion = %q, want %q", surface.SchemaVersion, docstruth.SchemaVersion)
	}
	if len(surface.CoreCommands) != 2 {
		t.Fatalf("CoreCommands len = %d, want 2 (%+v)", len(surface.CoreCommands), surface.CoreCommands)
	}
	if len(surface.HTTPEndpoints) == 0 {
		t.Fatal("HTTPEndpoints is empty, want embedded OpenAPI + runtime routes")
	}

	rawA, err := docstruth.MarshalCanonical(surface)
	if err != nil {
		t.Fatalf("MarshalCanonical() error = %v", err)
	}
	if !bytes.HasSuffix(rawA, []byte("\n")) {
		t.Fatal("MarshalCanonical() output missing trailing newline")
	}
	if !strings.Contains(string(rawA), "\n  \"schema_version\": \"docs-truth-surface.v1\"") {
		t.Fatalf("MarshalCanonical() output not 2-space indented:\n%s", string(rawA))
	}

	// Reversing input slices must produce identical canonical bytes and not mutate inputs.
	reversed := docstruth.Surface{
		SchemaVersion: surface.SchemaVersion,
		CoreCommands:  slices.Clone(surface.CoreCommands),
		HTTPEndpoints: slices.Clone(surface.HTTPEndpoints),
	}
	slices.Reverse(reversed.CoreCommands)
	slices.Reverse(reversed.HTTPEndpoints)
	firstBefore := reversed.CoreCommands[0].Path[0]

	rawB, err := docstruth.MarshalCanonical(reversed)
	if err != nil {
		t.Fatalf("MarshalCanonical(reversed) error = %v", err)
	}
	if !bytes.Equal(rawA, rawB) {
		t.Fatal("MarshalCanonical() is not invariant to input slice ordering")
	}
	if reversed.CoreCommands[0].Path[0] != firstBefore {
		t.Fatal("MarshalCanonical() mutated caller CoreCommands slice")
	}

	parsed, err := docstruth.Parse(rawA)
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	if parsed.SchemaVersion != surface.SchemaVersion {
		t.Fatalf("parsed.SchemaVersion = %q, want %q", parsed.SchemaVersion, surface.SchemaVersion)
	}
	if !slices.EqualFunc(parsed.CoreCommands, surface.CoreCommands, commandTruthEqual) {
		t.Fatalf("parsed.CoreCommands mismatch")
	}
	if !slices.Equal(parsed.HTTPEndpoints, surface.HTTPEndpoints) {
		t.Fatalf("parsed.HTTPEndpoints mismatch")
	}
}

func TestMarshalCanonicalSerializesEmptySlicesAsJSONArrays(t *testing.T) {
	t.Parallel()

	raw, err := docstruth.MarshalCanonical(docstruth.Surface{
		SchemaVersion: docstruth.SchemaVersion,
	})
	if err != nil {
		t.Fatalf("MarshalCanonical() error = %v", err)
	}
	if strings.Contains(string(raw), "null") {
		t.Fatalf("MarshalCanonical() emitted null instead of empty arrays:\n%s", string(raw))
	}
}

func TestParseRejectsInvalidSurfaces(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		input   string
		wantErr error
	}{
		{
			name:  "malformed json",
			input: `{bad`,
		},
		{
			name:    "missing schema version",
			input:   `{"core_commands":[{"path":["version"]}],"http_endpoints":[{"method":"GET","path":"/health"}]}`,
			wantErr: docstruth.ErrInvalidSchemaVersion,
		},
		{
			name:    "wrong schema version",
			input:   `{"schema_version":"docs-truth-surface.v2","core_commands":[{"path":["version"]}],"http_endpoints":[{"method":"GET","path":"/health"}]}`,
			wantErr: docstruth.ErrInvalidSchemaVersion,
		},
		{
			name:    "empty core commands",
			input:   `{"schema_version":"docs-truth-surface.v1","core_commands":[],"http_endpoints":[{"method":"GET","path":"/health"}]}`,
			wantErr: docstruth.ErrEmptyCoreCommands,
		},
		{
			name:    "empty http endpoints",
			input:   `{"schema_version":"docs-truth-surface.v1","core_commands":[{"path":["version"]}],"http_endpoints":[]}`,
			wantErr: docstruth.ErrEmptyHTTPEndpoints,
		},
		{
			name:    "command with empty path",
			input:   `{"schema_version":"docs-truth-surface.v1","core_commands":[{"path":[]}],"http_endpoints":[{"method":"GET","path":"/health"}]}`,
			wantErr: docstruth.ErrInvalidEntry,
		},
		{
			name:    "command with blank segment",
			input:   `{"schema_version":"docs-truth-surface.v1","core_commands":[{"path":["admin","   "]}],"http_endpoints":[{"method":"GET","path":"/health"}]}`,
			wantErr: docstruth.ErrInvalidEntry,
		},
		{
			name:    "endpoint missing method",
			input:   `{"schema_version":"docs-truth-surface.v1","core_commands":[{"path":["version"]}],"http_endpoints":[{"method":"","path":"/health"}]}`,
			wantErr: docstruth.ErrInvalidEntry,
		},
		{
			name:    "endpoint missing path",
			input:   `{"schema_version":"docs-truth-surface.v1","core_commands":[{"path":["version"]}],"http_endpoints":[{"method":"GET","path":""}]}`,
			wantErr: docstruth.ErrInvalidEntry,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			_, err := docstruth.Parse([]byte(tc.input))
			if err == nil {
				t.Fatalf("Parse(%s) succeeded, want error", tc.name)
			}
			if tc.wantErr != nil && !errors.Is(err, tc.wantErr) {
				t.Fatalf("Parse(%s) error = %v, want errors.Is(%v)", tc.name, err, tc.wantErr)
			}
		})
	}
}

func commandTruthEqual(a, b docstruth.CommandTruth) bool {
	return a.AllowsArgs == b.AllowsArgs && slices.Equal(a.Path, b.Path)
}
