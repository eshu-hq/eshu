// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package image

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/collector/repo/discovery"
	"github.com/eshu-hq/eshu/go/internal/collector/repo/git/model"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/parser/shared"
	workflowimage "github.com/eshu-hq/eshu/go/internal/workflowimage"
)

// CurrentWorkflowImageFileMetas returns body-free metadata for current workflow
// files outside the ordinary delta targets. The full discovered set is already
// path-sorted, so the returned metadata keeps deterministic order.
func CurrentWorkflowImageFileMetas(
	repoPath string,
	narrowed []discovery.FileWithSize,
	full []discovery.FileWithSize,
) []model.ContentFileMeta {
	metas, _ := CurrentWorkflowImageFileMetasWithReadFailures(repoPath, narrowed, full)
	return metas
}

// CurrentWorkflowImageFileMetasWithReadFailures is
// CurrentWorkflowImageFileMetas that also returns how many workflow files it
// skipped because their digest could not be read (#7978 review F7-1).
//
// A workflow file whose discovered size is over shared.SourceReadCap is left
// out without counting a read failure (#8986): a full snapshot never parses it,
// so a delta must not carry it either, and counting it would degrade every
// delta of a repository that holds one. The digest read is capped too, so a
// file that grew past the cap after discovery counts as a read failure without
// being read whole.
func CurrentWorkflowImageFileMetasWithReadFailures(
	repoPath string,
	narrowed []discovery.FileWithSize,
	full []discovery.FileWithSize,
) ([]model.ContentFileMeta, int) {
	readFailures := 0
	narrowedPaths := make(map[string]struct{}, len(narrowed))
	for _, file := range narrowed {
		narrowedPaths[filepath.Clean(file.Path)] = struct{}{}
	}
	metas := make([]model.ContentFileMeta, 0)
	for _, file := range full {
		relativePath, err := filepath.Rel(repoPath, file.Path)
		if err != nil || !isGitHubActionsWorkflowPath(relativePath) {
			continue
		}
		if _, targeted := narrowedPaths[filepath.Clean(file.Path)]; targeted {
			continue
		}
		if file.Size > shared.SourceReadCap() {
			continue
		}
		digest, ok := workflowImageDigestForFile(file.Path)
		if !ok {
			readFailures++
			continue
		}
		metas = append(metas, model.ContentFileMeta{
			RelativePath: filepath.ToSlash(filepath.Clean(relativePath)),
			Digest:       digest,
			Language:     "yaml",
			ArtifactType: "github_actions_workflow",
		})
	}
	return metas, readFailures
}

// CurrentWorkflowImageFileMetasFromDirWithReadFailures scans only
// <repoPath>/.github/workflows for current workflow files outside narrowed,
// applying PathRules.ExcludesFile, symlink admission, .gitignore (with
// GitTrackedResolver), .eshuignore, deterministic path sorting, and
// shared.SourceReadCap filtering without walking the full repository.
func CurrentWorkflowImageFileMetasFromDirWithReadFailures(
	repoPath string,
	narrowed []discovery.FileWithSize,
	opts discovery.Options,
	admitPath func(absPath string) bool,
) ([]model.ContentFileMeta, int) {
	githubDir := filepath.Join(repoPath, ".github")
	if info, err := os.Lstat(githubDir); err != nil || !info.IsDir() {
		return nil, 0
	}
	workflowsDir := filepath.Join(githubDir, "workflows")
	if info, err := os.Lstat(workflowsDir); err != nil || !info.IsDir() {
		return nil, 0
	}
	entries, err := os.ReadDir(workflowsDir)
	if err != nil {
		return nil, 0
	}

	rules := discovery.NewPathRules(opts)
	candidates := make([]discovery.FileWithSize, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		rel := ".github/workflows/" + entry.Name()
		if !isGitHubActionsWorkflowPath(rel) || rules.ExcludesFile(rel) {
			continue
		}
		absPath := filepath.Join(workflowsDir, entry.Name())
		info, statErr := os.Lstat(absPath)
		if statErr != nil {
			continue
		}
		if info.Mode()&os.ModeSymlink != 0 {
			if admitPath != nil && !admitPath(absPath) {
				continue
			}
			resolved, evalErr := filepath.EvalSymlinks(absPath)
			if evalErr != nil {
				continue
			}
			relResolved, relErr := filepath.Rel(repoPath, resolved)
			if relErr != nil || relResolved == "." || relResolved == ".." || strings.HasPrefix(filepath.ToSlash(relResolved), "../") {
				continue
			}
			size := discovery.SizeUnavailable
			if targetInfo, targetErr := os.Stat(absPath); targetErr == nil {
				if !targetInfo.Mode().IsRegular() {
					continue
				}
				size = targetInfo.Size()
			}
			candidates = append(candidates, discovery.FileWithSize{Path: absPath, Size: size})
			continue
		}
		if !info.Mode().IsRegular() {
			continue
		}
		if admitPath != nil && !admitPath(absPath) {
			continue
		}
		candidates = append(candidates, discovery.FileWithSize{Path: absPath, Size: info.Size()})
	}

	slices.SortFunc(candidates, func(a, b discovery.FileWithSize) int {
		return strings.Compare(a.Path, b.Path)
	})
	if opts.HonorGitignore {
		candidates = discovery.FilterRepoFilesByGitignore(repoPath, candidates, opts.GitTrackedResolver)
	}
	if opts.HonorEshuIgnore {
		candidates, _ = discovery.FilterRepoFilesByEshuIgnore(repoPath, candidates)
	}
	return CurrentWorkflowImageFileMetasWithReadFailures(repoPath, narrowed, candidates)
}

