// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package gitsatellite

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"go.opentelemetry.io/otel/propagation"

	sdkcollector "github.com/eshu-hq/eshu-sdk/collector"
)

func buildSDKRequest(ctx context.Context, req CollectRequest, contract sdkcollector.Contract, now time.Time) (sdkcollector.Request, error) {
	if strings.TrimSpace(req.Scope.ScopeID) == "" {
		return sdkcollector.Request{}, fmt.Errorf("gitsatellite: scope_id is required")
	}
	if strings.TrimSpace(req.Generation.GenerationID) == "" {
		return sdkcollector.Request{}, fmt.Errorf("gitsatellite: generation_id is required")
	}
	if strings.TrimSpace(req.RepoPath) == "" && strings.TrimSpace(req.RemoteURL) == "" && strings.TrimSpace(req.FilesystemRoot) == "" {
		return sdkcollector.Request{}, fmt.Errorf("gitsatellite: one of repo_path, remote_url, or filesystem_root is required")
	}

	instanceID := strings.TrimSpace(req.InstanceID)
	if instanceID == "" {
		instanceID = "collector-git"
	}
	collectorKind := strings.TrimSpace(string(req.Scope.CollectorKind))
	if collectorKind == "" {
		collectorKind = "git"
	}
	sourceSystem := strings.TrimSpace(req.Scope.SourceSystem)
	if sourceSystem == "" {
		sourceSystem = "git"
	}
	scopeKind := strings.TrimSpace(string(req.Scope.ScopeKind))
	if scopeKind == "" {
		scopeKind = "repository"
	}
	sourceRunID := strings.TrimSpace(req.SourceRunID)
	if sourceRunID == "" {
		sourceRunID = req.Generation.GenerationID
	}
	deadline := req.Deadline
	if deadline.IsZero() {
		if ctxDeadline, ok := ctx.Deadline(); ok {
			deadline = ctxDeadline.UTC()
		} else {
			deadline = now.UTC().Add(30 * time.Minute)
		}
	}
	fencingToken := "0"
	if req.FencingToken > 0 {
		fencingToken = strconv.FormatInt(req.FencingToken, 10)
	}

	claim := sdkcollector.Claim{
		ComponentID:   ComponentID,
		InstanceID:    instanceID,
		CollectorKind: collectorKind,
		SourceSystem:  sourceSystem,
		Scope: sdkcollector.Scope{
			ID:   req.Scope.ScopeID,
			Kind: scopeKind,
		},
		SourceRunID:  sourceRunID,
		GenerationID: req.Generation.GenerationID,
		WorkItemID:   req.Generation.GenerationID,
		FencingToken: fencingToken,
		Attempt:      1,
		Deadline:     deadline.UTC(),
		ConfigHandle: "gitsatellite:stdin",
	}

	sdkReq := sdkcollector.Request{
		ProtocolVersion: sdkcollector.ProtocolVersionV1Alpha4,
		Claim:           claim,
		Contract:        contract,
		Config:          buildRequestConfig(ctx, req),
	}
	if err := sdkReq.Validate(); err != nil {
		return sdkcollector.Request{}, fmt.Errorf("gitsatellite: validate sdk request: %w", err)
	}
	return sdkReq, nil
}

