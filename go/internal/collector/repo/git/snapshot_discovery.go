// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package git

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"go.opentelemetry.io/otel/metric"

	"github.com/eshu-hq/eshu/go/internal/collector/repo/discovery"
	"github.com/eshu-hq/eshu/go/internal/collector/repo/git/codeowners"
	"github.com/eshu-hq/eshu/go/internal/collector/repo/git/docs"
	"github.com/eshu-hq/eshu/go/internal/collector/repo/git/submodule"
	"github.com/eshu-hq/eshu/go/internal/parser"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	log "github.com/eshu-hq/eshu/go/pkg/log"
)

// defaultIgnoredDirs lists directories that are always pruned during discovery.
// This matches the Python-era default exclusion list plus additional coverage
// for every language the parser registry supports.
var defaultIgnoredDirs = []string{
	// VCS
	".git",
	".svn",
	".hg",
	// Eshu repo-local configuration is operator metadata, not source input.
	".eshu",
	// Infrastructure / IaC caches
	".terraform",
	".terragrunt-cache",
	".tox",
	".mypy_cache",
	".pytest_cache",
	".aws-sam",
	"cdk.out",
	".serverless",
	// JavaScript / TypeScript
	"node_modules",
	"bower_components",
	"jspm_packages",
	// Yarn Berry stores package-manager bundles and caches under .yarn.
	// These generated artifacts can dwarf real application source.
	".yarn",
	".next",
	".nuxt",
	// Python
	"site-packages",
	"dist-packages",
	"__pypackages__",
	"__pycache__",
	".venv",
	"venv",
	".eggs",
	// PHP
	"vendor",
	"wp-admin",
	"wp-includes",
	// Go
	// (vendor already listed under PHP)
	// Ruby
	"bundle",
	// Elixir
	"deps",
	"_build",
	// Swift ecosystem
	"Pods",
	".build",
	"Carthage",
	// Java / Kotlin / Scala / Groovy
	".gradle",
	".m2",
	".ivy2",
	// Rust
	// (target already listed below under build output)
	// Haskell
	".stack-work",
	".cabal-sandbox",
	"dist-newstyle",
	// Dart
	".dart_tool",
	".pub-cache",
	// Perl
	"blib",
	"local",
	// C / C#
	"obj",
	"bin",
	// Ansible
	".ansible",
	"ansible_collections",
	// Jenkins
	".jenkins",
	// Common build and distribution output
	"dist",
	"build",
	"target",
	"out",
	// Coverage and test output
	"coverage",
	".nyc_output",
	"htmlcov",
}

// defaultIgnoredExtensions lists file suffixes that are always skipped during
// discovery. These cover log/output artifacts, minified/bundled assets, and
// other non-source files that should never be parsed.
var defaultIgnoredExtensions = []string{
	// Logs and output
	".log",
	".out",
	// Minified and bundled assets
	".min.js",
	".min.mjs",
	".min.css",
	".bundle.js",
	".chunk.js",
	".min.map",
	// Source maps
	".map",
	// Yarn Berry Plug'n'Play loader files are generated dependency metadata.
	".pnp.cjs",
	".pnp.loader.mjs",
	// Compiled / binary artifacts commonly checked in
	".pyc",
	".pyo",
	".class",
	".dll",
	".so",
	".dylib",
	".exe",
	".o",
	".a",
	".wasm",
}

func (s NativeRepositorySnapshotter) discoveryOptions() discovery.Options {
	opts := defaultNativeDiscoveryOptions()
	opts.IgnoredDirs = append(opts.IgnoredDirs, s.DiscoveryOptions.IgnoredDirs...)
	opts.IgnoredExtensions = append(opts.IgnoredExtensions, s.DiscoveryOptions.IgnoredExtensions...)
	opts.IgnoreHidden = s.DiscoveryOptions.IgnoreHidden
	opts.PreservedHiddenPrefixes = append(opts.PreservedHiddenPrefixes, s.DiscoveryOptions.PreservedHiddenPrefixes...)
	opts.HonorGitignore = true
	opts.HonorEshuIgnore = true
	opts.IgnoredPathGlobs = append(opts.IgnoredPathGlobs, s.DiscoveryOptions.IgnoredPathGlobs...)
	opts.PreservedPathGlobs = append(opts.PreservedPathGlobs, s.DiscoveryOptions.PreservedPathGlobs...)
	return opts
}

