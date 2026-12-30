// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build ifafaultinjection

package ifa

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/eshu-hq/eshu/go/internal/reducer"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/engine"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
)

const ifaLeaseExpiryBarrierEnv = "ESHU_IFA_LEASE_EXPIRY_BARRIER"

type ifaLeaseExpiryContextKey struct{}

// ifaLeaseExpiryRecord is the bounded, exact-claim handshake with the shell cell.
type ifaLeaseExpiryRecord struct {
	WorkItemID   string `json:"work_item_id"`
	ClaimedAt    string `json:"claimed_at"`
	AttemptCount int    `json:"attempt_count,omitempty"`
	Domain       string `json:"domain,omitempty"`
	State        string `json:"state,omitempty"`
}

// LeaseExpiryBarrier pauses one direct GCP handler after a committed graph
// call has returned. It never holds a graph permit, driver transaction or queue
// lock while waiting for the test driver's exact release record.
type LeaseExpiryBarrier struct {
	path  string
	fired atomic.Bool
}

// newIfaLeaseExpiryBarrier validates the optional test-only marker path. A bad
// configured path is a startup error instead of silently disabling the cell.
func newIfaLeaseExpiryBarrier(getenv func(string) string) (*LeaseExpiryBarrier, error) {
	raw := getenv(ifaLeaseExpiryBarrierEnv)
	if raw == "" {
		return nil, nil
	}
	path := strings.TrimSpace(raw)
	if path != raw || path == "" {
		return nil, fmt.Errorf("%s must have no surrounding whitespace", ifaLeaseExpiryBarrierEnv)
	}
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return nil, fmt.Errorf("%s must be a clean absolute file path", ifaLeaseExpiryBarrierEnv)
	}
	for _, suffix := range []string{".owner", ".held.json", ".release", ".finished.json"} {
		if _, err := os.Lstat(path + suffix); err == nil {
			return nil, fmt.Errorf("%s: stale barrier file %q", ifaLeaseExpiryBarrierEnv, path+suffix)
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("%s: inspect barrier path: %w", ifaLeaseExpiryBarrierEnv, err)
		}
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".ifa-lease-check-*")
	if err != nil {
		return nil, fmt.Errorf("%s: marker directory is not writable: %w", ifaLeaseExpiryBarrierEnv, err)
	}
	_ = os.Remove(file.Name())
	if err := file.Close(); err != nil {
		return nil, fmt.Errorf("%s: close marker check: %w", ifaLeaseExpiryBarrierEnv, err)
	}
	return &LeaseExpiryBarrier{path: path}, nil
}

// WrapReducer attaches only an eligible claimed intent's immutable identity to
// its handler context. The first successful graph operation decides the hold.
func (b *LeaseExpiryBarrier) WrapReducer(inner engine.Executor) engine.Executor {
	if b == nil {
		return inner
	}
	return ifaLeaseExpiryReducerExecutor{inner: inner}
}

type ifaLeaseExpiryReducerExecutor struct {
	inner engine.Executor
}

func (e ifaLeaseExpiryReducerExecutor) Execute(ctx context.Context, intent reducercontract.Intent) (reducercontract.Result, error) {
	if intent.Domain != reducer.DomainGCPResourceMaterialization || intent.IntentID == "" || intent.ClaimedAt == nil || intent.ClaimedAt.IsZero() || intent.AttemptCount < 1 {
		return e.inner.Execute(ctx, intent)
	}
	record := ifaLeaseExpiryRecord{
		WorkItemID: intent.IntentID, ClaimedAt: intent.ClaimedAt.UTC().Format(time.RFC3339Nano),
		AttemptCount: intent.AttemptCount, Domain: string(intent.Domain),
	}
	return e.inner.Execute(context.WithValue(ctx, ifaLeaseExpiryContextKey{}, record), intent)
}

// WrapGraph keeps the source executor's advertised Group/Probe capabilities,
// plus the #10938 counted-write seam when inner implements both counted
// interfaces (half-bundle counts as absent: the writer needs the pair).
// Production's grouped/probe-capable canonical chain uses the combined adapter.
func (b *LeaseExpiryBarrier) WrapGraph(inner sourcecypher.Executor) sourcecypher.Executor {
	if b == nil {
		return inner
	}
	base := ifaLeaseExpiryGraphExecutor{inner: inner, barrier: b}
	_, group := inner.(sourcecypher.GroupExecutor)
	_, probe := inner.(sourcecypher.ProbeExecutor)
	_, counted := inner.(sourcecypher.CountedWriteExecutor)
	_, countedGroup := inner.(sourcecypher.CountedWriteGroupExecutor)
	if counted && countedGroup {
		switch {
		case group && probe:
			return ifaLeaseExpiryGraphGroupProbeCountedExecutor{ifaLeaseExpiryGraphGroupProbeExecutor{ifaLeaseExpiryGraphGroupExecutor{base}}}
		case group:
			return ifaLeaseExpiryGraphGroupCountedExecutor{ifaLeaseExpiryGraphGroupExecutor{base}}
		case probe:
			return ifaLeaseExpiryGraphProbeCountedExecutor{ifaLeaseExpiryGraphProbeExecutor{base}}
		default:
			return ifaLeaseExpiryGraphCountedExecutor{base}
		}
	}
	switch {
	case group && probe:
		return ifaLeaseExpiryGraphGroupProbeExecutor{ifaLeaseExpiryGraphGroupExecutor{base}}
	case group:
		return ifaLeaseExpiryGraphGroupExecutor{base}
	case probe:
		return ifaLeaseExpiryGraphProbeExecutor{base}
	default:
		return base
	}
}

