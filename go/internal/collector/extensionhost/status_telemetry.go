// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package extensionhost

import (
	"context"
	"log/slog"

	sdkcollector "github.com/eshu-hq/eshu-sdk/collector"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"github.com/eshu-hq/eshu/go/internal/telemetry/contract"
)

// Host-failure diagnostic log keys emitted on the existing "component
// extension result" structured log line for ResultOriginHost verdicts. All
// values are bounded (closed HostFailureReason* token or integers) and never
// carry scope, instance, work item, URL, or raw stderr strings.
const (
	LogKeyExtensionStatusFailureReason  = "extension_status.failure_reason"
	LogKeyExtensionStatusExitCode       = "extension_status.exit_code"
	LogKeyExtensionStatusStderrBytes    = "extension_status.stderr_bytes"
	LogKeyExtensionStatusElapsedSeconds = "extension_status.elapsed_seconds"
)

// StatusTelemetry is the production StatusRecorder and ResultRecorder for the
// component-extension worker (#8908). Extracted collectors emit no telemetry
// of their own; their SDK status rows are the operator contract, and this
// adapter turns them into the eshu_dp_component_extension_* instruments plus
// one structured log line per claim result.
//
// Metric labels are collector_kind, state, status_class, and failure_class
// only, folded by telemetry.ComponentExtensionStatusRecorder. The log line
// carries the same bounded fields plus counts. Neither ever carries the scope
// id, instance id, work item id, generation id, source URL, or any payload,
// even though StatusRecord holds some of those for other recorders.
//
// It is safe for concurrent use and never fails a claim: RecordExtensionStatus
// always returns nil. Retryable, terminal, and host-verdict results log at
// WARN; complete, unchanged, and partial SDK results log at INFO.
type StatusTelemetry struct {
	recorder *telemetry.ComponentExtensionStatusRecorder
	logger   *slog.Logger
}

// NewStatusTelemetry builds the adapter. A nil inst disables the metrics and a
// nil logger disables the log line.
func NewStatusTelemetry(inst *telemetry.Instruments, logger *slog.Logger) *StatusTelemetry {
	return &StatusTelemetry{
		recorder: telemetry.NewComponentExtensionStatusRecorder(inst),
		logger:   logger,
	}
}

// RecordExtensionStatus implements StatusRecorder for one validated SDK
// status row. It records metrics only; the log line is per result.
func (t *StatusTelemetry) RecordExtensionStatus(ctx context.Context, record StatusRecord) error {
	if t == nil {
		return nil
	}
	t.recorder.RecordStatus(
		ctx,
		record.CollectorKind,
		string(record.State),
		string(record.Class),
		record.FailureClass,
		record.FactCount,
		record.WarningCount,
		record.SourceLatencyMS,
	)
	return nil
}

// RecordExtensionResult implements ResultRecorder for one claim result.
func (t *StatusTelemetry) RecordExtensionResult(ctx context.Context, record ResultRecord) {
	if t == nil {
		return
	}
	t.recorder.RecordResult(ctx, record.CollectorKind, string(record.State), record.FailureClass, record.RetryAfter)
	t.log(ctx, record)
}