func defaultNativeDiscoveryOptions() discovery.Options {
	return discovery.Options{
		IgnoredDirs:       defaultIgnoredDirs,
		IgnoredExtensions: defaultIgnoredExtensions,
		HonorGitignore:    true,
		HonorEshuIgnore:   true,
	}
}

func (s NativeRepositorySnapshotter) logDiscoveryStats(ctx context.Context, repoPath string, stats discovery.DiscoveryStats) {
	logger := s.Logger
	if logger == nil {
		logger = slog.Default()
	}

	attrs := []any{
		log.RepoPath(filepath.Base(repoPath)),
		slog.Int("dirs_skipped_total", stats.TotalDirsSkipped()),
		slog.Int("files_skipped_total", stats.TotalFilesSkipped()),
	}

	// Log per-directory-name breakdown for operator tuning visibility.
	for name, count := range stats.DirsSkippedByName {
		attrs = append(attrs, slog.Int("dirs_skipped."+name, count))
	}
	for ext, count := range stats.FilesSkippedByExtension {
		attrs = append(attrs, slog.Int("files_skipped.ext"+ext, count))
	}
	for reason, count := range stats.FilesSkippedByContent {
		attrs = append(attrs, slog.Int("files_skipped.content."+reason, count))
	}
	for reason, count := range stats.DirsSkippedByUser {
		attrs = append(attrs, slog.Int("dirs_skipped.user."+reason, count))
	}
	for reason, count := range stats.FilesSkippedByUser {
		attrs = append(attrs, slog.Int("files_skipped.user."+reason, count))
	}
	if stats.FilesSkippedHidden > 0 {
		attrs = append(attrs, slog.Int("files_skipped.hidden", stats.FilesSkippedHidden))
	}
	if stats.FilesSkippedGitignore > 0 {
		attrs = append(attrs, slog.Int("files_skipped.gitignore", stats.FilesSkippedGitignore))
	}
	if stats.FilesSkippedEshuIgnore > 0 {
		attrs = append(attrs, slog.Int("files_skipped.eshuignore", stats.FilesSkippedEshuIgnore))
	}
	if stats.TrackedFilesSkippedEshuIgnoreOverflow > 0 {
		attrs = append(attrs, slog.Int("files_skipped.tracked_eshuignore_overflow", stats.TrackedFilesSkippedEshuIgnoreOverflow))
	}

	logger.InfoContext(ctx, "discovery stats", attrs...)

	// Each tracked-but-eshuignored file (issue #5591) gets its own log line
	// rather than folding an unbounded path list into the aggregate stats
	// line above: .eshuignore remains a deliberate operator opt-out that can
	// skip a file git tracks, and that skip must stay individually visible.
	for _, relativePath := range stats.TrackedFilesSkippedEshuIgnore {
		logTrackedFileSkippedByEshuIgnore(ctx, logger, "git_native_discovery", repoPath, relativePath)
	}
}

// logTrackedFileSkippedByEshuIgnore logs, at INFO level, a single git-tracked
// file that repo-local .eshuignore rules skipped (issue #5591). Unlike
// .gitignore, which #5591 makes defer to git's own tracked set, .eshuignore
// remains a deliberate operator opt-out that can still skip a tracked file —
// but that skip must stay individually visible rather than disappearing into
// an aggregate count, so operators can distinguish an intentional exclusion
// from a silently dropped fact source. Shared between the native-discovery
// path (logDiscoveryStats above) and the filesystem managed-copy path
// (copyRepositoryTree in git_selection_filesystem.go).
func logTrackedFileSkippedByEshuIgnore(
	ctx context.Context,
	logger *slog.Logger,
	source string,
	repoPath string,
	relativePath string,
) {
	if logger == nil {
		logger = slog.Default()
	}
	logger.InfoContext(
		ctx, "tracked file skipped by eshuignore",
		slog.String("source", source),
		log.RepoPath(filepath.Base(repoPath)),
		slog.String("relative_path", relativePath),
	)
}

