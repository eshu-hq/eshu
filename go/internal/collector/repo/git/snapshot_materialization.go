// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package git

import (
	"context"
	"crypto/sha1" // #nosec G505 -- non-cryptographic content-addressing digest for snapshot deduplication, not a security primitive
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/collector/repo/git/docs"
	"github.com/eshu-hq/eshu/go/internal/collector/repo/git/model"

	"github.com/eshu-hq/eshu/go/internal/collector/repo/codeowners"
	"github.com/eshu-hq/eshu/go/internal/collector/repo/discovery"
	reposubmodule "github.com/eshu-hq/eshu/go/internal/collector/repo/submodule"
	"github.com/eshu-hq/eshu/go/internal/content"
	"github.com/eshu-hq/eshu/go/internal/content/shape"
	"github.com/eshu-hq/eshu/go/internal/parser"
)

// resolveNativeSnapshotFileSetForTargets builds the file set for a delta sync,
// which resolves explicit --file-targets instead of walking the tree.
//
// It applies the same generated-content filter the full discovery path applies,
// and for the same reason. Without it one webpack bundle was skipped when a
// full discovery found it and indexed when a delta sync touched it, so which
// entities reached the graph depended on which sync mode happened to run
// (#4782).
//
// A target that is itself a symlink must pass the same symlinkAdmission rule
// full discovery applies, built from the same repo-merged opts, so a link into
// .git, an ignored directory, an operator path glob, or another admission
// category is dropped in both modes (#8809). The admitted entry keeps the
// resolved target path this function has always recorded.
//
// stats receives the skip counts, including dropped links under
// symlinkTargetSkipReason. Callers decide whether those counts are new
// information: the production caller passes a throwaway value, because the full
// discovery it runs first has already counted the same files. See the comment
// at that call site.
func resolveNativeSnapshotFileSetForTargets(
	repoPath string,
	fileTargets []string,
	registry parser.Registry,
	opts discovery.Options,
	stats *discovery.DiscoveryStats,
) (discovery.RepoFileSet, error) {
	fileSet, _, err := resolveNativeSnapshotFileSetForTargetsWithGeneratedSkips(repoPath, fileTargets, registry, opts, stats, false)
	return fileSet, err
}

func resolveNativeSnapshotFileSetForTargetsWithGeneratedSkips(
	repoPath string,
	fileTargets []string,
	registry parser.Registry,
	opts discovery.Options,
	stats *discovery.DiscoveryStats,
	applyDiscoveryFilters bool,
) (discovery.RepoFileSet, []string, error) {
	if resolvedRoot, evalErr := filepath.EvalSymlinks(repoPath); evalErr == nil {
		repoPath = resolvedRoot
	}
	opts, err := discoveryOptionsWithRepoDiscoveryConfig(repoPath, opts)
	if err != nil {
		return discovery.RepoFileSet{}, nil, err
	}
	admission := newSymlinkAdmission(repoPath, registry, opts)
	rules := discovery.NewPathRules(opts)
	droppedLinks := 0
	files := make([]discovery.FileWithSize, 0, len(fileTargets))
	for _, target := range fileTargets {
		absoluteTarget, err := filepath.Abs(target)
		if err != nil {
			return discovery.RepoFileSet{}, nil, fmt.Errorf("resolve file target %q: %w", target, err)
		}
		if admitted, linkDropped := admitTargetSymlink(admission, absoluteTarget); !admitted {
			if linkDropped {
				droppedLinks++
			}
			continue
		}
		if applyDiscoveryFilters {
			linkPath := absoluteTarget
			if resolvedDir, evalErr := filepath.EvalSymlinks(filepath.Dir(absoluteTarget)); evalErr == nil {
				linkPath = filepath.Join(resolvedDir, filepath.Base(absoluteTarget))
			}
			if linkRel, relErr := filepath.Rel(repoPath, linkPath); relErr == nil && linkRel != "." && !strings.HasPrefix(linkRel, "..") {
				if rules.ExcludesFile(filepath.ToSlash(filepath.Clean(linkRel))) {
					continue
				}
			}
		}
		if resolvedTarget, resolveErr := filepath.EvalSymlinks(absoluteTarget); resolveErr == nil {
			absoluteTarget = resolvedTarget
		}
		relativePath, err := filepath.Rel(repoPath, absoluteTarget)
		if err != nil {
			return discovery.RepoFileSet{}, nil, fmt.Errorf("relativize file target %q: %w", absoluteTarget, err)
		}
		if relativePath == "." || strings.HasPrefix(relativePath, "..") {
			return discovery.RepoFileSet{}, nil, fmt.Errorf(
				"file target %q is outside repository root %q",
				absoluteTarget,
				repoPath,
			)
		}
		slashRel := filepath.ToSlash(filepath.Clean(relativePath))
		if applyDiscoveryFilters && rules.ExcludesFile(slashRel) {
			continue
		}
		if !isTerraformStateCandidateName(filepath.Base(absoluteTarget)) {
			if _, ok := registry.LookupByPath(absoluteTarget); !ok {
				_, isCodeownersCandidate := codeowners.IsCandidatePath(slashRel)
				if !docs.IsGitDocumentationPath(absoluteTarget) && !isCodeownersCandidate && !reposubmodule.IsGitmodulesPath(slashRel) {
					continue
				}
			}
		}
		// Carry the on-disk size so explicit --file-targets partitioning
		// weights each file by its real byte size, byte-identical to the old
		// os.Stat path (max(size, floor)). An unstattable target falls back to
		// the SizeUnavailable sentinel (default weight), matching the old
		// os.Stat-failure behavior.
		fileEntry := discovery.FileWithSize{Path: absoluteTarget, Size: discovery.SizeUnavailable}
		if info, statErr := os.Stat(absoluteTarget); statErr == nil {
			fileEntry.Size = info.Size()
		}
		files = append(files, fileEntry)
	}
	addDroppedSymlinks(stats, droppedLinks)
	if applyDiscoveryFilters && opts.HonorEshuIgnore {
		before := len(files)
		files, _ = discovery.FilterRepoFilesByEshuIgnore(repoPath, files)
		stats.FilesSkippedEshuIgnore += before - len(files)
	}
	files = sortUniqueFileWithSizeSlice(files)
	kept, generatedSkippedRelPaths := filterGeneratedNativeSnapshotFilesWithSkippedPaths(repoPath, files, stats)
	return discovery.RepoFileSet{
		RepoRoot: repoPath,
		Files:    kept,
	}, generatedSkippedRelPaths, nil
}

