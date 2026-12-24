// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package toolcatalog

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"sort"
	"sync"
)

// ToolDefinition describes one read-only MCP tool the satellite serves. The
// JSON shape matches the published sdk/go/apicontract tool-definition
// golden, so a definition marshals exactly as tools/list advertises it.
type ToolDefinition struct {
	Name        string           `json:"name"`
	Description string           `json:"description"`
	InputSchema any              `json:"inputSchema"`
	Annotations *ToolAnnotations `json:"annotations,omitempty"`
	// OutputSchema is the optional MCP structured-result schema.
	OutputSchema any `json:"outputSchema,omitempty"`
}

// ToolAnnotations carries the optional MCP tool annotations. They are client
// hints about a tool's behavior, never an authorization control.
type ToolAnnotations struct {
	Title           string `json:"title,omitempty"`
	ReadOnlyHint    *bool  `json:"readOnlyHint,omitempty"`
	DestructiveHint *bool  `json:"destructiveHint,omitempty"`
	IdempotentHint  *bool  `json:"idempotentHint,omitempty"`
	OpenWorldHint   *bool  `json:"openWorldHint,omitempty"`
}

// queryParam records how one query-string key is sourced at dispatch time:
// from the named tool argument when present, else the recorded constant
// default (when one was captured), else omitted so the handler default wins.
type queryParam struct {
	Key   string `json:"key"`
	Arg   string `json:"arg,omitempty"`
	Const string `json:"const,omitempty"`
}

// bodyKey records how one top-level JSON body key is sourced: from the named
// tool argument when present, else the recorded constant (derived keys the
// route builders always sent), else omitted.
type bodyKey struct {
	Key   string          `json:"key"`
	Arg   string          `json:"arg,omitempty"`
	Const json.RawMessage `json:"const,omitempty"`
}

// routeVariant is an alternate route selected by one discriminator
// argument's value (for example analyze_code_relationships' query_type).
// When no variant matches, the entry's base route is used, mirroring the
// default arm of the satellite's selector.
type routeVariant struct {
	Arg      string       `json:"arg"`
	Values   []string     `json:"values"`
	Method   string       `json:"method"`
	Path     string       `json:"path"`
	Query    []queryParam `json:"query,omitempty"`
	BodyKeys []bodyKey    `json:"body_keys,omitempty"`
}

// toolEntry is one artifact row: the advertised definition plus the HTTP
// route the tool resolves to.
type toolEntry struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"input_schema"`
	Method      string          `json:"method"`
	Path        string          `json:"path"`
	Query       []queryParam    `json:"query,omitempty"`
	BodyKeys    []bodyKey       `json:"body_keys,omitempty"`
	Variants    []routeVariant  `json:"variants,omitempty"`
}

// artifact is the on-disk shape of tools.generated.json.
type artifact struct {
	Version string      `json:"version"`
	Tools   []toolEntry `json:"tools"`
}

//go:embed tools.generated.json
var artifactJSON []byte

var (
	loadOnce  sync.Once
	loaded    []toolEntry
	byName    map[string]toolEntry
	loadError error
)

// entries parses the embedded artifact once. A malformed artifact is a
// build-time defect, so the error is cached and surfaced by every caller
// instead of panicking at init.
func entries() ([]toolEntry, error) {
	loadOnce.Do(func() {
		var a artifact
		if err := json.Unmarshal(artifactJSON, &a); err != nil {
			loadError = fmt.Errorf("toolcatalog: parse embedded artifact: %w", err)
			return
		}
		if len(a.Tools) == 0 {
			loadError = fmt.Errorf("toolcatalog: embedded artifact carries no tools")
			return
		}
		byName = make(map[string]toolEntry, len(a.Tools))
		for _, t := range a.Tools {
			if _, dup := byName[t.Name]; dup {
				loadError = fmt.Errorf("toolcatalog: duplicate tool %q in artifact", t.Name)
				return
			}
			// A malformed body-key constant must fail the load loudly;
			// Resolve would otherwise silently drop the key at dispatch.
			bodyKeySets := [][]bodyKey{t.BodyKeys}
			for _, variant := range t.Variants {
				bodyKeySets = append(bodyKeySets, variant.BodyKeys)
			}
			for _, keys := range bodyKeySets {
				for _, b := range keys {
					if len(b.Const) > 0 && !json.Valid(b.Const) {
						loadError = fmt.Errorf("toolcatalog: tool %q body key %q has malformed const JSON %q", t.Name, b.Key, b.Const)
						return
					}
				}
			}
			byName[t.Name] = t
		}
		loaded = a.Tools
	})
	return loaded, loadError
}

// ReadOnlyTools returns every read-only tool definition in artifact order
// (the registration order the registry advertised at capture time). It
// panics only if the embedded artifact is malformed, which the package
// tests pin at build time.
func ReadOnlyTools() []ToolDefinition {
	tools, err := entries()
	if err != nil {
		panic(err)
	}
	out := make([]ToolDefinition, 0, len(tools))
	for _, t := range tools {
		var schema any
		if len(t.InputSchema) > 0 {
			if err := json.Unmarshal(t.InputSchema, &schema); err != nil {
				panic(fmt.Errorf("toolcatalog: tool %q input schema: %w", t.Name, err))
			}
		}
		out = append(out, ToolDefinition{Name: t.Name, Description: t.Description, InputSchema: schema})
	}
	return out
}

// Names returns the sorted tool names in the catalog.
func Names() []string {
	tools, err := entries()
	if err != nil {
		panic(err)
	}
	names := make([]string, 0, len(tools))
	for _, t := range tools {
		names = append(names, t.Name)
	}
	sort.Strings(names)
	return names
}

// Lookup returns the definition for one tool name. It unmarshals only
// that tool's input schema instead of every tool's.
func Lookup(name string) (ToolDefinition, bool) {
	if _, err := entries(); err != nil {
		panic(err)
	}
	entry, ok := byName[name]
	if !ok {
		return ToolDefinition{}, false
	}
	var schema any
	if len(entry.InputSchema) > 0 {
		if err := json.Unmarshal(entry.InputSchema, &schema); err != nil {
			panic(fmt.Errorf("toolcatalog: tool %q input schema: %w", entry.Name, err))
		}
	}
	return ToolDefinition{Name: entry.Name, Description: entry.Description, InputSchema: schema}, true
}
