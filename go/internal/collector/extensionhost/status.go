// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package extensionhost

import (
	"context"
	"errors"
	"strings"
	"time"

	sdkcollector "github.com/eshu-hq/eshu-sdk/collector"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

func (s *Source) recordStatuses(ctx context.Context, item workflow.WorkItem, result sdkcollector.Result) error {
	if s.statusRecorder == nil {
		return nil
	}
	for _, status := range result.Statuses {
		record := StatusRecord{
			ComponentID:       s.manifest.Metadata.ID,
			InstanceID:        s.collectorInstanceID,
			CollectorKind:     string(item.CollectorKind),
			SourceSystem:      item.SourceSystem,
			ScopeID:           item.ScopeID,
			WorkItemID:        item.WorkItemID,
			GenerationID:      result.Generation.ID,
			State:             result.State,
			Class:             status.Class,
			FailureClass:      strings.TrimSpace(status.FailureClass),
			RetryAfterSeconds: status.RetryAfterSeconds,
			Partial:           status.Partial,
			WarningCount:      status.WarningCount,
			FactCount:         status.FactCount,
			SourceLatencyMS:   status.SourceLatencyMS,
			ObservedAt:        result.Generation.ObservedAt.UTC(),
		}
		if err := s.statusRecorder.RecordExtensionStatus(ctx, record); err != nil {
			return err
		}
	}
	return nil
}

// unknownCollectorKind labels a host-rejected claim whose collector kind the
// manifest does not declare, so an arbitrary kind cannot become a label.
const unknownCollectorKind = "unknown"

// recordResult reports the one ResultRecord for a NextClaimed call. A host
// verdict carries the host failure class and the state ClaimedService applies;
// an SDK result carries its own state and the summed status counts. err is
// always an extensionFailure or nil here, so a type assertion suffices.
func (s *Source) recordResult(
	ctx context.Context,
	item workflow.WorkItem,
	result sdkcollector.Result,
	origin ResultOrigin,
	err error,
	relay claimRelay,
) {
	if s.resultRecorder == nil {
		return
	}
	record := ResultRecord{CollectorKind: unknownCollectorKind, Origin: origin}
	if _, ok := s.collectorKinds[item.CollectorKind]; ok {
		record.CollectorKind = string(item.CollectorKind)
	}
	failure, failed := err.(extensionFailure)
	if origin == ResultOriginHost {
		if err == nil {
			record.State = result.State
			s.resultRecorder.RecordExtensionResult(ctx, record)
			return
		}
		record.State = sdkcollector.ResultRetryable
		if failure.terminal {
			record.State = sdkcollector.ResultTerminal
		}
		record.FailureClass = failure.class
		record.FailureReason = failure.FailureReason()
		record.LaunchElapsed = failure.elapsed
		var launchErr *processLaunchError
		if errors.As(failure.cause, &launchErr) {
			record.LaunchExitCode = launchErr.exitCode
			record.LaunchStderrBytes = launchErr.stderrBytes
		}
		// The host verdict carries the (already clamped) retry request so
		// the retry-after gauge and requeue math read it like an SDK one.
		record.RetryAfter = failure.retryAfter
		record.RetryAfterRequestedSeconds = int(failure.retryAfter / time.Second)
		s.resultRecorder.RecordExtensionResult(ctx, record)
		return
	}
	record.State = result.State
	// Only a validated SDK result may carry satellite figures; a host verdict
	// returned above never reads them. The gate is the FINAL assembled state:
	// a partial page that printed figures, followed by a complete page, must
	// not log them on the complete claim (eshu-hq/eshu#9823).
	if result.State != sdkcollector.ResultComplete && result.State != sdkcollector.ResultUnchanged {
		record.InputLimit = relay.inputLimit
	}
	// The seed gate is the mirror image: only a served window performed a
	// seed read, so only a complete FINAL state carries seed figures. A
	// failed, partial, or unchanged claim never logs them, even when an
	// earlier page printed a record (eshu-hq/eshu#11387).
	if result.State == sdkcollector.ResultComplete {
		record.Seed = relay.seed
	}
	// AWS read timings ride on every validated aws SDK result (including
	// partial ClaimBudgetExhausted claims and unchanged claims that still
	// ran the reads), never for host verdicts or non-aws kinds (#12630).
	if record.CollectorKind == string(scope.CollectorAWS) {
		record.AWSReadTimings = relay.awsReadTimings
	}
	record.FailureClass = failureClassFromStatus(result, "")
	if failed {
		record.FailureClass = failure.class
		record.RetryAfter = failure.retryAfter
	}
	record.StatusCount = len(result.Statuses)
	for _, status := range result.Statuses {
		record.FactCount += status.FactCount
		record.WarningCount += status.WarningCount
		record.SourceLatencyMS = max(record.SourceLatencyMS, status.SourceLatencyMS)
		record.RetryAfterRequestedSeconds = max(record.RetryAfterRequestedSeconds, status.RetryAfterSeconds)
		record.Partial = record.Partial || status.Partial
	}
	s.resultRecorder.RecordExtensionResult(ctx, record)
}
