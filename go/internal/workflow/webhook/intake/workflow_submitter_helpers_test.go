// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package intake

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"time"

	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/workflow"
	"github.com/eshu-hq/eshu/go/internal/workflow/claimplane"
)

// fakeClaimPlane is a thread-safe in-memory workflow.v1 test double that
// mirrors eshu-workflow's idempotent CreateRun/EnqueueWorkItems and cursor
// pagination contracts.
type fakeClaimPlane struct {
	mu sync.Mutex

	instances     []workflow.CollectorInstance
	listInstErr   error
	listInstCalls int

	runsByStatus      map[workflow.RunStatus][]workflow.Run
	listRunsErr       error
	listRunsHook      func(status workflow.RunStatus, limit int, cursor string) (claimplane.RunPage, error)
	listRunsCalls     int
	lastListRunsLimit int

	createRunErr   error
	createRunHook  func(run workflow.Run) error
	createRunCalls int
	createdRuns    map[string]workflow.Run
	createdOrder   []workflow.Run

	enqueueErr   error
	enqueueHook  func(items []workflow.WorkItem) error
	enqueueCalls int
	enqueued     map[string]workflow.WorkItem
	enqueuedList []workflow.WorkItem
}

func newFakeClaimPlane(instances ...workflow.CollectorInstance) *fakeClaimPlane {
	return &fakeClaimPlane{
		instances:    instances,
		runsByStatus: make(map[workflow.RunStatus][]workflow.Run),
		createdRuns:  make(map[string]workflow.Run),
		enqueued:     make(map[string]workflow.WorkItem),
	}
}

func (f *fakeClaimPlane) ListCollectorInstances(_ context.Context) ([]workflow.CollectorInstance, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.listInstCalls++
	if f.listInstErr != nil {
		return nil, f.listInstErr
	}
	out := make([]workflow.CollectorInstance, len(f.instances))
	copy(out, f.instances)
	return out, nil
}

func (f *fakeClaimPlane) ListRuns(_ context.Context, status workflow.RunStatus, limit int, cursor string) (claimplane.RunPage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.listRunsCalls++
	f.lastListRunsLimit = limit
	if f.listRunsHook != nil {
		return f.listRunsHook(status, limit, cursor)
	}
	if f.listRunsErr != nil {
		return claimplane.RunPage{}, f.listRunsErr
	}
	if status != "" {
		if err := status.Validate(); err != nil {
			return claimplane.RunPage{}, fmt.Errorf("invalid status: %w", err)
		}
	}
	if limit < 0 || limit > 1000 {
		return claimplane.RunPage{}, fmt.Errorf("limit must be between 0 and 1000, got %d", limit)
	}
	runs := f.runsByStatus[status]
	if len(runs) == 0 {
		return claimplane.RunPage{}, nil
	}
	offset := 0
	if cursor != "" {
		if _, err := fmt.Sscanf(cursor, "offset:%d", &offset); err != nil {
			return claimplane.RunPage{}, fmt.Errorf("bad cursor %q", cursor)
		}
	}
	if offset >= len(runs) {
		return claimplane.RunPage{}, nil
	}
	if limit <= 0 {
		limit = 100
	}
	end := offset + limit
	nextCursor := ""
	if end < len(runs) {
		nextCursor = fmt.Sprintf("offset:%d", end)
	} else {
		end = len(runs)
	}
	page := make([]workflow.Run, end-offset)
	copy(page, runs[offset:end])
	return claimplane.RunPage{Runs: page, NextCursor: nextCursor}, nil
}

