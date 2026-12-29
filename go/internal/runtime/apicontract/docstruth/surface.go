// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package docstruth

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/eshu-hq/eshu/go/internal/runtime/apicontract/openapispec"
)

// SchemaVersion identifies the v1 docs-truth surface wire schema.
const SchemaVersion = "docs-truth-surface.v1"

var (
	// ErrInvalidSchemaVersion reports a missing or unrecognized schema_version.
	ErrInvalidSchemaVersion = errors.New("invalid docs-truth-surface schema_version")
	// ErrEmptyCoreCommands reports a surface with no core_commands entries.
	ErrEmptyCoreCommands = errors.New("docs-truth-surface core_commands is empty")
	// ErrEmptyHTTPEndpoints reports a surface with no http_endpoints entries.
	ErrEmptyHTTPEndpoints = errors.New("docs-truth-surface http_endpoints is empty")
	// ErrInvalidEntry reports a command or endpoint entry with empty fields.
	ErrInvalidEntry = errors.New("invalid docs-truth-surface entry")
)

// CommandTruth describes one visible Eshu CLI command path.
type CommandTruth struct {
	Path       []string `json:"path"`
	AllowsArgs bool     `json:"allows_args"`
}

// HTTPEndpointTruth describes one supported HTTP method and path pair.
type HTTPEndpointTruth struct {
	Method string `json:"method"`
	Path   string `json:"path"`
}

// Surface is the versioned docs-truth contract exported by Eshu core.
type Surface struct {
	SchemaVersion string              `json:"schema_version"`
	CoreCommands  []CommandTruth      `json:"core_commands"`
	HTTPEndpoints []HTTPEndpointTruth `json:"http_endpoints"`
}

var runtimeNonOpenAPIEndpoints = []HTTPEndpointTruth{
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
}

// CommandsFromCobra walks visible, non-hidden, non-help, non-completion
// commands starting from root and returns them sorted deterministically by
// joined path.
func CommandsFromCobra(root *cobra.Command) []CommandTruth {
	if root == nil {
		return []CommandTruth{}
	}
	var collected []CommandTruth
	var walk func(cmd *cobra.Command, prefix []string)
	walk = func(cmd *cobra.Command, prefix []string) {
		for _, child := range cmd.Commands() {
			if child == nil || child.Hidden {
				continue
			}
			fields := strings.Fields(child.Use)
			if len(fields) == 0 {
				continue
			}
			name := fields[0]
			if name == "help" || name == "completion" {
				continue
			}
			path := make([]string, len(prefix)+1)
			copy(path, prefix)
			path[len(prefix)] = name
			collected = append(collected, CommandTruth{
				Path:       path,
				AllowsArgs: len(fields) > 1,
			})
			walk(child, path)
		}
	}
	walk(root, nil)
	return normalizeCommands(collected)
}

// HTTPEndpointsFromOpenAPI extracts GET/POST/PUT/PATCH/DELETE endpoints from
// specJSON, appends the mounted runtime non-OpenAPI endpoints, deduplicates
// by (method, path), and sorts deterministically by (path, method).
func HTTPEndpointsFromOpenAPI(specJSON string) []HTTPEndpointTruth {
	var raw struct {
		Paths map[string]map[string]any `json:"paths"`
	}
	collected := make([]HTTPEndpointTruth, 0, len(runtimeNonOpenAPIEndpoints))
	if err := json.Unmarshal([]byte(specJSON), &raw); err == nil {
		for path, methods := range raw.Paths {
			trimmedPath := strings.TrimSpace(path)
			if trimmedPath == "" {
				continue
			}
			for method := range methods {
				upper := strings.ToUpper(strings.TrimSpace(method))
				switch upper {
				case http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
					collected = append(collected, HTTPEndpointTruth{
						Method: upper,
						Path:   trimmedPath,
					})
				}
			}
		}
	}
	collected = append(collected, runtimeNonOpenAPIEndpoints...)
	return normalizeEndpoints(collected)
}

// Build assembles the current core docs-truth Surface from root and the
// embedded OpenAPI snapshot.
func Build(root *cobra.Command) Surface {
	return Surface{
		SchemaVersion: SchemaVersion,
		CoreCommands:  CommandsFromCobra(root),
		HTTPEndpoints: HTTPEndpointsFromOpenAPI(openapispec.Spec()),
	}
}

