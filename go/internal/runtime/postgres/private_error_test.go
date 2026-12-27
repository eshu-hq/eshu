// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

type terminalErrorDriver struct{}

func (terminalErrorDriver) Open(string) (driver.Conn, error) { return nil, errors.New("unused") }

type metadataCause struct{ user, database, host string }

type metadataConnector struct{ cause error }

func (c metadataConnector) Connect(context.Context) (driver.Conn, error) { return nil, c.cause }
func (metadataConnector) Driver() driver.Driver                          { return terminalErrorDriver{} }

func (e metadataCause) Error() string {
	return "user=" + e.user + " dbname=" + e.database + " host=" + e.host
}

func TestPrivateFailureFormatsAndUnwrapsTypedCause(t *testing.T) {
	cause := metadataCause{user: "private_user", database: "private_db", host: "private_host"}
	joined := privateFailure(failureReaderBorrow, errors.Join(ErrReaderUnavailable, cause))
	if !errors.Is(joined, ErrReaderUnavailable) {
		t.Fatal("reader classification lost")
	}
	for _, err := range []error{joined, privateFailure(failureReaderBorrow, cause)} {
		var typed metadataCause
		if !errors.As(err, &typed) || typed != cause {
			t.Fatalf("private typed cause lost: %+v", typed)
		}
		for _, format := range []string{"%v", "%s", "%+v", "%#v"} {
			got := fmt.Sprintf(format, err)
			if strings.Contains(got, "private_") {
				t.Errorf("format %s exposed backend metadata: %s", format, got)
			}
		}
		if got := fmt.Errorf("route: %w", err).Error(); strings.Contains(got, "private_") {
			t.Errorf("wrapped public error exposed backend metadata: %s", got)
		}
	}
}

func TestReaderBorrowAndPingKeepMetadataPrivate(t *testing.T) {
	cause := metadataCause{user: "private_user", database: "private_db", host: "private_host"}
	failingPool := sql.OpenDB(metadataConnector{cause: cause})
	defer failingPool.Close()
	access := &Access{writer: failingPool, reader: failingPool, replayTimeout: time.Second}
	check := func(label string, err error, marker error) {
		t.Helper()
		if !errors.Is(err, marker) {
			t.Fatalf("%s lost classification: %v", label, err)
		}
		var typed metadataCause
		if !errors.As(err, &typed) || typed != cause {
			t.Fatalf("%s lost private typed cause", label)
		}
		if strings.Contains(err.Error(), "private_") {
			t.Errorf("%s exposed backend metadata: %v", label, err)
		}
	}
	_, err := access.borrowLSNFencedFrom(t.Context(), failingPool, nil)
	check("reader borrow", err, ErrReaderUnavailable)
	if err := access.Ping(t.Context()); err == nil || strings.Contains(err.Error(), "private_") {
		t.Fatalf("writer ping leaked or succeeded: %v", err)
	}
}

func TestReaderDomainErrorsRemainClassified(t *testing.T) {
	if err := replayContextError(context.DeadlineExceeded); !errors.Is(err, ErrReaderStale) || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("stale deadline: %v", err)
	}
	if err := replayContextError(context.Canceled); !errors.Is(err, context.Canceled) || errors.Is(err, ErrReaderStale) {
		t.Fatalf("canceled replay: %v", err)
	}
	for _, tc := range []struct {
		site     failureSite
		wantSite string
	}{
		{failureWriterIdentity, "writer-identity"},
		{failureWriterPing, "writer-ping"},
		{failureReaderPing, "reader-ping"},
		{failureReaderBorrow, "reader-borrow"},
		{failureReaderIdentity, "reader-identity"},
		{failurePoolClose, "pool-close"},
		{failureSite(255), "unknown"},
	} {
		err := privateFailure(tc.site, errors.New("secret-cause"))
		if strings.Contains(err.Error(), "secret-cause") {
			t.Fatalf("site %d leaked cause: %s", tc.site, err.Error())
		}
		if got := openFailureSite(err); got != tc.wantSite {
			t.Fatalf("openFailureSite(%d) = %q, want %q", tc.site, got, tc.wantSite)
		}
	}
	if got := openFailureSite(errors.New("plain")); got != "unknown" {
		t.Fatalf("openFailureSite(plain) = %q, want unknown", got)
	}
}

func TestAccessPingAndFleetBorrowPaths(t *testing.T) {
	t.Run("single pool healthy and latched and permit canceled", func(t *testing.T) {
		pool := sql.OpenDB(idleConnector{})
		defer pool.Close()
		lineage := newWriterLineage(physicalIdentity{systemID: "7", database: "eshu", incarnation: "1"}, lineageObservation{timeline: "00000001", flush: 1}, nil)
		permits := make(chan struct{}, 1)
		permits <- struct{}{}
		access := &Access{writer: pool, reader: pool, lineage: lineage, readerPermits: permits, pingTimeout: time.Second, replayTimeout: time.Second}
		if access.Writer() != pool {
			t.Fatal("Writer() did not return writer pool")
		}
		if err := access.Ping(t.Context()); err != nil {
			t.Fatalf("healthy Ping: %v", err)
		}
		// Drain permit and verify canceled Ping respects context.
		<-permits
		canceled, cancel := context.WithCancel(t.Context())
		cancel()
		if err := access.Ping(canceled); !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled permit Ping = %v, want context.Canceled", err)
		}
		permits <- struct{}{}
		// Latched lineage fails closed with ErrWrongTopology.
		lineage.latched.Store(true)
		if err := access.Ping(t.Context()); !errors.Is(err, ErrWrongTopology) {
			t.Fatalf("latched Ping = %v, want ErrWrongTopology", err)
		}
	})

	t.Run("fleet Ping borrows and fences member", func(t *testing.T) {
		access, ctx := newFleetStageFixtureAccess(t, nil)
		access.pingTimeout = time.Second
		if err := access.Ping(ctx); err != nil {
			t.Fatalf("healthy fleet Ping: %v", err)
		}
		// Wrong-topology fleet member discards connection and fails closed.
		badPool := sql.OpenDB(metadataConnector{cause: errors.New("connect refused")})
		defer badPool.Close()
		badAccess := &Access{
			writer: access.writer, reader: badPool,
			readerMembers: []physicalReaderMember{{ordinal: 0, pool: badPool, maxOpen: 4}},
			allocator:     newReaderAllocator([]int{4}, 4),
			pingTimeout:   100 * time.Millisecond, replayTimeout: 100 * time.Millisecond,
			lineage: access.lineage,
		}
		if err := badAccess.Ping(ctx); err == nil || !errors.Is(err, ErrReaderUnavailable) {
			t.Fatalf("failing fleet Ping = %v, want ErrReaderUnavailable", err)
		}
	})
}
