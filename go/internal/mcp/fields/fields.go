// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package fields

import (
	"errors"
	"fmt"
	"maps"

	toolcontract "github.com/eshu-hq/eshu/go/internal/mcp/contract/tool"
	queryfields "github.com/eshu-hq/eshu/go/internal/query/fields"
)

// ArgumentName is the tool argument that selects item fields.
const ArgumentName = "fields"

// Hint tells a caller how to shrink a truncated or budget-paged response.
const Hint = `pass fields (for example ["name","metadata.kind"]) to return only those fields of each item`

// Property returns a fresh input-schema property for the fields argument.
func Property() map[string]any {
	return map[string]any{
		"type":        "array",
		"items":       map[string]any{"type": "string"},
		"maxItems":    queryfields.MaxFields,
		"description": "Optional dot-path field names to include in each returned item (pagination and truth metadata are always preserved).",
	}
}

// Inject adds the fields property to every tool's input schema. It copies each
// schema and its properties, so a schema shared between definitions is never
// written. A tool whose schema is not an object map is left unchanged.
func Inject(tools []toolcontract.ToolDefinition) []toolcontract.ToolDefinition {
	for i := range tools {
		schema, ok := tools[i].InputSchema.(map[string]any)
		if !ok {
			continue
		}
		schema = maps.Clone(schema)
		properties, _ := schema["properties"].(map[string]any)
		copied := make(map[string]any, len(properties)+1)
		maps.Copy(copied, properties)
		copied[ArgumentName] = Property()
		schema["properties"] = copied
		tools[i].InputSchema = schema
	}
	return tools
}

// Split returns args without the fields argument and the fieldset it named.
// It never mutates args. A missing, null, or empty fields argument yields the
// empty Set; any other shape is an error.
func Split(args map[string]any) (map[string]any, queryfields.Set, error) {
	raw, present := args[ArgumentName]
	if !present {
		return args, queryfields.Set{}, nil
	}
	clean := maps.Clone(args)
	delete(clean, ArgumentName)
	var paths []string
	switch values := raw.(type) {
	case nil:
	case []string:
		paths = values
	case []any:
		paths = make([]string, len(values))
		for index, value := range values {
			path, ok := value.(string)
			if !ok {
				return clean, queryfields.Set{}, fmt.Errorf("fields[%d] must be a string", index)
			}
			paths[index] = path
		}
	default:
		return clean, queryfields.Set{}, errors.New("fields must be an array of strings")
	}
	set, err := queryfields.Parse(paths)
	return clean, set, err
}