type ifaLeaseExpiryGraphExecutor struct {
	inner   sourcecypher.Executor
	barrier *LeaseExpiryBarrier
}

func (e ifaLeaseExpiryGraphExecutor) Execute(ctx context.Context, stmt sourcecypher.Statement) error {
	if err := e.inner.Execute(ctx, stmt); err != nil {
		return err
	}
	return e.barrier.afterSuccess(ctx)
}

type ifaLeaseExpiryGraphGroupExecutor struct{ ifaLeaseExpiryGraphExecutor }

func (e ifaLeaseExpiryGraphGroupExecutor) ExecuteGroup(ctx context.Context, stmts []sourcecypher.Statement) error {
	if err := e.inner.(sourcecypher.GroupExecutor).ExecuteGroup(ctx, stmts); err != nil {
		return err
	}
	return e.barrier.afterSuccess(ctx)
}

type ifaLeaseExpiryGraphProbeExecutor struct{ ifaLeaseExpiryGraphExecutor }

func (e ifaLeaseExpiryGraphProbeExecutor) ExecuteProbe(ctx context.Context, stmt sourcecypher.Statement) (bool, error) {
	return e.inner.(sourcecypher.ProbeExecutor).ExecuteProbe(ctx, stmt)
}

type ifaLeaseExpiryGraphGroupProbeExecutor struct {
	ifaLeaseExpiryGraphGroupExecutor
}

func (e ifaLeaseExpiryGraphGroupProbeExecutor) ExecuteGroup(ctx context.Context, stmts []sourcecypher.Statement) error {
	return e.ifaLeaseExpiryGraphGroupExecutor.ExecuteGroup(ctx, stmts)
}

func (e ifaLeaseExpiryGraphGroupProbeExecutor) ExecuteProbe(ctx context.Context, stmt sourcecypher.Statement) (bool, error) {
	return e.inner.(sourcecypher.ProbeExecutor).ExecuteProbe(ctx, stmt)
}

// errLeaseExpiryNoExecuteCountedWrite is the counted-write counterpart of
// errDifferentialNoExecuteGroup: a counted-capable adapter whose inner lost
// the seam reports unsupported instead of running unverified.
var errLeaseExpiryNoExecuteCountedWrite = errors.New("ifa lease expiry inner executor does not support counted writes")

// ifaLeaseExpiryGraphCountedExecutor carries the #10938 counted-write seam
// through the lease-expiry barrier: one inner call per logical call, and
// afterSuccess runs exactly once on inner success (never on error). A
// barrier error discards the counts: the batch is unverified, so it must
// fail rather than report counts from a held lease.
type ifaLeaseExpiryGraphCountedExecutor struct{ ifaLeaseExpiryGraphExecutor }

func (e ifaLeaseExpiryGraphCountedExecutor) ExecuteCountedWrite(ctx context.Context, stmt sourcecypher.Statement) (int64, error) {
	cw, ok := e.inner.(sourcecypher.CountedWriteExecutor)
	if !ok {
		return 0, errLeaseExpiryNoExecuteCountedWrite
	}
	count, err := cw.ExecuteCountedWrite(ctx, stmt)
	if err != nil {
		return 0, err
	}
	if err := e.barrier.afterSuccess(ctx); err != nil {
		return 0, err
	}
	return count, nil
}

func (e ifaLeaseExpiryGraphCountedExecutor) ExecuteCountedWriteGroup(ctx context.Context, stmts []sourcecypher.Statement) ([]int64, error) {
	cw, ok := e.inner.(sourcecypher.CountedWriteGroupExecutor)
	if !ok {
		return nil, errLeaseExpiryNoExecuteCountedWrite
	}
	counts, err := cw.ExecuteCountedWriteGroup(ctx, stmts)
	if err != nil {
		return nil, err
	}
	if err := e.barrier.afterSuccess(ctx); err != nil {
		return nil, err
	}
	return counts, nil
}

// The three composites below pair the counted seam with the existing
// Group/Probe shapes by single-level embedding: each embeds exactly one
// adapter, so no selector is ambiguous, and the counted methods are the only
// ones defined at the outer level.

type ifaLeaseExpiryGraphGroupCountedExecutor struct {
	ifaLeaseExpiryGraphGroupExecutor
}

func (e ifaLeaseExpiryGraphGroupCountedExecutor) ExecuteCountedWrite(ctx context.Context, stmt sourcecypher.Statement) (int64, error) {
	return ifaLeaseExpiryGraphCountedExecutor{e.ifaLeaseExpiryGraphExecutor}.ExecuteCountedWrite(ctx, stmt)
}