func workflowImageDigestForFile(filePath string) (string, bool) {
	body, err := shared.ReadFileCapped(filePath) // #nosec G304 -- reads an admitted workflow path from repository discovery; capped at shared.SourceReadCap (#8986)
	if err != nil {
		return "", false
	}
	digest := sha256.Sum256(body)
	return "sha256:" + hex.EncodeToString(digest[:]), true
}

func EmitWorkflowImageEvidenceFactsForContentFile(
	w model.FactStreamWriter,
	repoID string,
	scopeID string,
	generationID string,
	observedAt time.Time,
	relativePath string,
	commitSHA string,
	body string,
) {
	if !isGitHubActionsWorkflowPath(relativePath) {
		return
	}
	for _, evidence := range workflowimage.ExtractGitHubActions(relativePath, body) {
		w.Send(workflowImageEvidenceFactEnvelope(repoID, scopeID, generationID, observedAt, commitSHA, evidence))
	}
	for _, target := range workflowimage.ExtractGitHubActionsDeployTargets(relativePath, body) {
		w.Send(workflowDeployTargetFactEnvelope(repoID, scopeID, generationID, observedAt, commitSHA, target))
	}
}

// workflowDeployTargetFactEnvelope emits one deploy-target row on the
// ci.workflow_image_evidence kind. The evidence_class values
// (workflow_deploy_target / workflow_deploy_target_unresolved) are disjoint
// from the image classes, so image-identity consumers that join only
// evidence_class = "workflow_image_ref" never read these rows. The deploy_target_*
// and line_number keys are additive optional payload fields (the payload schema
// allows additional properties); the cloud resource ownership reducer reads
// them through storage/postgres/cloud/ownership.
func workflowDeployTargetFactEnvelope(
	repoID string,
	scopeID string,
	generationID string,
	observedAt time.Time,
	commitSHA string,
	target workflowimage.DeployTarget,
) facts.Envelope {
	payload := map[string]any{
		"repository_id":      repoID,
		"workflow_path":      target.WorkflowPath,
		"command_kind":       target.CommandKind,
		"evidence_class":     target.EvidenceClass,
		"source_category":    "static_workflow",
		"deploy_target_kind": target.TargetKind,
	}
	optional := map[string]string{
		"commit_sha":               commitSHA,
		"job_name":                 target.JobName,
		"step_name":                target.StepName,
		"deploy_target_name":       target.TargetName,
		"deploy_target_account_id": target.TargetAccountID,
		"deploy_target_region":     target.TargetRegion,
		"reason":                   target.Reason,
	}
	for key, value := range optional {
		if value != "" {
			payload[key] = value
		}
	}
	if target.Line > 0 {
		payload["line_number"] = target.Line
	}
	stableKey := facts.StableID(facts.CICDWorkflowImageEvidenceFactKind, map[string]any{
		"repository_id":            repoID,
		"workflow_path":            target.WorkflowPath,
		"job_name":                 target.JobName,
		"step_name":                target.StepName,
		"line_number":              target.Line,
		"command_kind":             target.CommandKind,
		"deploy_target_kind":       target.TargetKind,
		"deploy_target_name":       target.TargetName,
		"deploy_target_account_id": target.TargetAccountID,
		"deploy_target_region":     target.TargetRegion,
		"evidence_class":           target.EvidenceClass,
		"reason":                   target.Reason,
	})
	envelope := model.FactEnvelope(
		facts.CICDWorkflowImageEvidenceFactKind,
		scopeID,
		generationID,
		observedAt,
		stableKey,
		payload,
		target.WorkflowPath,
	)
	envelope.SchemaVersion = facts.CICDSchemaVersion
	return envelope
}

func workflowImageEvidenceFactEnvelope(
	repoID string,
	scopeID string,
	generationID string,
	observedAt time.Time,
	commitSHA string,
	evidence workflowimage.Evidence,
) facts.Envelope {
	payload := map[string]any{
		"repository_id":   repoID,
		"workflow_path":   evidence.WorkflowPath,
		"command_kind":    evidence.CommandKind,
		"evidence_class":  evidence.EvidenceClass,
		"source_category": "static_workflow",
	}
	if commitSHA != "" {
		payload["commit_sha"] = commitSHA
	}
	if evidence.JobName != "" {
		payload["job_name"] = evidence.JobName
	}
	if evidence.StepName != "" {
		payload["step_name"] = evidence.StepName
	}
	if evidence.ImageRef != "" {
		payload["image_ref"] = evidence.ImageRef
	}
	if len(evidence.ImageRefs) > 0 {
		payload["image_refs"] = append([]string(nil), evidence.ImageRefs...)
	}
	if evidence.Reason != "" {
		payload["reason"] = evidence.Reason
	}
	stableKey := facts.StableID(facts.CICDWorkflowImageEvidenceFactKind, map[string]any{
		"repository_id":  repoID,
		"workflow_path":  evidence.WorkflowPath,
		"job_name":       evidence.JobName,
		"step_name":      evidence.StepName,
		"command_kind":   evidence.CommandKind,
		"image_ref":      evidence.ImageRef,
		"image_refs":     evidence.ImageRefs,
		"evidence_class": evidence.EvidenceClass,
		"reason":         evidence.Reason,
	})
	envelope := model.FactEnvelope(
		facts.CICDWorkflowImageEvidenceFactKind,
		scopeID,
		generationID,
		observedAt,
		stableKey,
		payload,
		evidence.WorkflowPath,
	)
	envelope.SchemaVersion = facts.CICDSchemaVersion
	return envelope
}

func isGitHubActionsWorkflowPath(relativePath string) bool {
	lower := strings.ToLower(filepath.ToSlash(relativePath))
	return (path.Ext(lower) == ".yml" || path.Ext(lower) == ".yaml") &&
		path.Dir(lower) == ".github/workflows"
}
