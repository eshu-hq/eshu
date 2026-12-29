// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pgshared_test

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
)

// TestDeriveCollectorInstanceProjection covers the scan-interval branches.
func TestDeriveCollectorInstanceProjection(t *testing.T) {
	t.Parallel()
	unset := pgshared.DeriveCollectorInstanceProjection("{}", sql.NullString{})
	if unset.ScanIntervalSet || unset.ScanIntervalMalformed {
		t.Fatalf("unset interval = %+v, want neither set nor malformed", unset)
	}
	if got := unset.ScanIntervalNanoseconds(); got.Valid {
		t.Fatalf("unset nanoseconds = %+v, want invalid", got)
	}
	set := pgshared.DeriveCollectorInstanceProjection("{}", sql.NullString{String: `"15m"`, Valid: true})
	if !set.ScanIntervalSet || set.ScanIntervalMalformed {
		t.Fatalf("valid interval = %+v, want set", set)
	}
	if got := set.ScanIntervalNanoseconds(); !got.Valid || got.Int64 <= 0 {
		t.Fatalf("set nanoseconds = %+v, want positive valid", got)
	}
	bad := pgshared.DeriveCollectorInstanceProjection("{}", sql.NullString{String: `"bogus"`, Valid: true})
	if bad.ScanIntervalSet || !bad.ScanIntervalMalformed {
		t.Fatalf("malformed interval = %+v, want malformed only", bad)
	}
}

// TestCollectorInstanceConfigurationSHA256 pins the digest length and stability.
func TestCollectorInstanceConfigurationSHA256(t *testing.T) {
	t.Parallel()
	a := pgshared.CollectorInstanceConfigurationSHA256(`{"kind":"git"}`)
	b := pgshared.CollectorInstanceConfigurationSHA256(`{"kind":"git"}`)
	c := pgshared.CollectorInstanceConfigurationSHA256(`{"kind":"aws"}`)
	if len(a) != 32 || string(a) != string(b) || string(a) == string(c) {
		t.Fatal("SHA256 digest is unstable, wrong length, or input-insensitive")
	}
}

// TestCanonicalizeCollectorConfigurations covers ordering and failure branches.
func TestCanonicalizeCollectorConfigurations(t *testing.T) {
	t.Parallel()
	empty, err := pgshared.CanonicalizeCollectorConfigurations(context.Background(), &fake.ExecQueryer{}, nil)
	if err != nil || empty != nil {
		t.Fatalf("empty documents = %v, %v; want nil, nil", empty, err)
	}
	rows := fake.Rows{Data: [][]any{
		{int64(1), "{}", sql.NullString{}},
		{int64(2), `{"a":1}`, sql.NullString{String: `"1h"`, Valid: true}},
	}}
	got, err := pgshared.CanonicalizeCollectorConfigurations(context.Background(), &fake.ExecQueryer{QueryResponses: []fake.Rows{rows}}, []string{"{}", `{"a":1}`})
	if err != nil || len(got) != 2 || got[1].Text != `{"a":1}` {
		t.Fatalf("canonical rows = %+v, %v; want two in order", got, err)
	}
	badOrder := fake.Rows{Data: [][]any{{int64(2), "{}", sql.NullString{}}}}
	_, err = pgshared.CanonicalizeCollectorConfigurations(context.Background(), &fake.ExecQueryer{QueryResponses: []fake.Rows{badOrder}}, []string{"{}"})
	if err == nil {
		t.Fatal("out-of-order row = nil error, want error")
	}
	if got, want := err.Error(), "row 2 arrived at position 1"; !strings.Contains(got, want) {
		t.Fatalf("out-of-order error = %q, want it to contain %q", got, want)
	}
	sentinel := errors.New("canonical read failed")
	if _, err := pgshared.CanonicalizeCollectorConfigurations(context.Background(), &fake.ExecQueryer{QueryResponses: []fake.Rows{{FailWith: sentinel}}}, []string{"{}"}); !errors.Is(err, sentinel) {
		t.Fatalf("query error = %v, want wrapped sentinel", err)
	}
	iterRows := fake.Rows{Data: [][]any{{int64(1), "{}", sql.NullString{}}}, IterErr: sentinel}
	if _, err := pgshared.CanonicalizeCollectorConfigurations(context.Background(), &fake.ExecQueryer{QueryResponses: []fake.Rows{iterRows}}, []string{"{}"}); !errors.Is(err, sentinel) {
		t.Fatalf("iteration error = %v, want wrapped sentinel", err)
	}
	scanRows := &stubRows{scanErr: sentinel}
	if _, err := pgshared.CanonicalizeCollectorConfigurations(context.Background(), stubQueryer{rows: scanRows}, []string{"{}"}); !errors.Is(err, sentinel) {
		t.Fatalf("scan error = %v, want wrapped sentinel", err)
	}
}