func (s NativeRepositorySnapshotter) recordDiscoveryMetrics(ctx context.Context, stats discovery.DiscoveryStats) {
	if s.Instruments == nil {
		return
	}

	for name, count := range stats.DirsSkippedByName {
		s.Instruments.DiscoveryDirsSkipped.Add(
			ctx, int64(count),
			metric.WithAttributes(telemetry.AttrSkipReason(name)),
		)
	}
	for ext, count := range stats.FilesSkippedByExtension {
		s.Instruments.DiscoveryFilesSkipped.Add(
			ctx, int64(count),
			metric.WithAttributes(telemetry.AttrSkipReason("ext:"+ext)),
		)
	}
	for reason, count := range stats.FilesSkippedByContent {
		s.Instruments.DiscoveryFilesSkipped.Add(
			ctx, int64(count),
			metric.WithAttributes(telemetry.AttrSkipReason("content:"+reason)),
		)
	}
	for reason, count := range stats.DirsSkippedByUser {
		s.Instruments.DiscoveryDirsSkipped.Add(
			ctx, int64(count),
			metric.WithAttributes(telemetry.AttrSkipReason("user:"+reason)),
		)
	}
	for reason, count := range stats.FilesSkippedByUser {
		s.Instruments.DiscoveryFilesSkipped.Add(
			ctx, int64(count),
			metric.WithAttributes(telemetry.AttrSkipReason("user:"+reason)),
		)
	}
	if stats.FilesSkippedHidden > 0 {
		s.Instruments.DiscoveryFilesSkipped.Add(
			ctx, int64(stats.FilesSkippedHidden),
			metric.WithAttributes(telemetry.AttrSkipReason("hidden")),
		)
	}
	if stats.FilesSkippedGitignore > 0 {
		s.Instruments.DiscoveryFilesSkipped.Add(
			ctx, int64(stats.FilesSkippedGitignore),
			metric.WithAttributes(telemetry.AttrSkipReason("gitignore")),
		)
	}
	if stats.FilesSkippedEshuIgnore > 0 {
		s.Instruments.DiscoveryFilesSkipped.Add(
			ctx, int64(stats.FilesSkippedEshuIgnore),
			metric.WithAttributes(telemetry.AttrSkipReason("eshuignore")),
		)
	}
}

func (s NativeRepositorySnapshotter) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

// symlinkTargetSkipReason is the content skip reason for a symlink whose
// resolved target failed admission (#8809). It surfaces as skip_reason
// "content:symlink_target" and log key files_skipped.content.symlink_target.
const symlinkTargetSkipReason = "symlink_target"

// resolveNativeSnapshotFileSetFn is the seam SnapshotRepository uses for full
// repository discovery so tests can deterministically assert zero full walks on
// warm fenced delta fast paths.
var resolveNativeSnapshotFileSetFn = resolveNativeSnapshotFileSetWithMeta

func resolveNativeSnapshotFileSet(
	repoPath string,
	registry parser.Registry,
	opts discovery.Options,
) (discovery.RepoFileSet, discovery.DiscoveryStats, error) {
	fileSet, stats, _, err := resolveNativeSnapshotFileSetWithMeta(repoPath, registry, opts)
	return fileSet, stats, err
}

func resolveNativeSnapshotFileSetWithMeta(
	repoPath string,
	registry parser.Registry,
	opts discovery.Options,
) (discovery.RepoFileSet, discovery.DiscoveryStats, bool, error) {
	// Resolve the root once so every later use agrees with the symlink target
	// containment check, which measures resolved targets against the resolved
	// root. A caller that hands in a symlinked root would otherwise relativize
	// CODEOWNERS and .gitmodules targets against the wrong prefix (#8809).
	if resolvedRoot, evalErr := filepath.EvalSymlinks(repoPath); evalErr == nil {
		repoPath = resolvedRoot
	}
	opts, err := discoveryOptionsWithRepoDiscoveryConfig(repoPath, opts)
	if err != nil {
		return discovery.RepoFileSet{}, discovery.DiscoveryStats{}, false, err
	}
	admission := newSymlinkAdmission(repoPath, registry, opts)
	// The walk calls the matcher once per file from one goroutine, so plain
	// counters are safe. Dropped links join the content skip stats after the walk.
	droppedLinks := 0
	hasSymlinks := false
	stats, fileSets, err := discovery.ResolveRepositoryFileSetsWithStats(
		repoPath,
		func(path string) bool {
			linkCategory := admission.category(path)
			if linkCategory == "" {
				return false
			}
			admitted, isSymlink, linkDropped := admission.classifySymlinkTarget(path, linkCategory)
			if linkDropped {
				droppedLinks++
			}
			if admitted && isSymlink {
				hasSymlinks = true
			}
			return admitted
		},
		opts,
	)
	addDroppedSymlinks(&stats, droppedLinks)
	if err != nil {
		return discovery.RepoFileSet{}, stats, hasSymlinks, fmt.Errorf("resolve repository file sets: %w", err)
	}
	for _, fileSet := range fileSets {
		if fileSet.RepoRoot == repoPath {
			fileSet.Files = filterGeneratedNativeSnapshotFiles(fileSet.Files, &stats)
			return fileSet, stats, hasSymlinks, nil
		}
	}
	return discovery.RepoFileSet{RepoRoot: repoPath}, stats, hasSymlinks, nil
}

