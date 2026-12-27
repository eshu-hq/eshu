// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package githost

import (
	"context"
	"fmt"
	"log/slog"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	sdkcollector "github.com/eshu-hq/eshu-sdk/collector"
	"github.com/eshu-hq/eshu/go/internal/collector"
	"github.com/eshu-hq/eshu/go/internal/collector/gitsatellite"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/repositoryidentity"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	log "github.com/eshu-hq/eshu/go/pkg/log"
)

func (s *GitSource) satellite() SatelliteStreamer {
	if s.Satellite != nil {
		return s.Satellite
	}
	return gitsatellite.Client{
		BinaryPath:  s.SnapshotOptions.BinaryPath,
		Tracer:      s.Tracer,
		Instruments: s.Instruments,
		Logger:      s.Logger,
	}
}

func (s *GitSource) ensureSatelliteReady(ctx context.Context) error {
	s.readinessMu.Lock()
	defer s.readinessMu.Unlock()
	if s.readyOK {
		return nil
	}
	info, err := s.satellite().VerifyReadiness(ctx)
	if err != nil {
		return fmt.Errorf("verify git satellite readiness: %w", err)
	}
	s.readyInfo = info
	s.readyOK = true
	return nil
}

// discoverRepositories runs repo selection with telemetry instrumentation.
func (s *GitSource) discoverRepositories(ctx context.Context) (SelectionBatch, error) {
	if s.Tracer != nil {
		ctx, span := s.Tracer.Start(ctx, telemetry.SpanScopeAssign)
		defer span.End()

		start := time.Now()
		batch, err := s.Selector.SelectRepositories(ctx)
		duration := time.Since(start).Seconds()

		if s.Instruments != nil {
			s.Instruments.ScopeAssignDuration.Record(
				ctx, duration,
				metric.WithAttributes(
					telemetry.AttrCollectorKind("git"),
					telemetry.AttrSourceSystem("git"),
				),
			)
		}

		if s.Logger != nil && err == nil {
			logFn := s.Logger.InfoContext
			if len(batch.Repositories) == 0 {
				logFn = s.Logger.DebugContext
			}
			logFn(
				ctx, "collector discovery completed",
				log.CollectorKind("git"),
				slog.Int("repository_count", len(batch.Repositories)),
			)
		}

		s.logDiscoveryFailure(ctx, err)
		if err != nil {
			return batch, fmt.Errorf("discover repositories: %w", err)
		}
		return batch, nil
	}

	batch, err := s.Selector.SelectRepositories(ctx)
	s.logDiscoveryFailure(ctx, err)
	if err != nil {
		return batch, fmt.Errorf("discover repositories: %w", err)
	}
	return batch, nil
}

func (s *GitSource) resolveRepositories(batch SelectionBatch) ([]SelectedRepository, []int, string, error) {
	resolved := make([]SelectedRepository, 0, len(batch.Repositories))
	paths := make([]string, 0, len(batch.Repositories))

	for _, repo := range batch.Repositories {
		absPath, err := filepath.Abs(repo.RepoPath)
		if err != nil {
			return nil, nil, "", fmt.Errorf("resolve selected repo path %q: %w", repo.RepoPath, err)
		}
		resolvedRepo := repo
		resolvedRepo.RepoPath = absPath
		if len(resolvedRepo.FileTargets) > 0 {
			resolvedRepo.FileTargets = append([]string(nil), resolvedRepo.FileTargets...)
		}
		if len(resolvedRepo.GitRefs) > 0 {
			resolvedRepo.GitRefs = cloneGitRefs(resolvedRepo.GitRefs)
		}
		if len(resolvedRepo.DeletedRelativePaths) > 0 {
			resolvedRepo.DeletedRelativePaths = append([]string(nil), resolvedRepo.DeletedRelativePaths...)
		}
		resolved = append(resolved, resolvedRepo)
		paths = append(paths, absPath)
	}

	type repoWithCount struct {
		repo  SelectedRepository
		count int
	}
	pairs := make([]repoWithCount, len(resolved))
	countWorkers := runtime.NumCPU()
	var wg sync.WaitGroup
	countSem := make(chan struct{}, countWorkers)
	for i := range resolved {
		if resolved[i].Delta {
			pairs[i] = repoWithCount{repo: resolved[i], count: len(resolved[i].FileTargets)}
			continue
		}
		wg.Add(1)
		countSem <- struct{}{}
		go func(idx int) {
			defer wg.Done()
			defer func() { <-countSem }()
			pairs[idx] = repoWithCount{repo: resolved[idx], count: selectedRepositoryFileCount(resolved[idx])}
		}(i)
	}
	wg.Wait()
	sort.SliceStable(pairs, func(i, j int) bool {
		return pairs[i].count > pairs[j].count
	})
	counts := make([]int, len(pairs))
	for i := range pairs {
		resolved[i] = pairs[i].repo
		counts[i] = pairs[i].count
	}

	sourceRunID := facts.StableID(
		"GitCollectorSnapshotRun",
		map[string]any{
			"component":             s.componentName(),
			"observed_at":           batch.ObservedAt.UTC().Format(time.RFC3339Nano),
			"selected_repositories": paths,
		},
	)

	return resolved, counts, sourceRunID, nil
}