func (f *fakeClaimPlane) CreateRun(_ context.Context, run workflow.Run) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.createRunCalls++
	if err := run.Validate(); err != nil {
		return fmt.Errorf("invalid run: %w", err)
	}
	if f.createRunHook != nil {
		if err := f.createRunHook(run); err != nil {
			return err
		}
	}
	if f.createRunErr != nil {
		return f.createRunErr
	}
	if existing, exists := f.createdRuns[run.RunID]; exists {
		// Mirror eshu-workflow/store/runs.go upsert: preserve existing Status
		// and CreatedAt while updating TriggerKind, RequestedScopeSet,
		// RequestedCollector, and UpdatedAt.
		updated := existing
		updated.TriggerKind = run.TriggerKind
		updated.RequestedScopeSet = run.RequestedScopeSet
		updated.RequestedCollector = run.RequestedCollector
		updated.UpdatedAt = run.UpdatedAt
		f.createdRuns[run.RunID] = updated
		for i := range f.createdOrder {
			if f.createdOrder[i].RunID == run.RunID {
				f.createdOrder[i] = updated
				break
			}
		}
		bucket := f.runsByStatus[existing.Status]
		for i := range bucket {
			if bucket[i].RunID == run.RunID {
				bucket[i] = updated
				break
			}
		}
		return nil
	}
	f.createdRuns[run.RunID] = run
	f.createdOrder = append(f.createdOrder, run)
	f.runsByStatus[run.Status] = append(f.runsByStatus[run.Status], run)
	return nil
}

func (f *fakeClaimPlane) EnqueueWorkItems(_ context.Context, items []workflow.WorkItem) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.enqueueCalls++
	if len(items) == 0 {
		return fmt.Errorf("enqueue items must not be empty")
	}
	for i := range items {
		if err := items[i].Validate(); err != nil {
			return fmt.Errorf("invalid work item %d: %w", i, err)
		}
	}
	if f.enqueueHook != nil {
		if err := f.enqueueHook(items); err != nil {
			return err
		}
	}
	if f.enqueueErr != nil {
		return f.enqueueErr
	}
	for _, item := range items {
		if _, exists := f.enqueued[item.WorkItemID]; !exists {
			f.enqueued[item.WorkItemID] = item
			f.enqueuedList = append(f.enqueuedList, item)
		}
	}
	return nil
}

// markRunStatus simulates eshu-workflow's ReconcileRuns transitioning a run to
// another status (for example RunStatusComplete).
func (f *fakeClaimPlane) markRunStatus(runID string, status workflow.RunStatus) {
	f.mu.Lock()
	defer f.mu.Unlock()
	run, ok := f.createdRuns[runID]
	if !ok {
		return
	}
	oldStatus := run.Status
	run.Status = status
	f.createdRuns[runID] = run
	for i := range f.createdOrder {
		if f.createdOrder[i].RunID == runID {
			f.createdOrder[i] = run
			break
		}
	}
	oldBucket := f.runsByStatus[oldStatus]
	filtered := oldBucket[:0]
	for _, r := range oldBucket {
		if r.RunID != runID {
			filtered = append(filtered, r)
		}
	}
	f.runsByStatus[oldStatus] = filtered
	f.runsByStatus[status] = append(f.runsByStatus[status], run)
}

