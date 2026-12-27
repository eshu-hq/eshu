// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package git

import (
	"context"
	"log/slog"
	"path/filepath"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/collector/repo/discovery"
	"github.com/eshu-hq/eshu/go/internal/collector/repo/git/codeowners"
	"github.com/eshu-hq/eshu/go/internal/collector/repo/git/model"
	"github.com/eshu-hq/eshu/go/internal/collector/repo/git/submodule"
	"github.com/eshu-hq/eshu/go/internal/collector/repo/git/workflow/image"
	"github.com/eshu-hq/eshu/go/internal/parser"
	"github.com/eshu-hq/eshu/go/internal/parser/shared"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

type snapshotDiscoveryResult struct {
	fileSet                          discovery.RepoFileSet
	discoveryStats                   discovery.DiscoveryStats
	workflowImageFileMetas           []model.ContentFileMeta
	tfstateCandidates                []TerraformStateCandidate
	gitmodulesCandidateRelativePaths []string
	codeownersCandidateRelativePaths []string
	parserFiles                      []discovery.FileWithSize
	documentationFiles               []discovery.FileWithSize
	oversizeFiles                    []SkippedOversizeFile
	preScanFileSet                   discovery.RepoFileSet
	prescanSession                   snapshotPrescanSession
	deltaDeletedRelativePaths        []string
	fastPathDiscovery                bool
}

func discoverNativeSnapshotInputs(
	ctx context.Context,
	logger *slog.Logger,
	repoPath string,
	scopeID string,
	repository SelectedRepository,
	registry parser.Registry,
	discoveryOpts discovery.Options,
	effectiveOpts discovery.Options,
	configDigest string,
	deltaChangedRelativePaths []string,
	deltaDeletedRelativePaths []string,
	deltaRelativePaths []string,
) (snapshotDiscoveryResult, error) {
	out := snapshotDiscoveryResult{
		deltaDeletedRelativePaths: deltaDeletedRelativePaths,
	}
	warmCache, fastPath := tryWarmFencedDeltaDiscovery(
		repoPath, scopeID, repository, deltaRelativePaths, configDigest,
	)
	out.fastPathDiscovery = fastPath
	if fastPath {
		out.fileSet = discovery.RepoFileSet{RepoRoot: repoPath}
		if len(repository.FileTargets) > 0 {
			var generatedSkippedRelPaths []string
			var err error
			out.fileSet, generatedSkippedRelPaths, err = resolveNativeSnapshotFileSetForTargetsWithGeneratedSkips(
				repoPath, repository.FileTargets, registry, discoveryOpts, &out.discoveryStats, true,
			)
			if err != nil {
				return snapshotDiscoveryResult{}, err
			}
			if len(generatedSkippedRelPaths) > 0 {
				out.deltaDeletedRelativePaths = sortUniquePathStrings(append(out.deltaDeletedRelativePaths, generatedSkippedRelPaths...))
			}
		}
		admission := newSymlinkAdmission(repoPath, registry, effectiveOpts)
		admitWorkflowPath := func(path string) bool {
			cat := admission.category(path)
			if cat == "" {
				return false
			}
			admitted, _ := admission.symlinkTargetAdmitted(path, cat)
			return admitted
		}
		var readFailures int
		out.workflowImageFileMetas, readFailures = image.CurrentWorkflowImageFileMetasFromDirWithReadFailures(
			repoPath, out.fileSet.Files, effectiveOpts, admitWorkflowPath,
		)
		markSnapshotDegradedOn(ctx, readFailures, telemetry.PreparseDropWorkflowDigestFailed)
		out.fileSet.Files, out.tfstateCandidates = extractTerraformStateCandidates(repoPath, out.fileSet.Files)
		out.fileSet.Files, out.gitmodulesCandidateRelativePaths = submodule.ExtractGitmodulesCandidateFiles(repoPath, out.fileSet.Files)
		out.fileSet.Files, out.codeownersCandidateRelativePaths = codeowners.ExtractCodeownersCandidateFiles(repoPath, out.fileSet.Files)
		out.codeownersCandidateRelativePaths = codeowners.ResolvedCodeownersCandidateRelativePaths(repoPath, true, deltaRelativePaths, out.codeownersCandidateRelativePaths)
		out.parserFiles, out.documentationFiles = partitionNativeSnapshotFiles(out.fileSet.Files, registry)
		var oversizeTargets []SkippedOversizeFile
		out.parserFiles, oversizeTargets = splitOversizeParserFiles(repoPath, out.parserFiles, shared.SourceReadCap())
		out.deltaDeletedRelativePaths = withOversizeDeltaTombstones(out.deltaDeletedRelativePaths, oversizeTargets)
		out.oversizeFiles = oversizeTargets
		addOversizeSkips(&out.discoveryStats, len(oversizeTargets))
		warmCache.UpdateDiscoveredPreScanRelPaths(
			deltaRelativePaths,
			discovery.FilePaths(parserPreScanFiles(out.parserFiles)),
			nil,
		)
		cachedAbsPaths := warmCache.DiscoveredPreScanAbsPaths()
		preScanFiles := make([]discovery.FileWithSize, len(cachedAbsPaths))
		for i, p := range cachedAbsPaths {
			preScanFiles[i] = discovery.FileWithSize{Path: p, Size: discovery.SizeUnavailable}
		}
		out.preScanFileSet = discovery.RepoFileSet{RepoRoot: repoPath, Files: preScanFiles}
		out.prescanSession = newWarmSnapshotPrescanSession(
			repository.PrescanCacheDir,
			warmCache,
			deltaChangedRelativePaths,
			out.deltaDeletedRelativePaths,
		)
		return out, nil
	}

	fullFileSet, stats, hasSymlinks, err := resolveNativeSnapshotFileSetFn(repoPath, registry, discoveryOpts)
	if err != nil {
		return snapshotDiscoveryResult{}, err
	}
	out.discoveryStats = stats
	out.fileSet = fullFileSet
	if repository.Delta && len(repository.FileTargets) == 0 {
		out.fileSet = discovery.RepoFileSet{RepoRoot: fullFileSet.RepoRoot}
	} else if len(repository.FileTargets) > 0 {
		// Throwaway stats: full discovery above already counted generated skips.
		var deltaFilterStats discovery.DiscoveryStats
		var generatedSkippedRelPaths []string
		out.fileSet, generatedSkippedRelPaths, err = resolveNativeSnapshotFileSetForTargetsWithGeneratedSkips(
			repoPath, repository.FileTargets, registry, discoveryOpts, &deltaFilterStats, repository.Delta,
		)
		if err != nil {
			return snapshotDiscoveryResult{}, err
		}
		if repository.Delta && len(generatedSkippedRelPaths) > 0 {
			out.deltaDeletedRelativePaths = sortUniquePathStrings(append(out.deltaDeletedRelativePaths, generatedSkippedRelPaths...))
		}
	}
	if repository.Delta {
		var readFailures int
		out.workflowImageFileMetas, readFailures = image.CurrentWorkflowImageFileMetasWithReadFailures(repoPath, out.fileSet.Files, fullFileSet.Files)
		markSnapshotDegradedOn(ctx, readFailures, telemetry.PreparseDropWorkflowDigestFailed)
	}
	out.fileSet.Files, out.tfstateCandidates = extractTerraformStateCandidates(repoPath, out.fileSet.Files)
	out.fileSet.Files, out.gitmodulesCandidateRelativePaths = submodule.ExtractGitmodulesCandidateFiles(repoPath, out.fileSet.Files)
	out.fileSet.Files, out.codeownersCandidateRelativePaths = codeowners.ExtractCodeownersCandidateFiles(repoPath, out.fileSet.Files)
	out.codeownersCandidateRelativePaths = codeowners.ResolvedCodeownersCandidateRelativePaths(repoPath, repository.Delta, deltaRelativePaths, out.codeownersCandidateRelativePaths)
	out.parserFiles, out.documentationFiles = partitionNativeSnapshotFiles(out.fileSet.Files, registry)
	fullParserFiles, _ := partitionNativeSnapshotFiles(fullFileSet.Files, registry)
	var oversizeTargets []SkippedOversizeFile
	out.parserFiles, oversizeTargets = splitOversizeParserFiles(fullFileSet.RepoRoot, out.parserFiles, shared.SourceReadCap())
	if repository.Delta {
		out.deltaDeletedRelativePaths = withOversizeDeltaTombstones(out.deltaDeletedRelativePaths, oversizeTargets)
	}
	fullParserFiles, out.oversizeFiles = splitOversizeParserFiles(fullFileSet.RepoRoot, fullParserFiles, shared.SourceReadCap())
	addOversizeSkips(&out.discoveryStats, len(out.oversizeFiles))
	out.preScanFileSet = discovery.RepoFileSet{
		RepoRoot: fullFileSet.RepoRoot,
		Files: sortUniqueFileWithSizeSlice(append(
			parserPreScanFiles(fullParserFiles),
			parserPreScanFiles(out.parserFiles)...,
		)),
	}
	out.prescanSession = startSnapshotPrescanSession(
		ctx, logger,
		repository.PrescanCacheDir,
		scopeID,
		repoPath,
		fullFileSet.FilePaths(),
		configDigest,
		hasSymlinks,
		repository.Delta,
		repository.DeltaBaselineCommitSHA,
		deltaChangedRelativePaths,
		out.deltaDeletedRelativePaths,
	)
	out.prescanSession.setDiscoveredPreScanPaths(out.preScanFileSet.FilePaths())
	return out, nil
}

func relativePathsForSnapshotTargets(repoPath string, fileTargets []string) []string {
	relativePaths := make([]string, 0, len(fileTargets))
	for _, fileTarget := range fileTargets {
		absoluteTarget, err := filepath.Abs(fileTarget)
		if err != nil {
			continue
		}
		if resolvedTarget, resolveErr := filepath.EvalSymlinks(absoluteTarget); resolveErr == nil {
			absoluteTarget = resolvedTarget
		}
		relativePath, err := filepath.Rel(repoPath, absoluteTarget)
		if err != nil {
			continue
		}
		relativePaths = append(relativePaths, filepath.ToSlash(filepath.Clean(relativePath)))
	}
	return normalizeSnapshotRelativePaths(relativePaths)
}

func normalizeSnapshotRelativePaths(relativePaths []string) []string {
	normalized := make([]string, 0, len(relativePaths))
	for _, relativePath := range relativePaths {
		relativePath = filepath.ToSlash(filepath.Clean(relativePath))
		if relativePath == "." || relativePath == "" || relativePath == ".." ||
			strings.HasPrefix(relativePath, "../") || strings.HasPrefix(relativePath, "/") {
			continue
		}
		normalized = append(normalized, relativePath)
	}
	return sortUniquePathStrings(normalized)
}
