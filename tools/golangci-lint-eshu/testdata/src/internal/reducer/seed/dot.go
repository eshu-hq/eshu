// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package seed

import . "time" // want `dot-import .*internal/contract/clock\.Clock`

func BadDot() Time { return Now() } // want `direct time\.Now\(\) .*internal/contract/clock\.Clock`
