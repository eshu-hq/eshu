// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readmodel

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/scope/org/shard"
	pgsupply "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/readmodel"
	testlogging "github.com/eshu-hq/eshu/go/internal/testutil/logging"
)

func TestProjectorPurgeRetiredScopeScanningAlerts(t *testing.T) {
	logs := testlogging.CaptureSlogDefault(t, func(w io.Writer) slog.Handler {
		return slog.NewTextHandler(w, nil)
	})

	t.Run("purges alerts and coverage with retirement freshness hint", func(t *testing.T) {
		logs.Reset()
		writer := &recordingWriter{
			purgeResult: pgsupply.WriteResult{
				Tables: map[string]pgsupply.TableResult{
					pgsupply.TableSecurityScanningAlerts:        {Deleted: 3},
					pgsupply.TableSecurityScanningAlertCoverage: {Deleted: 2},
				},
			},
		}
		res, err := NewProjector(writer, nil).PurgeRetiredScopeScanningAlerts(context.Background(), "scope-ret", "gen-ret")
		if err != nil {
			t.Fatalf("PurgeRetiredScopeScanningAlerts() error = %v", err)
		}
		if len(writer.purges) != 1 {
			t.Fatalf("purges = %d, want 1", len(writer.purges))
		}
		call := writer.purges[0]
		if call.scopeID != "scope-ret" || call.generationID != "gen-ret" || call.retirementHint != shard.RetirementFreshnessHint {
			t.Fatalf("purge call = %+v, want scope-ret/gen-ret/%q", call, shard.RetirementFreshnessHint)
		}
		if res.Tables[pgsupply.TableSecurityScanningAlerts].Deleted != 3 ||
			res.Tables[pgsupply.TableSecurityScanningAlertCoverage].Deleted != 2 {
			t.Fatalf("result tables = %+v, want alerts=3 coverage=2", res.Tables)
		}
		if !strings.Contains(logs.String(), "retired scope scanning alerts purged") {
			t.Fatalf("logs missing purge message: %s", logs.String())
		}
	})

	t.Run("superseded retirement logs skip cleanly", func(t *testing.T) {
		logs.Reset()
		writer := &recordingWriter{
			purgeResult: pgsupply.WriteResult{
				Superseded: true,
				Tables:     map[string]pgsupply.TableResult{pgsupply.TableSecurityScanningAlerts: {}},
			},
		}
		res, err := NewProjector(writer, nil).PurgeRetiredScopeScanningAlerts(context.Background(), "scope-ret", "gen-old")
		if err != nil || !res.Superseded {
			t.Fatalf("PurgeRetiredScopeScanningAlerts() = (%+v, %v), want Superseded=true, nil", res, err)
		}
		if !strings.Contains(logs.String(), "retired scope scanning alerts purge skipped") {
			t.Fatalf("logs missing skip message: %s", logs.String())
		}
	})

	t.Run("nil writer and store errors fail closed", func(t *testing.T) {
		if _, err := (&Projector{}).PurgeRetiredScopeScanningAlerts(context.Background(), "s", "g"); err == nil {
			t.Fatal("nil writer succeeded, want error")
		}
		boom := errors.New("db unavailable")
		writer := &recordingWriter{purgeErr: boom}
		if _, err := NewProjector(writer, nil).PurgeRetiredScopeScanningAlerts(context.Background(), "s", "g"); !errors.Is(err, boom) {
			t.Fatalf("error = %v, want %v", err, boom)
		}
	})
}
