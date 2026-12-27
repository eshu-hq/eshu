// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package githost

import (
	"context"
	"io/fs"
	"log/slog"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/collector"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	log "github.com/eshu-hq/eshu/go/pkg/log"
)

type streamFailure struct {
	once sync.Once
	err  error
}

func (f *streamFailure) record(err error, cancel context.CancelFunc) {
	f.once.Do(func() {
		f.err = err
		if cancel != nil {
			cancel()
		}
	})
}

// startStream performs synchronous repo discovery, verifies satellite readiness
// once per source, and launches background two-lane streaming workers feeding
// generations into s.stream.
func (s *GitSource) startStream(ctx context.Context) error {
	batch, err := s.discoverRepositories(ctx)
	if err != nil {
		return err
	}
	if len(batch.Repositories) == 0 {
		if s.Logger != nil {
			s.Logger.DebugContext(
				ctx, "collector stream: no repositories discovered",
				log.CollectorKind("git"),
				log.Component(s.componentName()),
				telemetry.PhaseAttr(telemetry.PhaseDiscovery),
			)
		}
		s.stream = make(chan collector.CollectedGeneration)
		close(s.stream)
		return nil
	}

	if err := s.ensureSatelliteReady(ctx); err != nil {
		return err
	}

	resolveStart := time.Now()
	resolved, resolvedCounts, sourceRunID, err := s.resolveRepositories(batch)
	if err != nil {
		return err
	}
	if s.Logger != nil {
		s.Logger.InfoContext(
			ctx, "collector scheduling scan complete",
			log.CollectorKind("git"),
			log.Component(s.componentName()),
			slog.Int("repository_count", len(resolved)),
			slog.Duration("scheduling_scan_duration", time.Since(resolveStart)),
			telemetry.PhaseAttr(telemetry.PhaseDiscovery),
		)
	}

	s.launchStreamWorkers(ctx, resolved, resolvedCounts, sourceRunID, batch.ObservedAt.UTC())
	return nil
}

func (s *GitSource) launchStreamWorkers(
	ctx context.Context,
	resolved []SelectedRepository,
	resolvedCounts []int,
	sourceRunID string,
	observedAt time.Time,
) {
	workers := s.SnapshotWorkers
	if workers <= 0 {
		workers = 8
	}
	largeThreshold := s.largeRepoThreshold()
	largeMaxConcurrent := s.LargeRepoMaxConcurrent
	if largeMaxConcurrent <= 0 {
		largeMaxConcurrent = 2
	}
	largeSem := make(chan struct{}, largeMaxConcurrent)

	streamBuf := s.StreamBuffer
	if streamBuf <= 0 {
		streamBuf = workers
	}
	s.stream = make(chan collector.CollectedGeneration, streamBuf)
	s.streamErr = nil

	var streamSpan trace.Span
	streamCtx := ctx
	if s.Tracer != nil {
		streamCtx, streamSpan = s.Tracer.Start(
			ctx, telemetry.SpanCollectorStream,
			trace.WithAttributes(
				attribute.String("component", s.componentName()),
				attribute.Int("repository_count", len(resolved)),
				attribute.Int("snapshot_workers", workers),
			),
		)
	}

	streamStart := time.Now()
	if s.Logger != nil {
		s.Logger.InfoContext(
			streamCtx, "collector stream started",
			log.CollectorKind("git"),
			log.Component(s.componentName()),
			slog.Int("repository_count", len(resolved)),
			slog.Int("snapshot_workers", workers),
			slog.Int("stream_buffer", streamBuf),
			slog.Int("large_repo_threshold", largeThreshold),
			slog.Int("large_repo_max_concurrent", largeMaxConcurrent),
			telemetry.PhaseAttr(telemetry.PhaseEmission),
		)
	}

	workerCtx, cancel := context.WithCancel(streamCtx)
	smallCh := make(chan SelectedRepository, len(resolved))
	largeCh := make(chan SelectedRepository, len(resolved))

	go s.classifyStreamLanes(workerCtx, resolved, resolvedCounts, largeThreshold, smallCh, largeCh)

	var wg sync.WaitGroup
	failure := &streamFailure{}
	var completed atomic.Int64

	sched := &snapshotScheduler{
		source:      s,
		smallCh:     smallCh,
		largeCh:     largeCh,
		largeSem:    largeSem,
		streamCtx:   streamCtx,
		workerCtx:   workerCtx,
		cancel:      cancel,
		sourceRunID: sourceRunID,
		observedAt:  observedAt,
		failure:     failure,
		completed:   &completed,
	}

	largePreferring := largeMaxConcurrent
	if largePreferring > workers {
		largePreferring = workers
	}
	if largePreferring >= workers && workers > 1 {
		largePreferring = workers - 1
	}

	for i := 0; i < workers; i++ {
		workerID := i + 1
		preferLarge := i < largePreferring
		wg.Add(1)
		go func() {
			defer wg.Done()
			if preferLarge {
				sched.runLargePreferring(workerID)
				return
			}
			sched.runSmallPreferring(workerID)
		}()
	}

	go s.finalizeStream(ctx, &wg, cancel, failure, &completed, len(resolved), workers, streamStart, streamSpan)
}