func (s *GitSource) processRepo(
	streamCtx context.Context,
	workerCtx context.Context,
	repo SelectedRepository,
	afterSnapshot func(),
	sourceRunID string,
	observedAt time.Time,
	workerID int,
	failure *streamFailure,
	cancel context.CancelFunc,
	completed *atomic.Int64,
) {
	repoCtx, cancelRepo := context.WithCancel(streamCtx)
	stopAbort := context.AfterFunc(workerCtx, cancelRepo)

	gen, err := s.snapshotOneRepository(repoCtx, repo, sourceRunID, observedAt, workerID)
	if afterSnapshot != nil {
		afterSnapshot()
	}
	if err != nil {
		stopAbort()
		cancelRepo()
		if s.Instruments != nil {
			s.Instruments.ReposSnapshotted.Add(streamCtx, 1, metric.WithAttributes(attribute.String("status", "failed")))
		}
		failure.record(err, cancel)
		return
	}

	completed.Add(1)
	origStreamErr := gen.FactStreamErr
	gen.FactStreamErr = func() error {
		cancelRepo()
		if origStreamErr != nil {
			return origStreamErr()
		}
		return nil
	}

	select {
	case s.stream <- gen:
		stopAbort()
	case <-workerCtx.Done():
		stopAbort()
		cancelRepo()
		if gen.Facts != nil {
			for range gen.Facts {
			}
		}
	}
}

func (s *GitSource) snapshotOneRepository(
	ctx context.Context,
	repository SelectedRepository,
	sourceRunID string,
	observedAt time.Time,
	workerID int,
) (collector.CollectedGeneration, error) {
	var span trace.Span
	if s.Tracer != nil {
		ctx, span = s.Tracer.Start(ctx, telemetry.SpanFactEmit)
		defer span.End()
	}

	start := time.Now()
	repoPath := repository.RepoPath
	repositoryName := repository.DisplayName
	if strings.TrimSpace(repositoryName) == "" {
		repositoryName = filepath.Base(repoPath)
	}

	metadata, err := repositoryidentity.MetadataFor(repositoryName, repoPath, repository.RemoteURL)
	if err != nil {
		return collector.CollectedGeneration{}, fmt.Errorf("build repository metadata for %q: %w", repoPath, err)
	}

	scopeValue := buildScope(metadata, repository.Ref)
	generation := buildGeneration(
		scopeValue.ScopeID,
		sourceRunID,
		repoPath,
		observedAt,
		"",
		repository.SourceCommitSHA,
		repository.Delta,
	)
	if !repository.Delta {
		generation.PreparseIdentity = repository.PreparseIdentity
	} else {
		generation.DeltaBaselineCommitSHA = repository.DeltaBaselineCommitSHA
		generation.DeltaUnionBaseCommitSHA = repository.DeltaUnionBaseCommitSHA
	}
	if repository.Reconcile {
		generation.ReconcileReason = repository.ReconcileReason
		if strings.TrimSpace(generation.ReconcileReason) == "" {
			generation.ReconcileReason = "unspecified"
		}
	}
	generation.DefaultBranchChanged = repository.DefaultBranchChanged

	fileCount := selectedRepositoryFileCount(repository)
	scopeKind := string(scopeValue.ScopeKind)
	sizeTier := s.repoSizeTier(fileCount)

	req := s.buildSatelliteRequest(repository, scopeValue, generation, sourceRunID, observedAt, repositoryName)
	req.OnTerminal = func(meta gitsatellite.TerminalMetadata) {
		s.handleTerminalMetadata(ctx, repoPath, scopeKind, sizeTier, fileCount, workerID, start, meta)
	}

	collected, err := s.satellite().StreamRepository(ctx, req)
	if err != nil {
		return collector.CollectedGeneration{}, fmt.Errorf("stream repository %q via git satellite: %w", repoPath, err)
	}
	if repository.CommitFSManifest != nil {
		commitManifest, prevOnCommitted := repository.CommitFSManifest, collected.OnCommitted
		collected.OnCommitted = func(commitCtx context.Context) error {
			if prevOnCommitted != nil {
				if err := prevOnCommitted(commitCtx); err != nil {
					return err
				}
			}
			return commitManifest()
		}
	}
	return collected, nil
}

