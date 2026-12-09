// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package churnorig

import "time"

// Baselined call site (mirrors the reviewer's claim_pacing_release.go
// scenario): its identity is injected into the baseline by the churn
// test, so no diagnostic is expected here.
func Release() time.Time { return time.Now() }
