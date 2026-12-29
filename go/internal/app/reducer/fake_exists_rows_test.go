// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"database/sql"
	"fmt"
)

// fakeEmptyRows models a successful query with no result rows.
type fakeEmptyRows struct{}

func (*fakeEmptyRows) Next() bool        { return false }
func (*fakeEmptyRows) Scan(...any) error { return nil }
func (*fakeEmptyRows) Err() error        { return nil }
func (*fakeEmptyRows) Close() error      { return nil }

// fakeExistsRows returns a single boolean row, modeling a `SELECT EXISTS(...)`
// query result. It is used by fakeReducerDB.QueryContext (main_test.go) to
// answer the CodeValueFlowBackfillStateStore.IsComplete check the
// ProjectedSourceEdgeBackfiller issues at buildReducerService startup.
type fakeExistsRows struct {
	value bool
	read  bool
}

func (r *fakeExistsRows) Next() bool {
	if r.read {
		return false
	}
	r.read = true
	return true
}

func (r *fakeExistsRows) Scan(dest ...any) error {
	if len(dest) != 1 {
		return fmt.Errorf("scan: got %d dest, want 1", len(dest))
	}
	b, ok := dest[0].(*bool)
	if !ok {
		return fmt.Errorf("unsupported scan dest type %T", dest[0])
	}
	*b = r.value
	return nil
}

func (r *fakeExistsRows) Err() error   { return nil }
func (r *fakeExistsRows) Close() error { return nil }

// fakeGenerationRows returns a single row, modeling the active_generation_id
// lookup on ingestion_scopes that the generation-freshness guard issues.
// value is the generation id the fake DB reports as active.
type fakeGenerationRows struct {
	value *string
	read  bool
}

func (r *fakeGenerationRows) Next() bool {
	if r.read {
		return false
	}
	r.read = true
	return true
}

func (r *fakeGenerationRows) Scan(dest ...any) error {
	// The freshness check (generationFreshnessSQL) scans three columns:
	// active_generation_id, the intent generation's status, and whether it
	// sorts after the active generation. The fake reports the intent's
	// generation as the active one, so the extra columns read "active" and
	// false.
	if len(dest) == 3 {
		status, ok := dest[1].(*sql.NullString)
		if !ok {
			return fmt.Errorf("unsupported status scan dest type %T", dest[1])
		}
		status.Valid, status.String = true, "active"
		newer, ok := dest[2].(*bool)
		if !ok {
			return fmt.Errorf("unsupported newer scan dest type %T", dest[2])
		}
		*newer = false
		dest = dest[:1]
	}
	if len(dest) != 1 {
		return fmt.Errorf("scan: got %d dest, want 1 or 3", len(dest))
	}
	switch d := dest[0].(type) {
	case *sql.NullString:
		if r.value != nil {
			d.Valid = true
			d.String = *r.value
		} else {
			d.Valid = false
		}
	case *string:
		if r.value != nil {
			*d = *r.value
		}
	default:
		return fmt.Errorf("unsupported scan dest type %T", dest[0])
	}
	return nil
}

func (r *fakeGenerationRows) Err() error   { return nil }
func (r *fakeGenerationRows) Close() error { return nil }

// fakeCountRows returns a single int64 row, modeling a `SELECT count(*)`
// query result (e.g. countFailedGenerationRepositoryScopesSQL, issued by
// SeedSearchVectorScopeState at reducer startup).
type fakeCountRows struct {
	value int64
	read  bool
}

// fakeWakeCountRows returns the one-row (reopened, cleared) result of a
// #10876 waiting-wake statement. Startup wiring tests park no waits, so the
// wake is a no-op (0, 0).
type fakeWakeCountRows struct {
	read bool
}

func (r *fakeWakeCountRows) Next() bool {
	if r.read {
		return false
	}
	r.read = true
	return true
}

func (r *fakeWakeCountRows) Scan(dest ...any) error {
	if len(dest) != 2 {
		return fmt.Errorf("scan: got %d dest, want 2", len(dest))
	}
	for _, d := range dest {
		count, ok := d.(*int64)
		if !ok {
			return fmt.Errorf("unsupported scan dest type %T", d)
		}
		*count = 0
	}
	return nil
}

func (r *fakeWakeCountRows) Err() error   { return nil }
func (r *fakeWakeCountRows) Close() error { return nil }

func (r *fakeCountRows) Next() bool {
	if r.read {
		return false
	}
	r.read = true
	return true
}

func (r *fakeCountRows) Scan(dest ...any) error {
	if len(dest) != 1 {
		return fmt.Errorf("scan: got %d dest, want 1", len(dest))
	}
	d, ok := dest[0].(*int64)
	if !ok {
		return fmt.Errorf("unsupported scan dest type %T", dest[0])
	}
	*d = r.value
	return nil
}

func (r *fakeCountRows) Err() error   { return nil }
func (r *fakeCountRows) Close() error { return nil }
