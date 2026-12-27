// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
)

// TestSnapshotExportDeclarationsWarnOnBareLabels proves a bare release label
// is accepted but warned once at startup, while a suffixed build is silent.
func TestSnapshotExportDeclarationsWarnOnBareLabels(t *testing.T) {
	t.Parallel()
	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, nil))
	logSnapshotExportDeclarations(logger, []SnapshotExportBuild{
		{ServerVersion: "18.6", Evidence: "unpatched CI mirror"},
		{ServerVersion: "18", Evidence: "major only"},
		{ServerVersion: "18.6 (eshu-pg r2)", Evidence: "sha256:abc"},
		{ServerVersion: "18.6.1", Evidence: "three parts is not a bare label"},
	})
	lines := strings.Split(strings.TrimSpace(logs.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("warnings = %d, want 2 bare labels: %s", len(lines), logs.String())
	}
	for i, want := range []string{`"server_version":"18.6"`, `"server_version":"18"`} {
		if !strings.Contains(lines[i], `"level":"WARN"`) || !strings.Contains(lines[i], `"event_name":"postgres.reader.snapshot_export_declaration"`) || !strings.Contains(lines[i], want) {
			t.Fatalf("warning %d = %s, want %s", i, lines[i], want)
		}
	}
}

func TestLogSnapshotExportQualificationEmitsVerdictPerTarget(t *testing.T) {
	t.Parallel()

	t.Run("single pool qualified and unqualified and unobserved", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name      string
			observe   bool
			version   string
			verNum    int
			wantLevel string
			wantQual  string
		}{
			{name: "unobserved", wantLevel: `"level":"WARN"`, wantQual: `"qualified":false`},
			{name: "unqualified", observe: true, version: "18.6", verNum: 180006, wantLevel: `"level":"WARN"`, wantQual: `"qualified":false`},
			{name: "qualified", observe: true, version: "18.7", verNum: 180007, wantLevel: `"level":"INFO"`, wantQual: `"qualified":true`},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				var logs bytes.Buffer
				holder := newSnapshotExportQualification(nil)
				if tc.observe {
					holder.observe(tc.version, tc.verNum, true)
				}
				access := &Access{
					logger:         slog.New(slog.NewJSONHandler(&logs, nil)),
					snapshotExport: holder,
				}
				access.logSnapshotExportQualification()
				out := logs.String()
				if !strings.Contains(out, `"event_name":"postgres.reader.snapshot_export_qualification"`) ||
					!strings.Contains(out, tc.wantLevel) ||
					!strings.Contains(out, tc.wantQual) {
					t.Fatalf("log = %s, want %s and %s", out, tc.wantLevel, tc.wantQual)
				}
			})
		}
	})

	t.Run("fleet logs each member ordinal", func(t *testing.T) {
		t.Parallel()
		var logs bytes.Buffer
		q0 := newSnapshotExportQualification(nil)
		q0.observe("18.7", 180007, true)
		q1 := newSnapshotExportQualification(nil)
		q1.observe("18.6", 180006, true)
		access := &Access{
			logger: slog.New(slog.NewJSONHandler(&logs, nil)),
			readerMembers: []physicalReaderMember{
				{ordinal: 0, snapshotExport: q0},
				{ordinal: 1, snapshotExport: q1},
			},
		}
		access.logSnapshotExportQualification()
		lines := strings.Split(strings.TrimSpace(logs.String()), "\n")
		if len(lines) != 2 {
			t.Fatalf("lines = %d, want 2: %s", len(lines), logs.String())
		}
		if !strings.Contains(lines[0], `"member_ordinal":0`) || !strings.Contains(lines[0], `"qualified":true`) {
			t.Fatalf("member 0 log = %s", lines[0])
		}
		if !strings.Contains(lines[1], `"member_ordinal":1`) || !strings.Contains(lines[1], `"qualified":false`) {
			t.Fatalf("member 1 log = %s", lines[1])
		}
	})
}
