// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package churned

import "time"

// Net-zero churn of the churnorig fixture: the baselined call site is
// gone and a brand-new one stands in a different function. The file's
// violation count is unchanged (one), but the identity differs, so the
// ratchet must report it.
func Release() time.Time { return time.Time{} }

func Sneaky() time.Time { return time.Now() } // want `direct time\.Now\(\) .*internal/contract/clock\.Clock`
