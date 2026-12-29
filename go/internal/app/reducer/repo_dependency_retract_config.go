// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import "github.com/eshu-hq/eshu/go/internal/app/reducer/maintenance"

func loadRepoDependencyRetractStatementTiming(getenv func(string) string) bool {
	return maintenance.LoadBoolOrDefault(getenv, repoDependencyRetractStatementTimingEnv, false)
}