// admitTargetSymlink applies the full-discovery symlink rule to one file
// target. A target that is not a symlink, or cannot be read, passes so the
// existing target checks below decide it, and so does a target whose own path
// lies outside the root, which those checks reject as a caller error. Only the
// leaf is examined: the target's directory is resolved first, the same way full
// discovery walks under a resolved root. An in-root link whose target leaves
// the root is dropped and counted, as full discovery drops it, rather than
// failing the whole delta. A symlink whose own name is not admitted is dropped
// without counting, as full discovery's matcher drops it; one whose resolved
// target fails the rule is dropped and reported through linkDropped.
func admitTargetSymlink(admission symlinkAdmission, absoluteTarget string) (admitted bool, linkDropped bool) {
	linkPath := absoluteTarget
	if resolvedDir, err := filepath.EvalSymlinks(filepath.Dir(absoluteTarget)); err == nil {
		linkPath = filepath.Join(resolvedDir, filepath.Base(absoluteTarget))
	}
	if rel, err := filepath.Rel(admission.repoPath, linkPath); err != nil || strings.HasPrefix(filepath.ToSlash(rel), "../") {
		return true, false
	}
	info, err := os.Lstat(linkPath)
	if err != nil || info.Mode()&os.ModeSymlink == 0 {
		return true, false
	}
	linkCategory := admission.category(linkPath)
	if linkCategory == "" {
		return false, false
	}
	if admission.symlinkResolvesToAdmittedTarget(linkPath, linkCategory) {
		return true, false
	}
	return false, true
}

func entityBucketsFromParsed(payload map[string]any) map[string][]shape.Entity {
	buckets := make(map[string][]shape.Entity)
	fileArtifactType := snapshotPayloadString(payload, "artifact_type")
	fileTemplateDialect := snapshotPayloadString(payload, "template_dialect")
	fileIACRelevant := snapshotPayloadBoolPtr(payload, "iac_relevant")
	fileLanguage := snapshotPayloadString(payload, "lang", "language")
	for _, mapping := range snapshotEntityBuckets {
		items, _ := payload[mapping.bucket].([]map[string]any)
		if len(items) == 0 {
			continue
		}

		entities := make([]shape.Entity, 0, len(items))
		for _, item := range items {
			artifactType := snapshotPayloadString(item, "artifact_type")
			if artifactType == "" {
				artifactType = fileArtifactType
			}
			templateDialect := snapshotPayloadString(item, "template_dialect")
			if templateDialect == "" {
				templateDialect = fileTemplateDialect
			}
			iacRelevant := snapshotPayloadBoolPtr(item, "iac_relevant")
			if iacRelevant == nil {
				iacRelevant = fileIACRelevant
			}
			language := snapshotPayloadString(item, "lang", "language")
			if language == "" {
				language = fileLanguage
			}
			entities = append(entities, shape.Entity{
				Name:            snapshotPayloadString(item, "name"),
				LineNumber:      snapshotPayloadInt(item, "line_number"),
				EndLine:         snapshotPayloadInt(item, "end_line"),
				StartByte:       snapshotPayloadIntPtr(item, "start_byte"),
				EndByte:         snapshotPayloadIntPtr(item, "end_byte"),
				Language:        language,
				ArtifactType:    artifactType,
				TemplateDialect: templateDialect,
				IACRelevant:     iacRelevant,
				Source:          snapshotPayloadString(item, "source"),
				Metadata:        snapshotEntityMetadata(item),
			})
		}
		buckets[mapping.bucket] = entities
	}
	return buckets
}

