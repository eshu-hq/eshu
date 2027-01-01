// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package core_test

import (
	core "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
	factstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/store"
)

// The handler reaches the cross-scope SSM host reader through a runtime type
// assertion (h.FactLoader.(ssmHostFactLoader)). If factstore.FactStore stopped
// satisfying it the stage would be skipped silently, the pass would count as
// complete, and every host-anchored finding would never form. This assertion
// turns that drift into a compile error on every PR.
var _ core.SSMHostFactLoaderForTest = factstore.FactStore{}