func buildRequestConfig(ctx context.Context, req CollectRequest) map[string]any {
	cfg := make(map[string]any, 24)
	setNonEmptyString(cfg, "repo_path", req.RepoPath)
	setNonEmptyString(cfg, "git_tree_path", req.GitTreePath)
	setNonEmptyString(cfg, "remote_url", req.RemoteURL)
	setNonEmptyString(cfg, "repos_dir", req.ReposDir)
	setNonEmptyString(cfg, "filesystem_root", req.FilesystemRoot)
	setNonEmptyString(cfg, "managed_copy_dir", req.ManagedCopyDir)
	if req.CloneDepth > 0 {
		cfg["clone_depth"] = req.CloneDepth
	}
	setNonEmptyString(cfg, "ref", req.Ref)
	setNonEmptyString(cfg, "display_name", req.DisplayName)
	setNonEmptyString(cfg, "language", req.Language)
	if req.IsDependency {
		cfg["is_dependency"] = true
	}
	setNonEmptyString(cfg, "dependency_name", req.DependencyName)
	setNonEmptyString(cfg, "dependency_language", req.DependencyLanguage)
	setNonEmptyString(cfg, "gitlab_host", req.GitlabHost)
	if len(req.FileTargets) > 0 {
		cfg["file_targets"] = append([]string(nil), req.FileTargets...)
	}
	if len(req.DeletedRelativePaths) > 0 {
		cfg["deleted_relative_paths"] = append([]string(nil), req.DeletedRelativePaths...)
	}
	setNonEmptyString(cfg, "delta_baseline_commit_sha", req.DeltaBaselineCommitSHA)
	setNonEmptyString(cfg, "delta_union_base_commit_sha", req.DeltaUnionBaseCommitSHA)
	if req.DeltaIncremental {
		cfg["delta_incremental"] = true
	}
	if req.Reconcile {
		cfg["reconcile"] = true
	}
	setNonEmptyString(cfg, "reconcile_reason", req.ReconcileReason)
	if req.DefaultBranchChanged {
		cfg["default_branch_changed"] = true
	}
	setNonEmptyString(cfg, "source_commit_sha", req.SourceCommitSHA)
	if req.MaxSkips > 0 {
		cfg["max_skips"] = req.MaxSkips
	}
	if req.StampWithoutParse {
		cfg["stamp_without_parse"] = true
	}
	if req.StampProven {
		cfg["stamp_proven"] = true
	}
	if req.ActiveGeneration.Present || strings.TrimSpace(req.ActiveGeneration.GenerationID) != "" {
		cfg["active_generation"] = map[string]any{
			"present":       req.ActiveGeneration.Present || strings.TrimSpace(req.ActiveGeneration.GenerationID) != "",
			"generation_id": strings.TrimSpace(req.ActiveGeneration.GenerationID),
			"commit_sha":    strings.TrimSpace(req.ActiveGeneration.CommitSHA),
			"identity":      strings.TrimSpace(req.ActiveGeneration.Identity),
			"is_delta":      req.ActiveGeneration.IsDelta,
			"skips":         req.ActiveGeneration.Skips,
		}
	}
	if req.EmitDataflow {
		cfg["emit_dataflow"] = true
	}
	if req.ParseWorkers > 0 {
		cfg["parse_workers"] = req.ParseWorkers
	}
	if req.SCIPEnabled {
		cfg["scip_enabled"] = true
	}
	if len(req.SCIPLanguages) > 0 {
		cfg["scip_languages"] = append([]string(nil), req.SCIPLanguages...)
	}
	if len(req.SCIPArtifactPaths) > 0 {
		cfg["scip_artifact_paths"] = append([]string(nil), req.SCIPArtifactPaths...)
	}
	if req.GoTypesEnabled != nil {
		cfg["go_types_enabled"] = *req.GoTypesEnabled
	}
	if len(req.IgnoredPathGlobs) > 0 {
		cfg["ignored_path_globs"] = append([]string(nil), req.IgnoredPathGlobs...)
	}
	if len(req.PreservedPathGlobs) > 0 {
		cfg["preserved_path_globs"] = append([]string(nil), req.PreservedPathGlobs...)
	}

	// Credentials travel strictly over stdin Request.Config and never enter
	// argv, process env, or structured logs.
	if !req.Credentials.Empty() {
		creds := make(map[string]any, 4)
		setNonEmptyString(creds, "username", req.Credentials.Username)
		setNonEmptyString(creds, "token", req.Credentials.Token)
		setNonEmptyString(creds, "ssh_private_key", req.Credentials.SSHPrivateKey)
		setNonEmptyString(creds, "ssh_known_hosts", req.Credentials.SSHKnownHosts)
		cfg["credentials"] = creds
	}

	// Propagate W3C trace context into the satellite subprocess via stdin config.
	if ctx != nil {
		carrier := propagation.MapCarrier{}
		propagation.TraceContext{}.Inject(ctx, carrier)
		setNonEmptyString(cfg, "traceparent", carrier.Get("traceparent"))
		setNonEmptyString(cfg, "tracestate", carrier.Get("tracestate"))
	}

	return cfg
}

func setNonEmptyString(dst map[string]any, key, value string) {
	if trimmed := strings.TrimSpace(value); trimmed != "" {
		dst[key] = trimmed
	}
}
