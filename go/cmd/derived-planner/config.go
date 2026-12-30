// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/runtime/schedule"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/retention/generation"
	derivedscanner "github.com/eshu-hq/eshu/go/internal/workflow/planner/scannerimage"
)

const (
	envClaimPlaneURL                    = "ESHU_WORKFLOW_CLAIM_PLANE_URL"
	envReconcileInterval                = "ESHU_WORKFLOW_COORDINATOR_RECONCILE_INTERVAL"
	envGenerationRetentionMaxSuperseded = "ESHU_GENERATION_RETENTION_MAX_SUPERSEDED_AGE"
	envTenantBoundaryJSON               = "ESHU_WORKFLOW_COORDINATOR_TENANT_BOUNDARY_JSON"
	defaultClaimPlaneHTTP               = 10 * time.Second
)

// unsupportedHostedEgressEnvVars lists hosted egress policy environment
// variables that eshu-derived-planner always rejects at startup.
var unsupportedHostedEgressEnvVars = []string{
	"ESHU_HOSTED_COLLECTOR_EGRESS_POLICY_JSON",
	"ESHU_HOSTED_EXTENSION_EGRESS_POLICY_JSON",
}

type plannerFlags struct {
	EnableSecurityAlertOrg         bool
	ScannerImageDiscoveryMode      string
	ScannerImageDiscoveryRevision  int64
	ScannerImageLocalScopes        string
	ScannerImageRolePolicyRevision int64
	ScannerImageDatabaseIdentity   string
}

type plannerConfig struct {
	ClaimPlaneURL                 string
	ReconcileInterval             time.Duration
	GenerationRetentionSoftCutoff time.Duration
	EnableSecurityAlertOrg        bool
	ScannerImageDiscovery         derivedscanner.Policy
}

func loadPlannerConfig(getenv func(string) string) (plannerConfig, error) {
	return loadPlannerConfigWithFlags(plannerFlags{}, getenv)
}

func loadPlannerConfigWithFlags(flags plannerFlags, getenv func(string) string) (plannerConfig, error) {
	if getenv == nil {
		return plannerConfig{}, fmt.Errorf("derived planner getenv is required")
	}
	for _, envVar := range unsupportedHostedEgressEnvVars {
		if strings.TrimSpace(getenv(envVar)) != "" {
			return plannerConfig{}, fmt.Errorf("%s is set, but eshu-derived-planner does not support hosted egress policy enforcement", envVar)
		}
	}
	scannerPolicy, err := parseScannerImageDiscoveryPolicy(flags, getenv)
	if err != nil {
		return plannerConfig{}, err
	}
	rawURL := strings.TrimSpace(getenv(envClaimPlaneURL))
	if rawURL == "" {
		return plannerConfig{}, fmt.Errorf("%s is required", envClaimPlaneURL)
	}
	parsedURL, err := parseClaimPlaneURL(rawURL)
	if err != nil {
		return plannerConfig{}, err
	}
	interval, err := parseReconcileInterval(getenv)
	if err != nil {
		return plannerConfig{}, err
	}
	retentionCutoff, err := parseGenerationRetentionSoftCutoff(getenv)
	if err != nil {
		return plannerConfig{}, err
	}
	return plannerConfig{
		ClaimPlaneURL:                 parsedURL.String(),
		ReconcileInterval:             interval,
		GenerationRetentionSoftCutoff: retentionCutoff,
		EnableSecurityAlertOrg:        flags.EnableSecurityAlertOrg,
		ScannerImageDiscovery:         scannerPolicy,
	}, nil
}