// addDroppedSymlinks records n links the target check dropped under the
// content skip reason symlinkTargetSkipReason.
func addDroppedSymlinks(stats *discovery.DiscoveryStats, n int) {
	if n == 0 {
		return
	}
	if stats.FilesSkippedByContent == nil {
		stats.FilesSkippedByContent = make(map[string]int)
	}
	stats.FilesSkippedByContent[symlinkTargetSkipReason] += n
}

// symlinkAdmission is the one symlink rule both sync modes apply: full
// discovery calls it from the walk matcher and the --file-targets path calls it
// for each target, so a link cannot be dropped by one mode and indexed by the
// other (#8809). repoPath must already be resolved with filepath.EvalSymlinks;
// both callers resolve it once at the top, and the containment check compares
// resolved targets against it without resolving it again.
type symlinkAdmission struct {
	repoPath string
	registry parser.Registry
	rules    discovery.PathRules
}

func newSymlinkAdmission(resolvedRepoPath string, registry parser.Registry, opts discovery.Options) symlinkAdmission {
	return symlinkAdmission{repoPath: resolvedRepoPath, registry: registry, rules: discovery.NewPathRules(opts)}
}

// category names the admission category of path's own name: the parser
// definition for registry names, or terraform state, documentation,
// .gitmodules, or CODEOWNERS. An empty result means the name is not admitted.
func (a symlinkAdmission) category(path string) string {
	if isTerraformStateCandidateName(filepath.Base(path)) {
		return "terraform_state"
	}
	if definition, ok := a.registry.LookupByPath(path); ok {
		return "registry:" + definition.ParserKey
	}
	if docs.IsGitDocumentationPath(path) {
		return "documentation"
	}
	if submodule.IsGitmodulesCandidatePath(a.repoPath, path) {
		return "gitmodules"
	}
	if codeowners.IsCodeownersCandidatePath(a.repoPath, path) {
		return "codeowners"
	}
	return ""
}

// symlinkTargetAdmitted keeps a symlink from smuggling a file its name would
// never earn. Discovery tests only the link name and the content read follows
// the link, so `.nvmrc -> .env`, `.nvmrc -> .git/config`, or
// `.nvmrc -> terraform.tfstate` would store text the content store cannot
// redact. A regular file passes unchanged. A symlink passes only when its
// target is a file full discovery would admit by location and by name: a
// regular file inside repoPath that discovery.PathRules does not exclude (no
// ignored or hidden directory, no ignored extension or hidden name, no ignored
// path glob), in the same admission category as the link. Dangling links, link
// cycles, directory links, and links that leave the repository fail closed.
// Repo-local .gitignore and .eshuignore rules are not re-applied to the
// target: an operator-excluded path can still surface through an in-root link
// whose name is admitted.
//
// The second result is true only when path is a symlink that was rejected, so
// the caller can count dropped links without counting a vanished file.
func (a symlinkAdmission) symlinkTargetAdmitted(path string, linkCategory string) (admitted bool, linkDropped bool) {
	admitted, _, linkDropped = a.classifySymlinkTarget(path, linkCategory)
	return admitted, linkDropped
}

func (a symlinkAdmission) classifySymlinkTarget(path string, linkCategory string) (admitted bool, isSymlink bool, linkDropped bool) {
	info, err := os.Lstat(path)
	if err != nil {
		return false, false, false
	}
	if info.Mode()&os.ModeSymlink == 0 {
		return true, false, false
	}
	if a.symlinkResolvesToAdmittedTarget(path, linkCategory) {
		return true, true, false
	}
	return false, true, true
}

// symlinkResolvesToAdmittedTarget reports whether the symlink at path resolves
// to a regular file inside repoPath that the location rules admit, in the same
// admission category as the link.
func (a symlinkAdmission) symlinkResolvesToAdmittedTarget(path string, linkCategory string) bool {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(a.repoPath, resolved)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(filepath.ToSlash(rel), "../") {
		return false
	}
	if a.rules.ExcludesFile(filepath.ToSlash(rel)) {
		return false
	}
	target, err := os.Stat(resolved)
	if err != nil || !target.Mode().IsRegular() {
		return false
	}
	return a.category(resolved) == linkCategory
}
