// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pgshared

import "fmt"

// ProjectorWorkItemID is the id the Ack passes to activation.Insert; activation's
// catchUpQuery builds it in SQL too (TestActivationObligationCatchUpLive pins both).
func ProjectorWorkItemID(scopeID string, generationID string) string {
	return fmt.Sprintf("projector_%s_%s", scopeID, generationID)
}