func awsCollectorInstance(id, account string, regions, services []string) workflow.CollectorInstance {
	cfg, _ := json.Marshal(map[string]any{
		"target_scopes": []map[string]any{
			{
				"account_id":       account,
				"allowed_regions":  regions,
				"allowed_services": services,
			},
		},
	})
	now := time.Date(2026, 10, 31, 0, 0, 0, 0, time.UTC)
	return workflow.CollectorInstance{
		InstanceID:     id,
		CollectorKind:  scope.CollectorAWS,
		Mode:           workflow.CollectorModeScheduled,
		Enabled:        true,
		ClaimsEnabled:  true,
		Configuration:  string(cfg),
		LastObservedAt: now,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
}

func awsComponentInstance(id, account, region string, regions, services []string) workflow.CollectorInstance {
	cfg, _ := json.Marshal(map[string]any{
		"schema_version":    "eshu.component.instance.v1",
		"component_id":      "eshu-hq/collector-aws-cloud",
		"component_version": "0.1.0",
		"publisher":         "eshu-hq",
		"manifest_digest":   "sha256:1111111111111111111111111111111111111111111111111111111111111111",
		"config_handle":     "cfg-" + id,
		"host": map[string]any{
			"source_system": "aws",
			"scope": map[string]any{
				"id":   fmt.Sprintf("aws:%s:%s", account, region),
				"kind": "cloud_account",
			},
		},
		"runtime": map[string]any{
			"sdk_protocol": "collector-sdk/v1alpha3",
			"adapter":      "oci",
		},
		"component_config": map[string]any{
			"target_scopes": []map[string]any{
				{
					"account_id":       account,
					"allowed_regions":  regions,
					"allowed_services": services,
				},
			},
		},
	})
	now := time.Date(2026, 10, 31, 0, 0, 0, 0, time.UTC)
	return workflow.CollectorInstance{
		InstanceID:     id,
		CollectorKind:  scope.CollectorAWS,
		Mode:           workflow.CollectorModeScheduled,
		Enabled:        true,
		ClaimsEnabled:  true,
		Configuration:  string(cfg),
		LastObservedAt: now,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
}

func gcpCollectorInstance(id string, scopes ...map[string]any) workflow.CollectorInstance {
	cfg, _ := json.Marshal(map[string]any{
		"live_collection_enabled": true,
		"scopes":                  scopes,
	})
	now := time.Date(2026, 10, 31, 0, 0, 0, 0, time.UTC)
	return workflow.CollectorInstance{
		InstanceID:     id,
		CollectorKind:  scope.CollectorGCP,
		Mode:           workflow.CollectorModeScheduled,
		Enabled:        true,
		ClaimsEnabled:  true,
		Configuration:  string(cfg),
		LastObservedAt: now,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
}

func pagerDutyCollectorInstance(id, scopeID, accountID string) workflow.CollectorInstance {
	cfg, _ := json.Marshal(map[string]any{
		"targets": []map[string]any{
			{
				"provider":   "pagerduty",
				"scope_id":   scopeID,
				"account_id": accountID,
				"token_env":  "PAGERDUTY_TOKEN",
			},
		},
	})
	now := time.Date(2026, 10, 31, 0, 0, 0, 0, time.UTC)
	return workflow.CollectorInstance{
		InstanceID:     id,
		CollectorKind:  scope.CollectorPagerDuty,
		Mode:           workflow.CollectorModeScheduled,
		Enabled:        true,
		ClaimsEnabled:  true,
		Configuration:  string(cfg),
		LastObservedAt: now,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
}

func jiraCollectorInstance(id, scopeID, siteID string) workflow.CollectorInstance {
	cfg, _ := json.Marshal(map[string]any{
		"targets": []map[string]any{
			{
				"provider":  "jira_cloud",
				"scope_id":  scopeID,
				"site_id":   siteID,
				"token_env": "JIRA_TOKEN",
				"jql":       "project = OPS",
			},
		},
	})
	now := time.Date(2026, 10, 31, 0, 0, 0, 0, time.UTC)
	return workflow.CollectorInstance{
		InstanceID:     id,
		CollectorKind:  scope.CollectorJira,
		Mode:           workflow.CollectorModeScheduled,
		Enabled:        true,
		ClaimsEnabled:  true,
		Configuration:  string(cfg),
		LastObservedAt: now,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
}

func cicdCollectorInstance(id string, targets ...map[string]any) workflow.CollectorInstance {
	cfg, _ := json.Marshal(map[string]any{
		"targets": targets,
	})
	now := time.Date(2026, 10, 31, 0, 0, 0, 0, time.UTC)
	return workflow.CollectorInstance{
		InstanceID:     id,
		CollectorKind:  scope.CollectorCICDRun,
		Mode:           workflow.CollectorModeScheduled,
		Enabled:        true,
		ClaimsEnabled:  true,
		Configuration:  string(cfg),
		LastObservedAt: now,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
}
