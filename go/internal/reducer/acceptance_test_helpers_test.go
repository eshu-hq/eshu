// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"github.com/eshu-hq/eshu/go/internal/reducer/intents/readiness"
	"github.com/eshu-hq/eshu/go/internal/reducer/intents/shared/model"
)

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
