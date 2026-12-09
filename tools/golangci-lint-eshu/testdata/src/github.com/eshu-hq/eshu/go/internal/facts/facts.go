// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package facts

type FactKindTruthProfile string

const (
	FactKindTruthDeterministic    FactKindTruthProfile = "deterministic"
	FactKindTruthProviderGated    FactKindTruthProfile = "provider_gated"
	FactKindTruthFixtureGated     FactKindTruthProfile = "fixture_gated"
	FactKindTruthOptionalSemantic FactKindTruthProfile = "optional_semantic"
)
