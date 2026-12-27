// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// exportSpyStats counts every statement kind a fake reader received.
type exportSpyStats struct {
	dials, identity, begins, exports, imports, business atomic.Int64
}

// exportSpyConnector answers the guarded-reader identity statement with a
// fixed build, the replica replay fence, snapshot export and import, and one
// business row. The member identity statement gets its eight columns.
type exportSpyConnector struct {
	stats      *exportSpyStats
	version    string
	versionNum int64
	recovery   bool
}

func (c exportSpyConnector) Connect(context.Context) (driver.Conn, error) {
	c.stats.dials.Add(1)
	return &exportSpyConn{connector: c}, nil
}
func (exportSpyConnector) Driver() driver.Driver { return terminalErrorDriver{} }

type exportSpyConn struct{ connector exportSpyConnector }

func (*exportSpyConn) Prepare(string) (driver.Stmt, error) { return nil, errors.New("unused") }
func (*exportSpyConn) Close() error                        { return nil }
func (c *exportSpyConn) Begin() (driver.Tx, error) {
	return c.BeginTx(context.Background(), driver.TxOptions{})
}

func (c *exportSpyConn) BeginTx(context.Context, driver.TxOptions) (driver.Tx, error) {
	c.connector.stats.begins.Add(1)
	return queryIdentityTx{}, nil
}

func (c *exportSpyConn) ExecContext(_ context.Context, statement string, _ []driver.NamedValue) (driver.Result, error) {
	if strings.HasPrefix(statement, "SET TRANSACTION SNAPSHOT") {
		c.connector.stats.imports.Add(1)
	}
	return driver.RowsAffected(0), nil
}

func (c *exportSpyConn) QueryContext(_ context.Context, statement string, _ []driver.NamedValue) (driver.Rows, error) {
	stats := c.connector.stats
	switch {
	case strings.Contains(statement, "pg_control_system()"):
		stats.identity.Add(1)
		if strings.Contains(statement, "inet_server_addr") {
			return &queryIdentityRows{
				columns: []string{"read_only", "recovery", "system_id", "database", "incarnation", "server_address", "server_version", "server_version_num"},
				values:  []driver.Value{"on", c.connector.recovery, "7", "eshu", "inc-1", "127.0.0.1", c.connector.version, c.connector.versionNum},
			}, nil
		}
		return &queryIdentityRows{
			columns: []string{"read_only", "recovery", "system_id", "database", "server_version", "server_version_num"},
			values:  []driver.Value{"on", c.connector.recovery, "7", "eshu", c.connector.version, c.connector.versionNum},
		}, nil
	case strings.Contains(statement, "pg_last_wal_replay_lsn()"):
		return &queryIdentityRows{columns: []string{"caught_up"}, values: []driver.Value{true}}, nil
	case statement == "SELECT pg_export_snapshot()":
		stats.exports.Add(1)
		return &queryIdentityRows{columns: []string{"snapshot"}, values: []driver.Value{"00000003-0000001B-1"}}, nil
	}
	stats.business.Add(1)
	return &queryIdentityRows{columns: []string{"value"}, values: []driver.Value{int64(42)}}, nil
}

// exportSpyMember describes one fleet member's reported build.
type exportSpyMember struct {
	stats      *exportSpyStats
	version    string
	versionNum int64
}

// newExportSpyFleetAccess builds a physical-standby fleet Access whose members
// report the given builds. Each member's verdict is seeded the way
// qualifyReaderMember seeds it at bootstrap.
func newExportSpyFleetAccess(t *testing.T, builds []SnapshotExportBuild, observer Observer, members ...exportSpyMember) *Access {
	t.Helper()
	fleet := make([]physicalReaderMember, len(members))
	caps := make([]int, len(members))
	for i, spec := range members {
		pool := sql.OpenDB(exportSpyConnector{stats: spec.stats, version: spec.version, versionNum: spec.versionNum, recovery: true})
		t.Cleanup(func() { _ = pool.Close() })
		pool.SetMaxOpenConns(4)
		pool.SetMaxIdleConns(4)
		holder := newSnapshotExportQualification(builds)
		holder.observe(spec.version, int(spec.versionNum), true)
		fleet[i] = physicalReaderMember{
			ordinal: i, pool: pool, maxOpen: 4, identity: fleetIdentityForTest("inc-1", "127.0.0.1"),
			snapshotExport: holder,
		}
		caps[i] = 4
	}
	return &Access{
		observer: observer, reader: fleet[0].pool, readerMembers: fleet, readerInventoryCount: len(fleet),
		allocator: newReaderAllocator(caps, 4*len(fleet)), replayTimeout: time.Second,
		lineage: newWriterLineage(physicalIdentity{systemID: "7", database: "eshu", incarnation: "inc-1"}, lineageObservation{}, nil),
	}
}