func (s *GitSource) buildSatelliteRequest(
	repository SelectedRepository,
	scopeValue scope.IngestionScope,
	generation scope.ScopeGeneration,
	sourceRunID string,
	observedAt time.Time,
	displayName string,
) gitsatellite.CollectRequest {
	ignoredGlobs := make([]string, 0, len(s.SnapshotOptions.DiscoveryOptions.IgnoredPathGlobs))
	for _, rule := range s.SnapshotOptions.DiscoveryOptions.IgnoredPathGlobs {
		ignoredGlobs = append(ignoredGlobs, rule.Pattern+"="+rule.Reason)
	}
	return gitsatellite.CollectRequest{
		InstanceID:              s.componentName(),
		Scope:                   scopeValue,
		Generation:              generation,
		SourceRunID:             sourceRunID,
		ObservedAt:              observedAt,
		RepoPath:                repository.RepoPath,
		GitTreePath:             repository.GitTreePath,
		RemoteURL:               repository.RemoteURL,
		ReposDir:                s.SnapshotOptions.ReposDir,
		Ref:                     repository.Ref,
		DisplayName:             displayName,
		Language:                repository.Language,
		IsDependency:            repository.IsDependency,
		GitlabHost:              s.SnapshotOptions.GitlabHost,
		FileTargets:             repository.FileTargets,
		DeletedRelativePaths:    repository.DeletedRelativePaths,
		DeltaBaselineCommitSHA:  repository.DeltaBaselineCommitSHA,
		DeltaUnionBaseCommitSHA: repository.DeltaUnionBaseCommitSHA,
		DeltaIncremental:        repository.DeltaIncremental,
		Reconcile:               repository.Reconcile,
		ReconcileReason:         repository.ReconcileReason,
		DefaultBranchChanged:    repository.DefaultBranchChanged,
		SourceCommitSHA:         repository.SourceCommitSHA,
		EmitDataflow:            s.SnapshotOptions.EmitDataflow,
		ParseWorkers:            s.SnapshotOptions.ParseWorkers,
		SCIPEnabled:             s.SnapshotOptions.SCIP.Enabled,
		SCIPLanguages:           s.SnapshotOptions.SCIP.Languages,
		IgnoredPathGlobs:        ignoredGlobs,
		PreservedPathGlobs:      s.SnapshotOptions.DiscoveryOptions.PreservedPathGlobs,
	}
}

func (s *GitSource) handleTerminalMetadata(
	ctx context.Context,
	repoPath string,
	scopeKind string,
	sizeTier string,
	fileCount int,
	workerID int,
	start time.Time,
	meta gitsatellite.TerminalMetadata,
) {
	if meta.State == sdkcollector.ResultRetryable || meta.State == sdkcollector.ResultTerminal {
		return
	}
	s.recordSnapshotCompleted(ctx, repoPath, scopeKind, sizeTier, fileCount, meta.FactCount, workerID, time.Since(start).Seconds())
	if meta.State != sdkcollector.ResultUnchanged {
		if reason := strings.TrimSpace(meta.PreparseDropReason); reason != "" &&
			s.Instruments != nil && s.Instruments.PreparseIdentityDropped != nil {
			s.Instruments.PreparseIdentityDropped.Add(ctx, 1, metric.WithAttributes(attribute.String("reason", reason)))
		}
	}
}