// buildEntityUIDLookup builds a read-only map from (path, entity type, entity
// name, start line) → entity ID covering every entity in the slice. Value-flow
// builders that resolve parsed-file entities against the materialized entity
// set share this map so it is built once per snapshot instead of once per
// builder. The returned map must not be mutated by any consumer.
func buildEntityUIDLookup(entities []content.EntityRecord) map[string]string {
	lookup := make(map[string]string, len(entities))
	for _, entity := range entities {
		key := entityLookupKey(entity.Path, entity.EntityType, entity.EntityName, entity.StartLine)
		lookup[key] = entity.EntityID
	}
	return lookup
}

// annotateParsedFilesWithEntityIDs annotates each bucket item in parsedFiles
// with its corresponding entity ID by consulting the shared entityUIDLookup map.
// The map is read-only; the parsedFiles slice and its nested maps are mutated
// in-place.
func annotateParsedFilesWithEntityIDs(
	repoPath string,
	parsedFiles []map[string]any,
	entityUIDLookup map[string]string,
) {
	for _, parsedFile := range parsedFiles {
		absolutePath := snapshotPayloadString(parsedFile, "path")
		relativePath, err := filepath.Rel(repoPath, absolutePath)
		if err != nil {
			continue
		}
		relativePath = filepath.ToSlash(filepath.Clean(relativePath))

		for _, mapping := range snapshotEntityBuckets {
			// The new install bucket exists only on Dockerfiles. Avoid adding a
			// nil key to every other parser payload during UID annotation.
			if mapping.bucket == "dockerfile_installs" {
				if _, present := parsedFile[mapping.bucket]; !present {
					continue
				}
			}
			items, _ := parsedFile[mapping.bucket].([]map[string]any)
			for i := range items {
				name := snapshotPayloadString(items[i], "name")
				lineNumber := snapshotPayloadInt(items[i], "line_number")
				key := entityLookupKey(relativePath, mapping.label, name, lineNumber)
				if entityID, ok := entityUIDLookup[key]; ok {
					items[i]["uid"] = entityID
				}
			}
			parsedFile[mapping.bucket] = items
		}
	}
}

func materializationRecordsToMetas(records []content.Record) []model.ContentFileMeta {
	metas := make([]model.ContentFileMeta, 0, len(records))
	for _, record := range records {
		metas = append(metas, model.ContentFileMeta{
			RelativePath:    record.Path,
			Digest:          record.Digest,
			Language:        record.Metadata["language"],
			ArtifactType:    record.Metadata["artifact_type"],
			TemplateDialect: record.Metadata["template_dialect"],
			IACRelevant:     snapshotMetadataBoolPtr(record.Metadata, "iac_relevant"),
			CommitSHA:       record.Metadata["commit_sha"],
			InstallNames:    record.InstallNames,
		})
	}
	return metas
}

func materializationEntitiesToSnapshots(
	entities []content.EntityRecord,
	indexedAt time.Time,
) []model.ContentEntitySnapshot {
	snapshots := make([]model.ContentEntitySnapshot, 0, len(entities))
	for _, entity := range entities {
		snapshots = append(snapshots, model.ContentEntitySnapshot{
			EntityID:        entity.EntityID,
			RelativePath:    entity.Path,
			EntityType:      entity.EntityType,
			EntityName:      entity.EntityName,
			StartLine:       entity.StartLine,
			EndLine:         entity.EndLine,
			StartByte:       entity.StartByte,
			EndByte:         entity.EndByte,
			Language:        entity.Language,
			ArtifactType:    entity.ArtifactType,
			TemplateDialect: entity.TemplateDialect,
			IACRelevant:     entity.IACRelevant,
			SourceCache:     entity.SourceCache,
			Metadata:        cloneAnyMap(entity.Metadata),
			IndexedAt:       indexedAt,
		})
	}
	return snapshots
}