func parseScannerImageDiscoveryPolicy(flags plannerFlags, getenv func(string) string) (derivedscanner.Policy, error) {
	mode := derivedscanner.DiscoveryMode(strings.ToLower(strings.TrimSpace(flags.ScannerImageDiscoveryMode)))
	if mode == "" {
		mode = derivedscanner.ModeDisabled
	}
	rawTenant := strings.TrimSpace(getenv(envTenantBoundaryJSON))
	if mode != derivedscanner.ModeHosted && rawTenant != "" {
		return derivedscanner.Policy{}, fmt.Errorf("%s is set, but hosted tenant-grant stamping requires --scanner-image-discovery-mode=hosted", envTenantBoundaryJSON)
	}
	if mode == derivedscanner.ModeDisabled {
		return derivedscanner.Policy{Mode: derivedscanner.ModeDisabled}, nil
	}
	policy := derivedscanner.Policy{
		Mode:               mode,
		Revision:           flags.ScannerImageDiscoveryRevision,
		RolePolicyRevision: flags.ScannerImageRolePolicyRevision,
		DatabaseIdentity:   strings.TrimSpace(flags.ScannerImageDatabaseIdentity),
	}
	switch mode {
	case derivedscanner.ModeLocal:
		policy.LocalSourceScopeIDs = splitCSVScopes(flags.ScannerImageLocalScopes)
	case derivedscanner.ModeHosted:
		if rawTenant == "" {
			return derivedscanner.Policy{}, fmt.Errorf("%s is required when --scanner-image-discovery-mode=hosted", envTenantBoundaryJSON)
		}
		var boundary struct {
			TenantID           string `json:"tenant_id"`
			WorkspaceID        string `json:"workspace_id"`
			SubjectClass       string `json:"subject_class"`
			PolicyRevisionHash string `json:"policy_revision_hash"`
		}
		if err := json.Unmarshal([]byte(rawTenant), &boundary); err != nil {
			return derivedscanner.Policy{}, fmt.Errorf("%s is not valid JSON", envTenantBoundaryJSON)
		}
		policy.TenantID = strings.TrimSpace(boundary.TenantID)
		policy.WorkspaceID = strings.TrimSpace(boundary.WorkspaceID)
		policy.SubjectClass = strings.TrimSpace(boundary.SubjectClass)
		policy.PolicyRevisionHash = strings.TrimSpace(boundary.PolicyRevisionHash)
	}
	if err := policy.Validate(); err != nil {
		return derivedscanner.Policy{}, err
	}
	return policy, nil
}

func splitCSVScopes(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func parseGenerationRetentionSoftCutoff(getenv func(string) string) (time.Duration, error) {
	raw := strings.TrimSpace(getenv(envGenerationRetentionMaxSuperseded))
	if raw == "" {
		return generation.DefaultGenerationRetentionPolicy().MaxSupersededAge, nil
	}
	cutoff, err := time.ParseDuration(raw)
	if err != nil {
		return 0, fmt.Errorf("%s must be a Go duration: %w", envGenerationRetentionMaxSuperseded, err)
	}
	if cutoff <= 0 {
		return 0, fmt.Errorf("%s must be positive", envGenerationRetentionMaxSuperseded)
	}
	return cutoff, nil
}

func parseReconcileInterval(getenv func(string) string) (time.Duration, error) {
	raw := strings.TrimSpace(getenv(envReconcileInterval))
	if raw == "" {
		return schedule.DefaultReconcileInterval, nil
	}
	d, err := time.ParseDuration(raw)
	if err != nil {
		return 0, fmt.Errorf("%s must be a Go duration: %w", envReconcileInterval, err)
	}
	if d <= 0 {
		return 0, fmt.Errorf("%s must be positive", envReconcileInterval)
	}
	return d, nil
}

// parseClaimPlaneURL validates the claim-plane base URL without echoing the
// raw value in error messages (it could contain pasted credentials).
func parseClaimPlaneURL(raw string) (*url.URL, error) {
	parsed, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("%s is not a valid URL", envClaimPlaneURL)
	}
	switch {
	case parsed.Scheme != "http" && parsed.Scheme != "https":
		return nil, fmt.Errorf("%s must use the http or https scheme", envClaimPlaneURL)
	case parsed.User != nil:
		return nil, fmt.Errorf("%s must not carry credentials (user info)", envClaimPlaneURL)
	case parsed.Host == "" || parsed.Hostname() == "":
		return nil, fmt.Errorf("%s must name a host", envClaimPlaneURL)
	case !printableASCII(parsed.Hostname()):
		return nil, fmt.Errorf("%s host must be printable ASCII with no whitespace", envClaimPlaneURL)
	case !validPort(parsed.Port()):
		return nil, fmt.Errorf("%s port must be a number from 1 to 65535", envClaimPlaneURL)
	case parsed.RawQuery != "" || parsed.ForceQuery:
		return nil, fmt.Errorf("%s must not carry a query string", envClaimPlaneURL)
	case parsed.Fragment != "" || strings.Contains(raw, "#"):
		return nil, fmt.Errorf("%s must not carry a fragment", envClaimPlaneURL)
	case parsed.Path != "" && parsed.Path != "/":
		return nil, fmt.Errorf("%s must be a base URL with no path", envClaimPlaneURL)
	}
	return &url.URL{Scheme: parsed.Scheme, Host: parsed.Host}, nil
}

func printableASCII(host string) bool {
	for i := 0; i < len(host); i++ {
		if host[i] <= ' ' || host[i] > '~' {
			return false
		}
	}
	return true
}

func validPort(port string) bool {
	if port == "" {
		return true
	}
	n, err := strconv.Atoi(port)
	return err == nil && n >= 1 && n <= 65535
}
