// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package core_test

import (
	core "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
)

// Compile-time checks pinning postgres.FactStore to the narrow cross-scope SSM ports.
var (
	_ core.SSMHostFactLoaderForTest            = postgres.FactStore{}
	_ core.SSMHostApplicationFactLoaderForTest = postgres.FactStore{}
)