func gitCommitSHA(ctx context.Context, repoPath string) string {
	command := newGitCommand(ctx, "-C", repoPath, "rev-parse", "HEAD")
	output, err := command.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(output))
}

func gitCleanWorktreeCommitSHA(ctx context.Context, repoPath string) string {
	command := newGitCommand(
		ctx,
		"-C",
		repoPath,
		"status",
		"--porcelain=v2",
		"--branch",
		"--untracked-files=all",
		"--ignore-submodules=none",
		"--",
		".",
	)
	output, err := command.Output()
	if err != nil {
		return ""
	}
	commitSHA := ""
	for _, rawLine := range strings.Split(strings.TrimSpace(string(output)), "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		if !strings.HasPrefix(line, "# ") {
			return ""
		}
		const branchOIDPrefix = "# branch.oid "
		if !strings.HasPrefix(line, branchOIDPrefix) {
			continue
		}
		if commitSHA != "" {
			return ""
		}
		candidate := strings.TrimSpace(strings.TrimPrefix(line, branchOIDPrefix))
		if len(candidate) != 40 && len(candidate) != 64 {
			return ""
		}
		if _, err := hex.DecodeString(candidate); err != nil {
			return ""
		}
		commitSHA = candidate
	}
	return commitSHA
}

// gitCommitSHAFn is the seam the snapshot uses to resolve HEAD when a
// repository carries no sync-resolved SourceCommitSHA. It exists so tests can
// count how many `git rev-parse HEAD` subprocesses the snapshot path runs,
// which is the measured before/after for the #4880 SourceCommitSHA carry
// (1 invocation on the fallback path, 0 when the sync-resolved SHA is carried).
var gitCommitSHAFn = gitCommitSHA

// gitCleanWorktreeCommitSHAFn is the seam used before a managed filesystem
// copy may inherit its source checkout's HEAD. One porcelain-v2 read returns
// both the exact HEAD and dirtiness records, avoiding a status/rev-parse race.
var gitCleanWorktreeCommitSHAFn = gitCleanWorktreeCommitSHA

func digestForBody(body string) string {
	sum := sha1.Sum([]byte(body)) // #nosec G401 -- non-cryptographic content-addressing digest for snapshot deduplication, not a security primitive
	return hex.EncodeToString(sum[:])
}

func entityLookupKey(path, entityType, entityName string, lineNumber int) string {
	return strings.Join(
		[]string{
			filepath.ToSlash(strings.TrimSpace(path)),
			strings.TrimSpace(entityType),
			strings.TrimSpace(entityName),
			strconv.Itoa(lineNumber),
		},
		"|",
	)
}

func snapshotPayloadString(payload map[string]any, keys ...string) string {
	for _, key := range keys {
		value, ok := payload[key]
		if !ok {
			continue
		}
		text, ok := value.(string)
		if ok {
			return strings.TrimSpace(text)
		}
	}
	return ""
}

func snapshotPayloadInt(payload map[string]any, key string) int {
	value, ok := payload[key]
	if !ok {
		return 0
	}
	switch typed := value.(type) {
	case int:
		return typed
	case int32:
		return int(typed)
	case int64:
		return int(typed)
	case float64:
		return int(typed)
	default:
		return 0
	}
}

func snapshotPayloadIntPtr(payload map[string]any, key string) *int {
	value, ok := payload[key]
	if !ok || value == nil {
		return nil
	}
	parsed := snapshotPayloadInt(payload, key)
	return &parsed
}

func snapshotPayloadBoolPtr(payload map[string]any, key string) *bool {
	value, ok := payload[key]
	if !ok || value == nil {
		return nil
	}
	switch typed := value.(type) {
	case bool:
		return &typed
	case string:
		normalized := strings.TrimSpace(strings.ToLower(typed))
		if normalized == "true" {
			value := true
			return &value
		}
		if normalized == "false" {
			value := false
			return &value
		}
	}
	return nil
}

func snapshotMetadataBoolPtr(metadata map[string]string, key string) *bool {
	if metadata == nil {
		return nil
	}
	value, ok := metadata[key]
	if !ok {
		return nil
	}
	normalized := strings.TrimSpace(strings.ToLower(value))
	if normalized == "true" {
		parsed := true
		return &parsed
	}
	if normalized == "false" {
		parsed := false
		return &parsed
	}
	return nil
}
