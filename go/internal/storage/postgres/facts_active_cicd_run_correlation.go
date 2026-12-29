// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
)

// ListActiveCICDRunCorrelationFacts loads active reducer-owned container image
// identity rows for the artifact digests or image refs observed in one CI/CD
// run generation.
func (s FactStore) ListActiveCICDRunCorrelationFacts(
	ctx context.Context,
	digests []string,
	imageRefs []string,
) ([]facts.Envelope, error) {
	return s.listCurrentContainerImageIdentitySupportFacts(ctx, containerImageIdentitySupportFactFilter{
		digests:   digests,
		imageRefs: imageRefs,
	})
}

// cleanStringFilterValues lives in internal/pgshared (Wave 1A-0, #13538);
// root callers keep the historical name through this alias until their own
// lane repoints them.
var cleanStringFilterValues = pgshared.CleanStringFilterValues
