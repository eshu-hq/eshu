// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package seed

import tm "time"

func Bad() tm.Time { return tm.Now() } // want `direct time\.Now\(\) .*internal/contract/clock\.Clock`