// MarshalCanonical encodes s as deterministic 2-space indented JSON with a
// single trailing newline. Input slices are normalized into a fresh copy so s
// is not mutated.
func MarshalCanonical(s Surface) ([]byte, error) {
	canonical := Surface{
		SchemaVersion: s.SchemaVersion,
		CoreCommands:  normalizeCommands(s.CoreCommands),
		HTTPEndpoints: normalizeEndpoints(s.HTTPEndpoints),
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(canonical); err != nil {
		return nil, fmt.Errorf("docstruth: marshal surface: %w", err)
	}
	return buf.Bytes(), nil
}

// Parse decodes and validates a docs-truth-surface.v1 JSON document.
func Parse(data []byte) (Surface, error) {
	var surface Surface
	if err := json.Unmarshal(data, &surface); err != nil {
		return Surface{}, fmt.Errorf("docstruth: decode surface: %w", err)
	}
	if surface.SchemaVersion != SchemaVersion {
		return Surface{}, fmt.Errorf(
			"docstruth: unsupported schema_version %q (want %q): %w",
			surface.SchemaVersion,
			SchemaVersion,
			ErrInvalidSchemaVersion,
		)
	}
	if len(surface.CoreCommands) == 0 {
		return Surface{}, fmt.Errorf("docstruth: %w", ErrEmptyCoreCommands)
	}
	if len(surface.HTTPEndpoints) == 0 {
		return Surface{}, fmt.Errorf("docstruth: %w", ErrEmptyHTTPEndpoints)
	}
	for i, cmd := range surface.CoreCommands {
		if len(cmd.Path) == 0 {
			return Surface{}, fmt.Errorf("docstruth: core_commands[%d] has empty path: %w", i, ErrInvalidEntry)
		}
		for j, seg := range cmd.Path {
			if strings.TrimSpace(seg) == "" {
				return Surface{}, fmt.Errorf("docstruth: core_commands[%d].path[%d] is blank: %w", i, j, ErrInvalidEntry)
			}
		}
	}
	for i, ep := range surface.HTTPEndpoints {
		if strings.TrimSpace(ep.Method) == "" || strings.TrimSpace(ep.Path) == "" {
			return Surface{}, fmt.Errorf("docstruth: http_endpoints[%d] requires method and path: %w", i, ErrInvalidEntry)
		}
	}
	return surface, nil
}

func normalizeCommands(in []CommandTruth) []CommandTruth {
	if len(in) == 0 {
		return []CommandTruth{}
	}
	byKey := make(map[string]CommandTruth, len(in))
	for _, cmd := range in {
		cloned := slices.Clone(cmd.Path)
		key := strings.Join(cloned, "\x00")
		if existing, ok := byKey[key]; ok {
			existing.AllowsArgs = existing.AllowsArgs || cmd.AllowsArgs
			byKey[key] = existing
			continue
		}
		byKey[key] = CommandTruth{
			Path:       cloned,
			AllowsArgs: cmd.AllowsArgs,
		}
	}
	out := make([]CommandTruth, 0, len(byKey))
	for _, cmd := range byKey {
		out = append(out, cmd)
	}
	slices.SortFunc(out, func(a, b CommandTruth) int {
		return cmp.Compare(strings.Join(a.Path, " "), strings.Join(b.Path, " "))
	})
	return out
}

func normalizeEndpoints(in []HTTPEndpointTruth) []HTTPEndpointTruth {
	if len(in) == 0 {
		return []HTTPEndpointTruth{}
	}
	seen := make(map[HTTPEndpointTruth]struct{}, len(in))
	out := make([]HTTPEndpointTruth, 0, len(in))
	for _, ep := range in {
		if _, ok := seen[ep]; ok {
			continue
		}
		seen[ep] = struct{}{}
		out = append(out, ep)
	}
	slices.SortFunc(out, func(a, b HTTPEndpointTruth) int {
		if c := cmp.Compare(a.Path, b.Path); c != 0 {
			return c
		}
		return cmp.Compare(a.Method, b.Method)
	})
	return out
}
