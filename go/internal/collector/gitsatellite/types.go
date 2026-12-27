// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package gitsatellite

import (
	"encoding/json"
	"strings"
	"time"

	sdkcollector "github.com/eshu-hq/eshu-sdk/collector"
	"github.com/eshu-hq/eshu-sdk/collector/stream"
	"github.com/eshu-hq/eshu/go/internal/collector"
	"github.com/eshu-hq/eshu/go/internal/scope"
)

// CapabilityIncrementalDelta advertises that the satellite honors
// delta_incremental and stamps delta_incremental: true on delta repository
// facts.
const CapabilityIncrementalDelta = "incremental_delta"

// VersionInfo is the JSON contract emitted by `<binary> version --json`.
type VersionInfo struct {
	Version              string   `json:"version"`
	ParserVersion        string   `json:"parser_version"`
	ProtocolVersion      string   `json:"protocol_version"`
	ContentPolicyPattern string   `json:"content_policy_pattern"`
	ContentPolicyDigest  string   `json:"content_policy_digest"`
	Capabilities         []string `json:"capabilities,omitempty"`
}

// HasCapability reports whether the satellite advertised cap in version --json.
func (v VersionInfo) HasCapability(cap string) bool {
	target := strings.TrimSpace(cap)
	if target == "" {
		return false
	}
	for _, item := range v.Capabilities {
		if strings.TrimSpace(item) == target {
			return true
		}
	}
	return false
}

// Credentials holds optional Git credentials sent strictly via stdin
// Request.Config and never placed on argv, process env, or logs.
type Credentials struct {
	Username      string
	Token         string
	SSHPrivateKey string
	SSHKnownHosts string
}

// Empty reports whether all credential fields are blank.
func (c Credentials) Empty() bool {
	return strings.TrimSpace(c.Username) == "" &&
		strings.TrimSpace(c.Token) == "" &&
		strings.TrimSpace(c.SSHPrivateKey) == "" &&
		strings.TrimSpace(c.SSHKnownHosts) == ""
}

// String redacts credentials if formatted for logging or errors.
func (c Credentials) String() string {
	if c.Empty() {
		return "Credentials{empty}"
	}
	return "Credentials{<redacted>}"
}

// ActiveGeneration describes the currently active generation for satellite
// pre-parse skip evaluation when requested.
type ActiveGeneration struct {
	Present      bool
	GenerationID string
	CommitSHA    string
	Identity     string
	IsDelta      bool
	Skips        int
}

// CollectRequest is the typed host request for one satellite collection run.
// Its fields map 1:1 onto eshu-collector-git/internal/satellite.RequestConfig.
type CollectRequest struct {
	InstanceID              string
	Scope                   scope.IngestionScope
	Generation              scope.ScopeGeneration
	SourceRunID             string
	ObservedAt              time.Time
	FencingToken            int64
	Deadline                time.Time
	RepoPath                string
	GitTreePath             string
	RemoteURL               string
	ReposDir                string
	FilesystemRoot          string
	ManagedCopyDir          string
	CloneDepth              int
	Ref                     string
	DisplayName             string
	Language                string
	IsDependency            bool
	DependencyName          string
	DependencyLanguage      string
	GitlabHost              string
	FileTargets             []string
	DeletedRelativePaths    []string
	DeltaBaselineCommitSHA  string
	DeltaUnionBaseCommitSHA string
	DeltaIncremental        bool
	Reconcile               bool
	ReconcileReason         string
	DefaultBranchChanged    bool
	SourceCommitSHA         string
	MaxSkips                int
	StampWithoutParse       bool
	StampProven             bool
	ActiveGeneration        ActiveGeneration
	EmitDataflow            bool
	ParseWorkers            int
	SCIPEnabled             bool
	SCIPLanguages           []string
	SCIPArtifactPaths       []string
	GoTypesEnabled          *bool
	IgnoredPathGlobs        []string
	PreservedPathGlobs      []string
	Credentials             Credentials
	// OnTerminal, when non-nil, is invoked once with the parsed TerminalMetadata
	// only when the satellite finishes with ResultComplete or ResultUnchanged,
	// before the Facts channel closes.
	OnTerminal func(TerminalMetadata)
}

// TerminalMetadata is the parsed share-safe metadata from stream.Terminal.
type TerminalMetadata struct {
	State                sdkcollector.ResultState
	FactCount            int
	StatusCount          int
	SourceCommitSHA      string
	PreparseIdentity     string
	PreparseDecision     string
	PreparseConfigDigest string
	PreparseDropReason   string
	Delta                bool
	DeltaFallbackReason  string
	FreshnessHint        string
	DiscoveryAdvisory    *collector.DiscoveryAdvisoryReport
	StreamDropped        bool
	StreamDroppedPaths   []string
	ContentPolicyDigest  string
	ParserVersion        string
	FailureClass         string
}

func parseTerminalMetadata(term stream.Terminal) TerminalMetadata {
	meta := TerminalMetadata{
		State:         term.State,
		FactCount:     term.FactCount,
		StatusCount:   term.StatusCount,
		FreshnessHint: strings.TrimSpace(term.Generation.FreshnessHint),
	}
	raw := term.Metadata
	if len(raw) == 0 {
		return meta
	}
	meta.SourceCommitSHA = metaString(raw, "source_commit_sha")
	meta.PreparseIdentity = metaString(raw, "preparse_identity")
	meta.PreparseDecision = metaString(raw, "preparse_decision")
	meta.PreparseConfigDigest = metaString(raw, "preparse_config_digest")
	meta.PreparseDropReason = metaString(raw, "preparse_drop_reason")
	meta.Delta = metaBool(raw, "delta")
	meta.DeltaFallbackReason = metaString(raw, "delta_fallback_reason")
	if fh := metaString(raw, "freshness_hint"); fh != "" {
		meta.FreshnessHint = fh
	}
	meta.StreamDropped = metaBool(raw, "stream_dropped")
	meta.StreamDroppedPaths = metaStringSlice(raw, "stream_dropped_paths")
	meta.ContentPolicyDigest = metaString(raw, "content_policy_digest")
	meta.ParserVersion = metaString(raw, "parser_version")
	meta.FailureClass = metaString(raw, "failure_class")
	if advRaw, ok := raw["discovery_advisory"]; ok && advRaw != nil {
		if encoded, err := json.Marshal(advRaw); err == nil {
			var parsed collector.DiscoveryAdvisoryReport
			if err := json.Unmarshal(encoded, &parsed); err == nil {
				meta.DiscoveryAdvisory = &parsed
			}
		}
	}
	return meta
}

func metaString(m map[string]any, key string) string {
	v, _ := m[key].(string)
	return strings.TrimSpace(v)
}

func metaBool(m map[string]any, key string) bool {
	v, _ := m[key].(bool)
	return v
}

func metaStringSlice(m map[string]any, key string) []string {
	raw, ok := m[key]
	if !ok || raw == nil {
		return nil
	}
	switch typed := raw.(type) {
	case []string:
		out := make([]string, 0, len(typed))
		for _, item := range typed {
			if s := strings.TrimSpace(item); s != "" {
				out = append(out, s)
			}
		}
		return out
	case []any:
		out := make([]string, 0, len(typed))
		for _, item := range typed {
			if s, ok := item.(string); ok {
				if trimmed := strings.TrimSpace(s); trimmed != "" {
					out = append(out, trimmed)
				}
			}
		}
		return out
	default:
		return nil
	}
}