func (e ifaLeaseExpiryGraphGroupCountedExecutor) ExecuteCountedWriteGroup(ctx context.Context, stmts []sourcecypher.Statement) ([]int64, error) {
	return ifaLeaseExpiryGraphCountedExecutor{e.ifaLeaseExpiryGraphExecutor}.ExecuteCountedWriteGroup(ctx, stmts)
}

type ifaLeaseExpiryGraphProbeCountedExecutor struct {
	ifaLeaseExpiryGraphProbeExecutor
}

func (e ifaLeaseExpiryGraphProbeCountedExecutor) ExecuteCountedWrite(ctx context.Context, stmt sourcecypher.Statement) (int64, error) {
	return ifaLeaseExpiryGraphCountedExecutor{e.ifaLeaseExpiryGraphExecutor}.ExecuteCountedWrite(ctx, stmt)
}

func (e ifaLeaseExpiryGraphProbeCountedExecutor) ExecuteCountedWriteGroup(ctx context.Context, stmts []sourcecypher.Statement) ([]int64, error) {
	return ifaLeaseExpiryGraphCountedExecutor{e.ifaLeaseExpiryGraphExecutor}.ExecuteCountedWriteGroup(ctx, stmts)
}

type ifaLeaseExpiryGraphGroupProbeCountedExecutor struct {
	ifaLeaseExpiryGraphGroupProbeExecutor
}

func (e ifaLeaseExpiryGraphGroupProbeCountedExecutor) ExecuteCountedWrite(ctx context.Context, stmt sourcecypher.Statement) (int64, error) {
	return ifaLeaseExpiryGraphCountedExecutor{e.ifaLeaseExpiryGraphExecutor}.ExecuteCountedWrite(ctx, stmt)
}

func (e ifaLeaseExpiryGraphGroupProbeCountedExecutor) ExecuteCountedWriteGroup(ctx context.Context, stmts []sourcecypher.Statement) ([]int64, error) {
	return ifaLeaseExpiryGraphCountedExecutor{e.ifaLeaseExpiryGraphExecutor}.ExecuteCountedWriteGroup(ctx, stmts)
}

// afterSuccess is a one-shot rendezvous; the CAS occurs after the real graph
// write returns and no mutex is held while waiting for the shell release.
func (b *LeaseExpiryBarrier) afterSuccess(ctx context.Context) error {
	record, ok := ctx.Value(ifaLeaseExpiryContextKey{}).(ifaLeaseExpiryRecord)
	if !ok || !b.fired.CompareAndSwap(false, true) {
		return nil
	}
	// More than one reducer process can share the cell's path. The exclusive
	// owner file extends the one-shot CAS across processes without holding an
	// OS lock while the handler waits. A crashed winner leaves the cell failed
	// closed (no held marker or terminal proof), never a second paused owner.
	owner, err := os.OpenFile(b.path+".owner", os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, os.ErrExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("claim ifa lease-expiry barrier: %w", err)
	}
	if err := owner.Close(); err != nil {
		return fmt.Errorf("close ifa lease-expiry owner: %w", err)
	}
	if err := writeIfaLeaseExpiryRecord(b.path+".held.json", record); err != nil {
		return fmt.Errorf("publish ifa lease-expiry hold: %w", err)
	}
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		if err := ctx.Err(); err != nil {
			record.State = "cancelled"
			if errors.Is(err, context.DeadlineExceeded) {
				record.State = "timeout"
			}
			if finishErr := writeIfaLeaseExpiryRecord(b.path+".finished.json", record); finishErr != nil {
				return fmt.Errorf("ifa lease-expiry cancelled: %w; publish terminal state: %v", err, finishErr)
			}
			return err
		}
		release, err := os.ReadFile(b.path + ".release")
		if err == nil {
			var matching ifaLeaseExpiryRecord
			if err := json.Unmarshal(release, &matching); err != nil {
				record.State = "invalid_release"
				if finishErr := writeIfaLeaseExpiryRecord(b.path+".finished.json", record); finishErr != nil {
					return fmt.Errorf("invalid ifa lease-expiry release: %w; publish terminal state: %v", err, finishErr)
				}
				return fmt.Errorf("invalid ifa lease-expiry release: %w", err)
			}
			if matching.WorkItemID == record.WorkItemID && matching.ClaimedAt == record.ClaimedAt {
				if err := ctx.Err(); err != nil {
					continue
				}
				record.State = "released"
				if err := writeIfaLeaseExpiryRecord(b.path+".finished.json", record); err != nil {
					return fmt.Errorf("publish ifa lease-expiry release: %w", err)
				}
				return nil
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("read ifa lease-expiry release: %w", err)
		}
		select {
		case <-ctx.Done():
		case <-ticker.C:
		}
	}
}

// writeIfaLeaseExpiryRecord uses rename so the shell never sees partial JSON.
func writeIfaLeaseExpiryRecord(path string, record ifaLeaseExpiryRecord) error {
	file, err := os.CreateTemp(filepath.Dir(path), ".ifa-lease-record-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(file.Name()) }()
	if err := json.NewEncoder(file).Encode(record); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}
