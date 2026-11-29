// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit

// StructuralAnswer is a structuralAnswers entry, for the seeded tests and the
// structural guards.
type StructuralAnswer struct{ entry structuralAnswer }

// NewStructuralAnswer builds an entry for a seeded test.
func NewStructuralAnswer(capability, table, reason string) StructuralAnswer {
	return StructuralAnswer{structuralAnswer{capability: capability, table: table, reason: reason}}
}

// StructuralAnswers returns the package's structural answers.
func StructuralAnswers() []StructuralAnswer {
	out := make([]StructuralAnswer, 0, len(structuralAnswers))
	for _, entry := range structuralAnswers {
		out = append(out, StructuralAnswer{entry})
	}
	return out
}

// Capability is the capability the entry promotes for.
func (a StructuralAnswer) Capability() string { return a.entry.capability }

// Table is the structural table the entry promotes.
func (a StructuralAnswer) Table() string { return a.entry.table }

// Reason says why the table answers the capability.
func (a StructuralAnswer) Reason() string { return a.entry.reason }

// PromoteStructuralWith is PromoteStructural with entries in place of
// structuralAnswers.
func PromoteStructuralWith(entries []StructuralAnswer, capability string, used Used) Used {
	raw := make([]structuralAnswer, 0, len(entries))
	for _, entry := range entries {
		raw = append(raw, entry.entry)
	}
	return promoteStructural(raw, capability, used)
}

// IsStructuralTable reports whether table is on the structural allow-list.
func IsStructuralTable(table string) bool {
	_, ok := structuralTables[table]
	return ok
}

// MutationWrite is a mutationWrites pin, for the seeded tests and the
// exercised-pin guard.
type MutationWrite struct{ pin mutationWrite }

// NewMutationWrite builds a pin for a seeded test.
func NewMutationWrite(statement, target, reason string) MutationWrite {
	return MutationWrite{mutationWrite{statement: statement, target: target, reason: reason}}
}

// MutationWrites returns the package's pinned writes.
func MutationWrites() []MutationWrite {
	out := make([]MutationWrite, 0, len(mutationWrites))
	for _, pin := range mutationWrites {
		out = append(out, MutationWrite{pin})
	}
	return out
}

// Statement is the pin's normalized statement fragment.
func (w MutationWrite) Statement() string { return w.pin.statement }

// Target is the table the pin exempts.
func (w MutationWrite) Target() string { return w.pin.target }

// Reason says why the write sits on a probed route.
func (w MutationWrite) Reason() string { return w.pin.reason }

// AppliedTo reports whether the pin exempts a write statement makes: the
// statement scrubs, writes the pin's target, and holds its fragment.
func (w MutationWrite) AppliedTo(statement Statement) bool {
	_, masked, err := scrub(statement.SQL)
	if err != nil {
		return false
	}
	writes, _, _ := writesOf(masked)
	normalized := normalizeSpace(masked)
	for _, write := range writes {
		if pinnedWrite([]mutationWrite{w.pin}, normalized, write.target) {
			return true
		}
	}
	return false
}

// ClassifyWithMutationWrites is Classify with pins in place of mutationWrites.
func ClassifyWithMutationWrites(pins []MutationWrite, statements ...Statement) Used {
	scope := censusScope{kindFree: kindFreeReads}
	for _, pin := range pins {
		scope.writes = append(scope.writes, pin.pin)
	}
	used := Used{Stores: map[string]string{}}
	for _, statement := range statements {
		classifyOne(statement, scope, &used)
	}
	return used
}
