// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package core_test

import (
	core "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
	factstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/store"
)

// Compile-time checks pinning factstore.FactStore to the narrow cross-scope SSM ports.
var (
	_ core.SSMHostFactLoaderForTest            = factstore.FactStore{}
	_ core.SSMHostApplicationFactLoaderForTest = factstore.FactStore{}
)
