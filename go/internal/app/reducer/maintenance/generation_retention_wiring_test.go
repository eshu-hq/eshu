// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package maintenance

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/retention/generation"
)

func TestGenerationRetentionStoreWiresOverSQLDB(t *testing.T) {
	t.Parallel()

	_ = generation.NewGenerationRetentionStore(postgres.SQLDB{})
}
