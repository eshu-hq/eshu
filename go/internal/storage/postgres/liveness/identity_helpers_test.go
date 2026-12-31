// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package liveness

import (
	"context"

	"github.com/eshu-hq/eshu/go/internal/facts"
	identity "github.com/eshu-hq/eshu/go/internal/reducer/container/image/identity"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

type execQueryerWithoutReadSnapshot struct {
	db.ExecQueryer
}

type fakeRetryLSNReader struct {
	attempts int
	queryers []db.Queryer
}

func (r *fakeRetryLSNReader) ReadAtOrAfterLSN(ctx context.Context, _ string, fn func(context.Context, db.Queryer) error) error {
	for i, q := range r.queryers {
		r.attempts++
		err := fn(ctx, q)
		if err == nil {
			return nil
		}
		if i == len(r.queryers)-1 {
			return err
		}
	}
	return nil
}

type handlerFactLoader struct {
	store *testFactStore
}

func (handlerFactLoader) ListFacts(context.Context, string, string) ([]facts.Envelope, error) {
	return nil, nil
}

func (l handlerFactLoader) ListActiveContainerImageIdentityFacts(ctx context.Context) ([]facts.Envelope, error) {
	return l.store.ListActiveContainerImageIdentityFacts(ctx)
}

type countingIdentityWriter struct {
	writes int
}

func (*countingIdentityWriter) ContainerImageIdentityActivationEpoch(context.Context, string, string) (int64, error) {
	return 1, nil
}

func (w *countingIdentityWriter) WriteContainerImageIdentityDecisions(
	context.Context,
	identity.ContainerImageIdentityWrite,
) (identity.ContainerImageIdentityWriteResult, error) {
	w.writes++
	return identity.ContainerImageIdentityWriteResult{}, nil
}
