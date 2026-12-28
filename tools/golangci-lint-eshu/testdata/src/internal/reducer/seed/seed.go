// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package seed

import "time"

func Bad() time.Time { return time.Now() } // want `direct time\.Now\(\) .*internal/contract/clock\.Clock`

func BadUTC() time.Time { return time.Now().UTC() } // want `direct time\.Now\(\) .*internal/contract/clock\.Clock`
