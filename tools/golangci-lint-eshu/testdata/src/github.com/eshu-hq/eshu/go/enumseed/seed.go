// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package enumseed

import "github.com/eshu-hq/eshu/go/internal/facts"

func Bad(p facts.FactKindTruthProfile) int {
	switch p { // want `switch over facts\.FactKindTruthProfile is missing cases: FactKindTruthFixtureGated, FactKindTruthOptionalSemantic`
	case facts.FactKindTruthDeterministic:
		return 1
	case facts.FactKindTruthProviderGated:
		return 2
	default:
		return 0
	}
}

func Good(p facts.FactKindTruthProfile) int {
	switch p {
	case facts.FactKindTruthDeterministic:
		return 1
	case facts.FactKindTruthProviderGated, facts.FactKindTruthFixtureGated:
		return 2
	case facts.FactKindTruthOptionalSemantic:
		return 3
	default:
		return 0
	}
}
