// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localgraphquery

import (
	"log/slog"
	"sync"
	"time"

	"github.com/eshu-hq/eshu/go/internal/apicontract"
)

type metricsTracker struct {
	mu     sync.Mutex
	byTool map[string]*ToolMetrics
}

func newMetricsTracker() *metricsTracker {
	return &metricsTracker{
		byTool: make(map[string]*ToolMetrics, 8),
	}
}

func (m *metricsTracker) record(toolName string, duration time.Duration, isErr bool, budgetCut bool) {
	m.mu.Lock()
	defer m.mu.Unlock()

	entry, ok := m.byTool[toolName]
	if !ok {
		entry = &ToolMetrics{}
		m.byTool[toolName] = entry
	}
	entry.Calls++
	entry.TotalDurationMS += duration.Milliseconds()
	if isErr {
		entry.Errors++
	}
	if budgetCut {
		entry.BudgetCuts++
	}
}

func (m *metricsTracker) snapshot() MetricsSnapshot {
	m.mu.Lock()
	defer m.mu.Unlock()

	snap := MetricsSnapshot{
		ByTool: make(map[string]ToolMetrics, len(m.byTool)),
	}
	for tool, entry := range m.byTool {
		copied := *entry
		snap.ByTool[tool] = copied
		snap.TotalCalls += copied.Calls
		snap.TotalErrors += copied.Errors
		snap.TotalDurationMS += copied.TotalDurationMS
		snap.TotalBudgetCuts += copied.BudgetCuts
	}
	return snap
}

func logQueryEvent(
	logger *slog.Logger,
	toolName string,
	duration time.Duration,
	env apicontract.ResponseEnvelope,
	err error,
	budgetCut bool,
) {
	if logger == nil {
		return
	}
	attrs := []any{
		slog.String("tool", toolName),
		slog.Int64("duration_ms", duration.Milliseconds()),
		slog.Bool("budget_cut", budgetCut),
	}
	if env.Truth != nil {
		attrs = append(
			attrs,
			slog.String("truth_level", string(env.Truth.Level)),
			slog.String("truth_basis", string(env.Truth.Basis)),
			slog.String("freshness", string(env.Truth.Freshness.State)),
		)
	}
	if err != nil {
		attrs = append(attrs, slog.String("error", err.Error()))
		logger.Warn("localgraphquery.execute", attrs...)
		return
	}
	if env.Error != nil {
		attrs = append(
			attrs,
			slog.String("error_code", string(env.Error.Code)),
			slog.String("error_message", env.Error.Message),
		)
		logger.Warn("localgraphquery.execute", attrs...)
		return
	}
	logger.Debug("localgraphquery.execute", attrs...)
}
