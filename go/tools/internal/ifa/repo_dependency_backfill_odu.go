// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ifa

import (
	"github.com/eshu-hq/eshu/go/internal/testutil/repodepfixture"
	"github.com/eshu-hq/eshu/go/tools/internal/ifa/familyodu"
)

const repoDependencyBackfillOduName = repodepfixture.BackfillProofOduName

// RepoDependencyBackfillProofOdu returns the lazy, retained-shape Ifá scenario
// for proving relationship-backfill query candidates. It wraps
// repodepfixture.BackfillProofFacts so parent-module Postgres proofs and Ifá
// share one canonical fixture definition.
func RepoDependencyBackfillProofOdu() familyodu.Odu {
	return familyodu.Odu{
		Name:  repoDependencyBackfillOduName,
		Facts: repodepfixture.BackfillProofFacts(),
	}
}
