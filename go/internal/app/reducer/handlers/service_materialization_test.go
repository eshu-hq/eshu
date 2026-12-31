// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package handlers

import (
	"context"
	"database/sql"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/reducer/container/image/identity"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
)

type containerImageTestBeginnerDB struct {
	*fake.ExecQueryer
}

func (b containerImageTestBeginnerDB) Begin(context.Context) (db.Transaction, error) {
	return containerImageTestTx{}, nil
}

type containerImageTestTx struct{}

func (containerImageTestTx) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return nil, nil
}

func (containerImageTestTx) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	return nil, nil
}

func (containerImageTestTx) Commit() error   { return nil }
func (containerImageTestTx) Rollback() error { return nil }

func TestContainerImageIdentityWriterFor(t *testing.T) {
	t.Parallel()

	if got := ContainerImageIdentityWriterFor(nil); got != nil {
		t.Fatalf("ContainerImageIdentityWriterFor(nil) = %T, want nil", got)
	}
	if got := ContainerImageIdentityWriterFor(&fake.ExecQueryer{}); got != nil {
		t.Fatalf("ContainerImageIdentityWriterFor(non-beginner) = %T, want nil", got)
	}
	got := ContainerImageIdentityWriterFor(containerImageTestBeginnerDB{ExecQueryer: &fake.ExecQueryer{}})
	writer, ok := got.(identity.PostgresContainerImageIdentitySupportWriter)
	if !ok {
		t.Fatalf("ContainerImageIdentityWriterFor(beginner) = %T, want PostgresContainerImageIdentitySupportWriter", got)
	}
	if writer.ActivationLookup == nil || writer.HeldSupportLoader == nil || writer.ClaimedExecer == nil {
		t.Fatalf("writer dependencies must all be wired: %+v", writer)
	}
}
