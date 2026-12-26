// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localsupervisor

import (
	"os"
	"strings"
	"testing"
	"time"

	querycontract "github.com/eshu-hq/eshu/go/internal/apicontract"
	"github.com/eshu-hq/eshu/go/internal/eshulocal"
)

func TestGraphStatusForLayoutWithoutOwnerRecord(t *testing.T) {
	originalReadOwnerRecord := graphReadOwnerRecord
	t.Cleanup(func() {
		graphReadOwnerRecord = originalReadOwnerRecord
	})

	graphReadOwnerRecord = func(path string) (eshulocal.OwnerRecord, error) {
		return eshulocal.OwnerRecord{}, os.ErrNotExist
	}

	got, err := StatusForLayout(eshulocal.Layout{
		WorkspaceRoot:   "/workspace/repo",
		WorkspaceID:     "workspace-id",
		OwnerRecordPath: "/workspace/owner.json",
	})
	if err != nil {
		t.Fatalf("StatusForLayout() error = %v, want nil", err)
	}
	if got.OwnerPresent {
		t.Fatal("OwnerPresent = true, want false")
	}
	if got.GraphRunning {
		t.Fatal("GraphRunning = true, want false")
	}
	if got.WorkspaceRoot != "/workspace/repo" {
		t.Fatalf("WorkspaceRoot = %q, want %q", got.WorkspaceRoot, "/workspace/repo")
	}
}

func TestGraphStatusForLayoutReportsRunningAuthoritativeBackend(t *testing.T) {
	originalReadOwnerRecord := graphReadOwnerRecord
	originalProcessAlive := ProcessAlive
	originalGraphHTTPHealthy := localGraphHTTPHealthy
	originalGraphBoltHealthy := localGraphBoltHealthy
	t.Cleanup(func() {
		graphReadOwnerRecord = originalReadOwnerRecord
		ProcessAlive = originalProcessAlive
		localGraphHTTPHealthy = originalGraphHTTPHealthy
		localGraphBoltHealthy = originalGraphBoltHealthy
	})

	record := eshulocal.OwnerRecord{
		PID:           100,
		StartedAt:     "2026-04-22T20:00:00Z",
		Profile:       string(querycontract.ProfileLocalAuthoritative),
		GraphBackend:  string(querycontract.GraphBackendNeo4j),
		GraphAddress:  "127.0.0.1",
		GraphPID:      200,
		GraphBoltPort: 17687,
		GraphHTTPPort: 17474,
		GraphDataDir:  "/workspace/graph/neo4j",
		GraphVersion:  "5.26.0",
	}
	graphReadOwnerRecord = func(path string) (eshulocal.OwnerRecord, error) {
		return record, nil
	}
	ProcessAlive = func(pid int) bool {
		return pid == record.GraphPID
	}
	localGraphHTTPHealthy = func(address string, port int, timeout time.Duration) bool {
		return address == record.GraphAddress && port == record.GraphHTTPPort
	}
	localGraphBoltHealthy = func(address string, port int, timeout time.Duration) bool {
		return address == record.GraphAddress && port == record.GraphBoltPort
	}

	got, err := StatusForLayout(eshulocal.Layout{
		WorkspaceRoot:   "/workspace/repo",
		WorkspaceID:     "workspace-id",
		OwnerRecordPath: "/workspace/owner.json",
	})
	if err != nil {
		t.Fatalf("StatusForLayout() error = %v, want nil", err)
	}
	if !got.OwnerPresent {
		t.Fatal("OwnerPresent = false, want true")
	}
	if got.Profile != string(querycontract.ProfileLocalAuthoritative) {
		t.Fatalf("Profile = %q, want %q", got.Profile, querycontract.ProfileLocalAuthoritative)
	}
	if got.GraphBackend != string(querycontract.GraphBackendNeo4j) {
		t.Fatalf("GraphBackend = %q, want %q", got.GraphBackend, querycontract.GraphBackendNeo4j)
	}
	if !got.GraphRunning {
		t.Fatal("GraphRunning = false, want true")
	}
	if got.GraphBoltPort != 17687 {
		t.Fatalf("GraphBoltPort = %d, want %d", got.GraphBoltPort, 17687)
	}
	if got.GraphHTTPPort != 17474 {
		t.Fatalf("GraphHTTPPort = %d, want %d", got.GraphHTTPPort, 17474)
	}
	if got.GraphVersion != "5.26.0" {
		t.Fatalf("GraphVersion = %q, want %q", got.GraphVersion, "5.26.0")
	}
}

func TestRunGraphLogsReturnsMissingLogGuidance(t *testing.T) {
	layout := eshulocal.Layout{LogsDir: t.TempDir()}

	err := LogsForLayout(layout, nil)
	if err == nil {
		t.Fatal("LogsForLayout() error = nil, want missing log error")
	}
	if !strings.Contains(err.Error(), "graph log does not exist") {
		t.Fatalf("LogsForLayout() error = %q, want missing log guidance", err.Error())
	}
}