func (t *StatusTelemetry) log(ctx context.Context, record ResultRecord) {
	if t.logger == nil {
		return
	}
	// Host verdicts always carry the retryable or terminal state, so this
	// one state check also logs every host verdict at WARN.
	level := slog.LevelInfo
	if record.State == sdkcollector.ResultRetryable || record.State == sdkcollector.ResultTerminal {
		level = slog.LevelWarn
	}
	if !t.logger.Enabled(ctx, level) {
		return
	}
	attrs := make([]slog.Attr, 0, 26)
	attrs = append(attrs,
		slog.String(telemetry.LogKeyCollectorKind, record.CollectorKind),
		slog.String(telemetry.LogKeyFailureClass, record.FailureClass),
		slog.String(contract.LogKeyExtensionStatusOrigin, string(record.Origin)),
		slog.String(contract.LogKeyExtensionStatusState, string(record.State)),
		slog.Int(contract.LogKeyExtensionStatusCount, record.StatusCount),
		slog.Int(contract.LogKeyExtensionStatusFactCount, record.FactCount),
		slog.Int(contract.LogKeyExtensionStatusWarningCount, record.WarningCount),
		slog.Int(contract.LogKeyExtensionStatusSourceLatencyMS, record.SourceLatencyMS),
		slog.Bool(contract.LogKeyExtensionStatusPartial, record.Partial),
		slog.Float64(contract.LogKeyExtensionStatusRetryAfterSeconds, record.RetryAfter.Seconds()),
		slog.Int(contract.LogKeyExtensionStatusRetryAfterRequestedSeconds, record.RetryAfterRequestedSeconds),
	)
	if record.FailureReason != "" {
		attrs = append(attrs, slog.String(LogKeyExtensionStatusFailureReason, record.FailureReason))
	}
	if record.LaunchExitCode != 0 {
		attrs = append(attrs, slog.Int(LogKeyExtensionStatusExitCode, record.LaunchExitCode))
	}
	if record.LaunchStderrBytes > 0 {
		attrs = append(attrs, slog.Int(LogKeyExtensionStatusStderrBytes, record.LaunchStderrBytes))
	}
	if record.LaunchElapsed > 0 {
		attrs = append(attrs, slog.Float64(LogKeyExtensionStatusElapsedSeconds, record.LaunchElapsed.Seconds()))
	}
	// The satellite's allowlisted stderr figures ride on this one line, so a
	// failed claim adds no extra log volume (#9823).
	if figures := record.InputLimit; figures != nil {
		attrs = append(attrs,
			slog.Int64(contract.LogKeyExtensionStatusInflatedBytes, figures.InflatedBytes),
			slog.Int64(contract.LogKeyExtensionStatusBudgetBytes, figures.BudgetBytes),
			slog.Int64(contract.LogKeyExtensionStatusCompressedBytes, figures.CompressedBytes),
		)
	}
	// The satellite's allowlisted seed figures ride on this one line, so a
	// served window adds no extra log volume (#11387).
	if seed := record.Seed; seed != nil {
		attrs = append(attrs,
			slog.Int64(contract.LogKeyExtensionStatusSeedReadMS, seed.ReadMS),
			slog.Int64(contract.LogKeyExtensionStatusSeedBuckets, seed.Buckets),
			slog.Int64(contract.LogKeyExtensionStatusSeedBytes, seed.Bytes),
		)
	}
	// The AWS satellite's allowlisted per-service read timings and Inspector
	// v2 posture counts ride on this one line for validated aws claims (#12630).
	if timings := record.AWSReadTimings; timings != nil {
		if len(timings.Services) > 0 {
			serviceAttrs := make([]slog.Attr, 0, len(timings.Services))
			for _, svc := range timings.Services {
				serviceAttrs = append(serviceAttrs, slog.Int64(svc.Service, svc.DurationMS))
			}
			attrs = append(attrs, slog.GroupAttrs(contract.LogKeyExtensionStatusAWSServiceReadMS, serviceAttrs...))
		}
		if posture := timings.Posture; posture != nil {
			attrs = append(attrs,
				slog.Int64(contract.LogKeyExtensionStatusAWSPostureDurationMS, posture.DurationMS),
				slog.Int64(contract.LogKeyExtensionStatusAWSPostureCoveragePages, posture.CoveragePages),
				slog.Int64(contract.LogKeyExtensionStatusAWSPostureFindingPages, posture.FindingPages),
				slog.Int64(contract.LogKeyExtensionStatusAWSPostureRows, posture.Rows),
			)
		}
		if timings.DroppedRecords > 0 {
			attrs = append(attrs, slog.Int64(contract.LogKeyExtensionStatusAWSTimingRecordsDropped, timings.DroppedRecords))
		}
		if timings.Truncated {
			attrs = append(attrs, slog.Bool(contract.LogKeyExtensionStatusAWSTimingsTruncated, true))
		}
	}
	t.logger.LogAttrs(ctx, level, "component extension result", attrs...)
}

var (
	_ StatusRecorder = (*StatusTelemetry)(nil)
	_ ResultRecorder = (*StatusTelemetry)(nil)
)
