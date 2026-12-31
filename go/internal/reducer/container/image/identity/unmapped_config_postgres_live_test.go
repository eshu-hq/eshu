// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package identity_test

import (
	"database/sql"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/reducer/container/image/identity"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	pgcontainerimage "github.com/eshu-hq/eshu/go/internal/storage/postgres/containerimage"
)

func TestPostgresContainerImageIdentityHandlerKeepsUnmappedConfigWarningRepository(t *testing.T) {
	identity.RunUnmappedConfigWarningRepositoryProof(t, func(db *sql.DB) identity.ContainerImageIdentityActivationEpochLookup {
		return pgcontainerimage.NewContainerImageIdentityScopeStateStore(postgres.SQLDB{DB: db})
	})
}