func (s *GitSource) classifyStreamLanes(
	workerCtx context.Context,
	resolved []SelectedRepository,
	resolvedCounts []int,
	largeThreshold int,
	smallCh chan<- SelectedRepository,
	largeCh chan<- SelectedRepository,
) {
	defer close(smallCh)
	defer close(largeCh)
	for i, repo := range resolved {
		large := resolvedCounts[i] > largeThreshold
		if s.Instruments != nil {
			tier := "small"
			if large {
				tier = "large"
			}
			s.Instruments.LargeRepoClassifications.Add(
				workerCtx, 1,
				metric.WithAttributes(attribute.String(telemetry.MetricDimensionRepoSizeTier, tier)),
			)
		}
		ch := smallCh
		if large {
			ch = largeCh
			if s.Logger != nil {
				s.Logger.InfoContext(workerCtx, "large repository queued", log.RepoPath(repo.RepoPath))
			}
		}
		select {
		case ch <- repo:
		case <-workerCtx.Done():
			return
		}
	}
}

func (s *GitSource) finalizeStream(
	ctx context.Context,
	wg *sync.WaitGroup,
	cancel context.CancelFunc,
	failure *streamFailure,
	completed *atomic.Int64,
	totalRepos int,
	workers int,
	streamStart time.Time,
	streamSpan trace.Span,
) {
	wg.Wait()
	cancel()
	firstErr := failure.err
	s.streamErr = firstErr

	streamDuration := time.Since(streamStart).Seconds()
	completedCount := completed.Load()

	if s.Instruments != nil {
		s.Instruments.CollectorObserveDuration.Record(
			ctx, streamDuration,
			metric.WithAttributes(
				telemetry.AttrCollectorKind("git"),
				attribute.String("component", s.componentName()),
			),
		)
	}
	if streamSpan != nil {
		streamSpan.SetAttributes(
			attribute.Int64("repos_completed", completedCount),
			attribute.Int("repos_total", totalRepos),
			attribute.Float64("duration_seconds", streamDuration),
		)
		if firstErr != nil {
			streamSpan.RecordError(firstErr)
		}
		streamSpan.End()
	}
	if s.Logger != nil {
		logAttrs := []any{
			log.CollectorKind("git"),
			log.Component(s.componentName()),
			slog.Int64("repos_completed", completedCount),
			slog.Int("repos_total", totalRepos),
			slog.Int("snapshot_workers", workers),
			slog.Float64("duration_seconds", streamDuration),
			telemetry.PhaseAttr(telemetry.PhaseEmission),
		}
		if firstErr != nil {
			logAttrs = append(logAttrs, log.Err(firstErr), telemetry.FailureClassAttr("stream_snapshot_failure"))
			s.Logger.ErrorContext(ctx, "collector stream failed", logAttrs...)
		} else {
			s.Logger.InfoContext(ctx, "collector stream completed", logAttrs...)
		}
	}
	close(s.stream)
}

var countRepositoryFilesFn = countRepositoryFiles

func selectedRepositoryFileCount(repo SelectedRepository) int {
	if repo.Delta {
		return len(repo.FileTargets)
	}
	return countRepositoryFilesFn(repo.RepoPath)
}

func countRepositoryFiles(repoPath string) int {
	count := 0
	_ = filepath.WalkDir(repoPath, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			switch d.Name() {
			case ".git", "node_modules", "vendor", ".venv", "__pycache__":
				return filepath.SkipDir
			}
			return nil
		}
		count++
		return nil
	})
	return count
}
