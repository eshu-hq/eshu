// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package canonical

// MaxIndexedKeyBytes is the largest UTF-8 byte length the canonical write
// admits for the string part of one graph index key.
const MaxIndexedKeyBytes = 8000

// IndexValuePrefixBytes bounds the value excerpt in oversized-key records.
const IndexValuePrefixBytes = 64

// ModuleImportKey returns the identity key of the canonical import-graph Module.
func ModuleImportKey(name, language string) string {
	return name + "@" + language
}

// OversizedIndexKey records one node row DropOversizedIndexKeys removed.
type OversizedIndexKey struct {
	Label       string
	Property    string
	KeyBytes    int
	EntityID    string
	FilePath    string
	ValuePrefix string
}

// DropOversizedIndexKeys removes every row whose indexed graph key would exceed
// MaxIndexedKeyBytes and returns the reduced materialization plus records.
func DropOversizedIndexKeys(mat CanonicalMaterialization) (CanonicalMaterialization, []OversizedIndexKey) {
	var dropped []OversizedIndexKey
	mat.Modules = filterRows(mat.Modules, func(m ModuleRow) bool {
		key := ModuleImportKey(m.Name, m.Language)
		if len(key) <= MaxIndexedKeyBytes {
			return true
		}
		dropped = append(dropped, OversizedIndexKey{
			Label: "Module", Property: "import_key", KeyBytes: len(key), ValuePrefix: IndexValuePrefix(key),
		})
		return false
	})
	mat.Entities = filterRows(mat.Entities, func(e EntityRow) bool {
		if !nameAndPathOversized(e.EntityName, e.FilePath) {
			return true
		}
		dropped = append(dropped, nameAndPathRecord(e.Label, e.EntityName, e.FilePath, e.EntityID))
		return false
	})
	mat.Parameters = filterRows(mat.Parameters, func(p ParameterRow) bool {
		if nameAndPathOversized(p.ParamName, p.FilePath) {
			dropped = append(dropped, nameAndPathRecord("Parameter", p.ParamName, p.FilePath, ""))
			return false
		}
		return !nameAndPathOversized(p.FunctionName, p.FilePath)
	})
	mat.Imports = filterRows(mat.Imports, func(i ImportRow) bool {
		return len(ModuleImportKey(i.ModuleName, i.ModuleLanguage)) <= MaxIndexedKeyBytes
	})
	mat.ClassMembers = filterRows(mat.ClassMembers, func(c ClassMemberRow) bool {
		return !nameAndPathOversized(c.ClassName, c.FilePath) && !nameAndPathOversized(c.FunctionName, c.FilePath)
	})
	mat.NestedFuncs = filterRows(mat.NestedFuncs, func(n NestedFunctionRow) bool {
		return !nameAndPathOversized(n.OuterName, n.FilePath) && !nameAndPathOversized(n.InnerName, n.FilePath)
	})
	return mat, dropped
}

func filterRows[T any](rows []T, keep func(T) bool) []T {
	for i := range rows {
		if keep(rows[i]) {
			continue
		}
		out := make([]T, i, len(rows)-1)
		copy(out, rows[:i])
		for _, row := range rows[i+1:] {
			if keep(row) {
				out = append(out, row)
			}
		}
		return out
	}
	return rows
}

func nameAndPathOversized(name, path string) bool {
	return len(name)+len(path) > MaxIndexedKeyBytes
}

func nameAndPathRecord(label, name, path, entityID string) OversizedIndexKey {
	property, value := "name", name
	if len(path) > len(name) {
		property, value = "path", path
	}
	return OversizedIndexKey{
		Label:       label,
		Property:    property,
		KeyBytes:    len(name) + len(path),
		EntityID:    entityID,
		FilePath:    path,
		ValuePrefix: IndexValuePrefix(value),
	}
}

// IndexValuePrefix returns at most IndexValuePrefixBytes of s without splitting a rune.
func IndexValuePrefix(s string) string {
	if len(s) <= IndexValuePrefixBytes {
		return s
	}
	for i := IndexValuePrefixBytes; i > 0; i-- {
		if (s[i] & 0xC0) != 0x80 {
			return s[:i]
		}
	}
	return s[:IndexValuePrefixBytes]
}
