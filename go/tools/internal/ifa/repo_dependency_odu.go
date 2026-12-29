// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ifa

import (
	"github.com/eshu-hq/eshu/go/internal/testutil/repodepfixture"
	"github.com/eshu-hq/eshu/go/tools/internal/ifa/familyodu"
)

const repoDependencyConcurrencyOduName = repodepfixture.ConcurrencyOduName

// repoDependencyConcurrencyOdu supplies the production relationship extractor
// with eight independently scoped source repositories. Four sources converge
// on one replay target, two form a reciprocal pair, and two remain disjoint.
func repoDependencyConcurrencyOdu() familyodu.CatalogOdu {
	return familyodu.CatalogOdu{
		Odu: familyodu.Odu{
			Name:  repoDependencyConcurrencyOduName,
			Facts: repodepfixture.ConcurrencyFacts(),
		},
		Detail: "eight independently scoped Terraform app_repo sources with four-way target fan-in, one reciprocal pair, and two disjoint targets",
	}
}
