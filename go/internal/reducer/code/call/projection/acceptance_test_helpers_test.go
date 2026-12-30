// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package projection

import (
	"github.com/eshu-hq/eshu/go/internal/reducer/intents/readiness"
	"github.com/eshu-hq/eshu/go/internal/reducer/intents/shared/model"
)

// acceptedGenerationFixed and readinessLookupFixed are local copies of the
// reducer root's own test helpers (acceptance_test_helpers_test.go). Go test
// files cannot share unexported symbols across a package boundary (issue
// #6061).

func acceptedGenerationFixed(generationID string, ok bool) model.AcceptedGenerationLookup {
	return func(model.AcceptanceKey) (string, bool) {
		return generationID, ok
	}
}

func readinessLookupFixed(ready, ok bool) readiness.ReadinessLookup {
	return func(readiness.PhaseKey, readiness.Phase) (bool, bool) {
		return ready, ok
	}
}
