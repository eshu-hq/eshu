// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localmcp

import (
	"maps"
	"sync"
	"time"
)

// ToolLatencyStats aggregates per-tool execution latency in milliseconds.
type ToolLatencyStats struct {
	Count   int64 `json:"count"`
	TotalMS int64 `json:"total_ms"`
	MaxMS   int64 `json:"max_ms"`
	LastMS  int64 `json:"last_ms"`
}

// MetricsSnapshot is a point-in-time copy of localmcp operator telemetry.
type MetricsSnapshot struct {
	CallsTotal       int64                       `json:"calls_total"`
	ErrorsTotal      int64                       `json:"errors_total"`
	BudgetCutsTotal  int64                       `json:"budget_cuts_total"`
	BudgetCutsByTool map[string]int64            `json:"budget_cuts_by_tool"`
	ToolLatencyMS    map[string]ToolLatencyStats `json:"tool_latency_ms"`
	AutoIndexRuns    int64                       `json:"auto_index_runs"`
	AutoIndexErrors  int64                       `json:"auto_index_errors"`
}

type metricsRecorder struct {
	mu               sync.Mutex
	callsTotal       int64
	errorsTotal      int64
	budgetCutsTotal  int64
	budgetCutsByTool map[string]int64
	toolLatencyMS    map[string]ToolLatencyStats
	autoIndexRuns    int64
	autoIndexErrors  int64
}

func newMetricsRecorder() *metricsRecorder {
	return &metricsRecorder{
		budgetCutsByTool: map[string]int64{},
		toolLatencyMS:    map[string]ToolLatencyStats{},
	}
}

func (m *metricsRecorder) recordCall(toolName string, elapsed time.Duration, isErr, budgetCut bool) {
	ms := elapsed.Milliseconds()
	m.mu.Lock()
	defer m.mu.Unlock()

	m.callsTotal++
	if isErr {
		m.errorsTotal++
	}
	if budgetCut {
		m.budgetCutsTotal++
		m.budgetCutsByTool[toolName]++
	}

	stats := m.toolLatencyMS[toolName]
	stats.Count++
	stats.TotalMS += ms
	stats.LastMS = ms
	if ms > stats.MaxMS {
		stats.MaxMS = ms
	}
	m.toolLatencyMS[toolName] = stats
}

func (m *metricsRecorder) recordAutoIndex(err error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.autoIndexRuns++
	if err != nil {
		m.autoIndexErrors++
	}
}

func (m *metricsRecorder) snapshot() MetricsSnapshot {
	m.mu.Lock()
	defer m.mu.Unlock()

	return MetricsSnapshot{
		CallsTotal:       m.callsTotal,
		ErrorsTotal:      m.errorsTotal,
		BudgetCutsTotal:  m.budgetCutsTotal,
		BudgetCutsByTool: maps.Clone(m.budgetCutsByTool),
		ToolLatencyMS:    maps.Clone(m.toolLatencyMS),
		AutoIndexRuns:    m.autoIndexRuns,
		AutoIndexErrors:  m.autoIndexErrors,
	}
}
