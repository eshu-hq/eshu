// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localgraphquery

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/apicontract"
	"github.com/eshu-hq/eshu/go/internal/storage/localgraph"
)

// Service provides transport-free coding-agent queries backed by localgraph.Reader.
//
// Validation, unknown-tool, not-found, and ambiguity outcomes return a canonical
// apicontract.ResponseEnvelope with Error != nil and a nil Go error. Infrastructure,
// storage, git, and context errors populate ResponseEnvelope.Error and return the
// wrapped underlying error (%w) so downstream callers can inspect errors.Is.
type Service struct {
	reader    localgraph.Reader
	cfg       Config
	gitRunner GitCommandRunner
	now       func() time.Time
	metrics   *metricsTracker
}

// NewService constructs a Service over reader with optional Config customizations.
func NewService(reader localgraph.Reader, opts ...Option) *Service {
	var cfg Config
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	runner := cfg.GitRunner
	if runner == nil {
		runner = defaultGitRunner
	}
	clock := cfg.Now
	if clock == nil {
		clock = time.Now
	}
	return &Service{
		reader:    reader,
		cfg:       cfg,
		gitRunner: runner,
		now:       clock,
		metrics:   newMetricsTracker(),
	}
}

// Execute dispatches a named localgraphquery tool using strict JSON-style argument decoding.
func (s *Service) Execute(
	ctx context.Context,
	toolName string,
	args map[string]any,
) (apicontract.ResponseEnvelope, error) {
	tool := strings.TrimSpace(toolName)
	switch tool {
	case ToolDetectChanges:
		req, err := decodeDetectChangesArgs(args)
		if err != nil {
			return s.recordArgError(tool, err), nil
		}
		return s.DetectChanges(ctx, req)
	case ToolGetRepoMap:
		req, err := decodeRepoMapArgs(args)
		if err != nil {
			return s.recordArgError(tool, err), nil
		}
		return s.GetRepoMap(ctx, req)
	case ToolFindSymbol:
		req, err := decodeFindSymbolArgs(args)
		if err != nil {
			return s.recordArgError(tool, err), nil
		}
		return s.FindSymbol(ctx, req)
	case ToolGetCallers:
		req, err := decodeTraversalArgs(args)
		if err != nil {
			return s.recordArgError(tool, err), nil
		}
		return s.GetCallers(ctx, req)
	case ToolGetCallees:
		req, err := decodeTraversalArgs(args)
		if err != nil {
			return s.recordArgError(tool, err), nil
		}
		return s.GetCallees(ctx, req)
	case ToolFindFunctionCallChain:
		req, err := decodeCallChainArgs(args)
		if err != nil {
			return s.recordArgError(tool, err), nil
		}
		return s.FindFunctionCallChain(ctx, req)
	case ToolFindDeadCode:
		req, err := decodeDeadCodeArgs(args)
		if err != nil {
			return s.recordArgError(tool, err), nil
		}
		return s.FindDeadCode(ctx, req)
	case ToolGetIndexStatus:
		req, err := decodeIndexStatusArgs(args)
		if err != nil {
			return s.recordArgError(tool, err), nil
		}
		return s.GetIndexStatus(ctx, req)
	default:
		env := errorEnvelope(
			tool,
			apicontract.ErrorCodeInvalidArgument,
			fmt.Sprintf("unknown localgraphquery tool %q", tool),
			map[string]any{"tool": tool},
		)
		s.metrics.record(tool, 0, true, false)
		logQueryEvent(s.cfg.Logger, tool, 0, env, nil, false)
		return env, nil
	}
}

// MetricsSnapshot returns a concurrency-safe snapshot of operator telemetry counters.
func (s *Service) MetricsSnapshot() MetricsSnapshot {
	return s.metrics.snapshot()
}

func (s *Service) worktreeRoot() string {
	if trimmed := strings.TrimSpace(s.cfg.WorktreeRoot); trimmed != "" {
		return trimmed
	}
	if s.reader != nil {
		return strings.TrimSpace(s.reader.WorktreeRoot())
	}
	return ""
}

func (s *Service) recordArgError(toolName string, err error) apicontract.ResponseEnvelope {
	env := errorEnvelope(toolName, apicontract.ErrorCodeInvalidArgument, err.Error(), nil)
	s.metrics.record(toolName, 0, true, false)
	logQueryEvent(s.cfg.Logger, toolName, 0, env, nil, false)
	return env
}

func (s *Service) observe(
	toolName string,
	fn func() (apicontract.ResponseEnvelope, bool, error),
) (apicontract.ResponseEnvelope, error) {
	start := s.now()
	env, budgetCut, err := fn()
	duration := s.now().Sub(start)
	if duration < 0 {
		duration = 0
	}
	isErr := err != nil || env.Error != nil
	s.metrics.record(toolName, duration, isErr, budgetCut)
	logQueryEvent(s.cfg.Logger, toolName, duration, env, err, budgetCut)
	return env, err
}
