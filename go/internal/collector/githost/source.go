// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package githost

import (
	"context"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"
	"time"

	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/collector"
	"github.com/eshu-hq/eshu/go/internal/collector/githost/fscopy"
	repositoryidentity "github.com/eshu-hq/eshu/go/internal/contract/repo/identity"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/scope"
	log "github.com/eshu-hq/eshu/go/pkg/log"
)

// Next returns the next collected repository generation from the current
// stream. When the stream is exhausted, it resets the source so the next call
// triggers a fresh discovery cycle.
func (s *GitSource) Next(ctx context.Context) (collector.CollectedGeneration, bool, error) {
	if !s.started {
		if s.Selector == nil {
			return collector.CollectedGeneration{}, false, fmt.Errorf("git repository selector is required")
		}
		if err := s.startStream(ctx); err != nil {
			return collector.CollectedGeneration{}, false, err
		}
		s.started = true
	}

	select {
	case gen, ok := <-s.stream:
		if !ok {
			// Channel closed: stream exhausted. Reset for next discovery cycle.
			s.started = false
			if s.streamErr != nil {
				err := s.streamErr
				s.streamErr = nil
				return collector.CollectedGeneration{}, false, err
			}
			return collector.CollectedGeneration{}, false, nil
		}
		return gen, true, nil
	case <-ctx.Done():
		return collector.CollectedGeneration{}, false, fmt.Errorf("git source next canceled: %w", ctx.Err())
	}
}

// logDiscoveryFailure marks the active scope.assign span as failed and logs a
// failed selection cycle (#8084): WARN when it is retryable (the collector
// loop skips the cycle), ERROR otherwise. A shutdown cancel is not a failure.
func (s *GitSource) logDiscoveryFailure(ctx context.Context, err error) {
	if err == nil || ctx.Err() != nil {
		return
	}
	span := trace.SpanFromContext(ctx)
	span.RecordError(err)
	span.SetStatus(codes.Error, err.Error())
	if s.Logger == nil {
		return
	}
	retryable := collector.IsRetryable(err)
	logFn := s.Logger.ErrorContext
	if retryable {
		logFn = s.Logger.WarnContext
	}
	logFn(
		ctx, "collector discovery failed",
		log.CollectorKind("git"),
		slog.Bool("retryable", retryable),
		log.Err(err),
	)
}

func syncFilesystemRepositoriesWithOptions(
	ctx context.Context,
	config RepoSyncConfig,
	repositoryIDs []string,
	allDiscoveredRepoIDs []string,
	baselineResolver DeltaBaselineResolver,
	logger *slog.Logger,
) (FilesystemSyncSelection, error) {
	var resolveBaseline func(context.Context, string) (fscopy.BaselineState, bool, error)
	if baselineResolver != nil {
		resolveBaseline = func(callCtx context.Context, selectedPath string) (fscopy.BaselineState, bool, error) {
			scopeID := filesystemScopeID(config, selectedPath)
			if scopeID == "" {
				return fscopy.BaselineState{}, false, nil
			}
			base, err := baselineResolver.DeltaSyncBaseline(callCtx, scopeID)
			if err != nil {
				return fscopy.BaselineState{}, false, fmt.Errorf("resolve delta baseline for %q: %w", scopeID, err)
			}
			state := fscopy.BaselineState{
				ActiveCommitSHA:              base.ActiveCommitSHA,
				NewestActivatedFullCommitSHA: base.NewestActivatedFullCommitSHA,
				ActiveIsDelta:                base.ActiveIsDelta,
			}
			if depthResolver, ok := baselineResolver.(DeltaChainDepthResolver); ok && base.ActiveIsDelta {
				state.HasChainDepth = true
				state.ChainDepth, state.ChainDepthErr = depthResolver.DeltaChainDepth(callCtx, scopeID)
			}
			return state, true, nil
		}
	}
	synced, err := fscopy.SyncRepositories(ctx, fscopy.SyncConfig{
		ReposDir:         config.ReposDir,
		FilesystemRoot:   config.FilesystemRoot,
		FilesystemDirect: config.FilesystemDirect,
		ForceReindex:     config.ForceReindex,
		RepoShardIndex:   config.RepoShardIndex,
		CheckoutName:     repoCheckoutName,
	}, repositoryIDs, fscopy.SyncOptions{
		AllDiscoveredRepoIDs: allDiscoveredRepoIDs,
		ResolveBaseline:      resolveBaseline,
		Logger:               logger,
	})
	if err != nil {
		return FilesystemSyncSelection{}, fmt.Errorf("sync filesystem repositories: %w", err)
	}
	return synced, nil
}

func fscopyDeltaMapToGitSyncDelta(deltas map[string]fscopy.Delta) map[string]GitSyncDelta {
	if len(deltas) == 0 {
		return nil
	}
	out := make(map[string]GitSyncDelta, len(deltas))
	for repoPath, d := range deltas {
		if d.IsEmpty() {
			continue
		}
		out[repoPath] = GitSyncDelta{
			ChangedFileTargets:   d.ChangedFileTargets,
			DeletedRelativePaths: d.DeletedRelativePaths,
			BaselineCommitSHA:    d.BaselineCommitSHA,
			UnionBaseCommitSHA:   d.UnionBaseCommitSHA,
		}
	}
	return out
}

func filesystemScopeID(config RepoSyncConfig, selectedPath string) string {
	canonical := canonicalLocalPath(selectedPath)
	remoteURL := ""
	if strings.TrimSpace(config.GithubOrg) != "" {
		remoteURL = repoRemoteURL(config, filepath.Base(canonical))
	}
	metadata, err := repositoryidentity.MetadataFor(filepath.Base(canonical), canonical, remoteURL)
	if err != nil {
		return ""
	}
	return buildScope(metadata, "").ScopeID
}

func filesystemRepoPaths(config RepoSyncConfig, repoID string) (string, string, error) {
	sourcePath, targetPath, err := fscopy.RepoPaths(fscopy.SyncConfig{
		ReposDir:         config.ReposDir,
		FilesystemRoot:   config.FilesystemRoot,
		FilesystemDirect: config.FilesystemDirect,
		ForceReindex:     config.ForceReindex,
		CheckoutName:     repoCheckoutName,
	}, repoID)
	if err != nil {
		return "", "", fmt.Errorf("resolve filesystem repo paths for %q: %w", repoID, err)
	}
	return sourcePath, targetPath, nil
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