func (s *GitSource) recordSnapshotCompleted(
	ctx context.Context,
	repoPath string,
	scopeKind string,
	sizeTier string,
	fileCount int,
	factCount int,
	workerID int,
	duration float64,
) {
	if s.Instruments != nil {
		s.Instruments.RepoSnapshotDuration.Record(
			ctx, duration,
			metric.WithAttributes(
				telemetry.AttrScopeKind(scopeKind),
				telemetry.AttrRepoSizeTier(sizeTier),
			),
		)
		s.Instruments.ReposSnapshotted.Add(
			ctx, 1,
			metric.WithAttributes(attribute.String("status", "succeeded")),
		)
		s.Instruments.FactEmitDuration.Record(
			ctx, duration,
			metric.WithAttributes(
				telemetry.AttrCollectorKind("git"),
				telemetry.AttrSourceSystem("git"),
				telemetry.AttrScopeKind(scopeKind),
			),
		)
		s.Instruments.FactsEmitted.Add(
			ctx, int64(factCount),
			metric.WithAttributes(
				telemetry.AttrCollectorKind("git"),
				telemetry.AttrSourceSystem("git"),
				telemetry.AttrScopeKind(scopeKind),
			),
		)
	}
	if s.Logger != nil {
		logAttrs := []any{
			log.CollectorKind("git"),
			log.RepoPath(repoPath),
			slog.Int("file_count", fileCount),
			slog.Int("fact_count", factCount),
		}
		if workerID > 0 {
			logAttrs = append(logAttrs, log.WorkerID(fmt.Sprintf("%d", workerID)))
		}
		s.Logger.InfoContext(ctx, "collector snapshot completed", logAttrs...)
	}
}

func (s *GitSource) componentName() string {
	if s.Component == "" {
		return "collector-git"
	}
	return s.Component
}

const defaultLargeRepoThreshold = 500

func (s *GitSource) largeRepoThreshold() int {
	if s.LargeRepoThreshold <= 0 {
		return defaultLargeRepoThreshold
	}
	return s.LargeRepoThreshold
}

func (s *GitSource) repoSizeTier(fileCount int) string {
	if fileCount > s.largeRepoThreshold() {
		return "large"
	}
	return "small"
}

func buildScope(repo repositoryidentity.Metadata, ref string) scope.IngestionScope {
	metadata := map[string]string{
		"repo_id":    repo.ID,
		"repo_name":  repo.Name,
		"source_key": repo.ID,
	}
	if repo.RepoSlug != "" {
		metadata["repo_slug"] = repo.RepoSlug
	}
	if repo.RemoteURL != "" {
		metadata["remote_url"] = repo.RemoteURL
	}
	if repo.LocalPath != "" {
		metadata["local_path"] = repo.LocalPath
	}

	scopeID := scope.GitRepositoryScopePrefix + repo.ID
	scopeKind := scope.KindRepository
	if ref != "" {
		scopeID = scopeID + "@" + ref
		scopeKind = scope.KindRepositoryRef
		metadata["ref"] = ref
	}

	return scope.IngestionScope{
		ScopeID:       scopeID,
		SourceSystem:  "git",
		ScopeKind:     scopeKind,
		CollectorKind: scope.CollectorGit,
		PartitionKey:  repo.ID,
		Metadata:      metadata,
	}
}

func buildGeneration(
	scopeID string,
	sourceRunID string,
	repoPath string,
	observedAt time.Time,
	freshnessHint string,
	sourceCommitSHA string,
	isDelta bool,
) scope.ScopeGeneration {
	return scope.ScopeGeneration{
		GenerationID: facts.StableID(
			"GitRepositorySnapshot",
			map[string]any{
				"repo_path":     repoPath,
				"source_run_id": sourceRunID,
			},
		),
		ScopeID:         scopeID,
		ObservedAt:      observedAt,
		IngestedAt:      observedAt,
		Status:          scope.GenerationStatusPending,
		TriggerKind:     scope.TriggerKindSnapshot,
		FreshnessHint:   freshnessHint,
		SourceCommitSHA: sourceCommitSHA,
		IsDelta:         isDelta,
	}
}
