// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package sbom_test

import (
	sbomattest "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/sbom"
	factstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/store"
)

// The handler reaches the cross-scope SSM host reader through a runtime type
// assertion (h.FactLoader.(ssmHostAttachmentLoader)). If
// factstore.FactStore stopped satisfying it the stage would be skipped
// silently, the pass would count as complete, and every host attachment
// would fail closed as unknown_subject. This assertion turns that drift
// into a compile error on every PR.
var _ sbomattest.SSMHostAttachmentLoaderForTest = factstore.FactStore{}
