// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"fmt"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	factload "github.com/eshu-hq/eshu/go/internal/reducer/facts/load"
	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// Test-local copies of leaf test helpers the root proofs still share after
// the supply fanout/evidence split. Keep in step with the leaf originals.

type fillLogEntry struct {
	tx    int
	query string
	args  []any
}

func fillIDs(arg any) []string {
	ids, ok := arg.(*array.StringArray)
	if !ok {
		panic(fmt.Sprintf("fill update bound %T, want *array.StringArray", arg))
	}
	return []string(*ids)
}

type massProbeTx struct{ *fakeExecQueryer }

func (massProbeTx) Commit() error   { return nil }
func (massProbeTx) Rollback() error { return nil }

type massProbeBeginner struct{ tx massProbeTx }

func (b massProbeBeginner) Begin(context.Context) (db.Transaction, error) { return b.tx, nil }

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

type flagRows struct {
	flags []bool
	at    int
}

func (r *flagRows) Next() bool { r.at++; return r.at <= len(r.flags) }
func (r *flagRows) Scan(dest ...any) error {
	*dest[0].(*bool) = r.flags[r.at-1]
	return nil
}
func (*flagRows) Err() error   { return nil }
func (*flagRows) Close() error { return nil }

// staticOnlyExpansion returns the canned envelopes as a complete static
// load without touching the database, so the proof isolates the loader's
// protection-engagement decision from evidence availability.
func staticOnlyExpansion(envelopes []facts.Envelope) supplychaincore.AuthorizedStaticSupplyChainImpactExpansion {
	return func(context.Context, factload.FactLoader, []facts.Envelope) (supplychaincore.AuthorizedStaticSupplyChainImpactLoad, error) {
		return supplychaincore.AuthorizedStaticSupplyChainImpactLoad{
			Envelopes:            envelopes,
			SuppressionEnvelopes: envelopes,
			Complete:             true,
			CoverageReason:       "",
		}, nil
	}
}

func onboardingProofIntent() reducercontract.Intent {
	return reducercontract.Intent{
		ScopeID:      "onboarding-proof-scope",
		GenerationID: "onboarding-proof-generation-1",
		Domain:       reducercontract.DomainSupplyChainImpact,
	}
}

func upsertArgStrings(t *testing.T, arg any) []string {
	switch values := arg.(type) {
	case array.StringArray:
		return []string(values)
	case *array.StringArray:
		return []string(*values)
	}
	if t != nil {
		t.Helper()
		t.Fatalf("argument %#v is not an array.StringArray", arg)
	}
	panic(fmt.Sprintf("argument %#v is not an array.StringArray", arg))
}

func lessKey(a, b [3]string) bool {
	for i := range a {
		if a[i] != b[i] {
			return a[i] < b[i]
		}
	}
	return false
}

func checkPlainStaticLoad(t *testing.T, loaded supplychaincore.AuthorizedSupplyChainImpactLoad) {
	t.Helper()
	if !loaded.Complete {
		t.Fatalf("loader Complete = false, want true: a store without installed policy must stay on the plain static path, not report incomplete coverage")
	}
	if loaded.ProtectionEngaged {
		t.Fatalf("loader ProtectionEngaged = true with no installed role policy: the admitted set would dead-letter in authorize")
	}
	if len(loaded.StaticEnvelopes) != 1 || loaded.StaticEnvelopes[0].FactID != "onboarding-static-fact-1" {
		t.Fatalf("loader dropped the static envelopes on the unprotected path: %+v", loaded.StaticEnvelopes)
	}
	if len(loaded.Targets) != 0 || len(loaded.ScanPublications) != 0 {
		t.Fatalf("loader admitted targets with no installed role policy: %+v", loaded.ScanPublications)
	}
}
