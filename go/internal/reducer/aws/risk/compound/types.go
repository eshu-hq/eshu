// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package compound

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

const (
	// EvidenceSource stamps Phase 3 :ToxicCombinationFinding nodes and
	// :INVOLVES_RESOURCE edges.
	EvidenceSource = "reducer/toxic-combination"
)

// Finding severity levels emitted by EvaluateHostSignals.
const (
	SeverityCritical = "critical"
	SeverityHigh     = "high"
	SeverityMedium   = "medium"
)

// Risk factor identifiers evaluated per EC2 host.
const (
	FactorPublicExposure = "public_exposure"
	// #nosec G101 -- non-secret risk factor identifier constant ("bypass" substring false positive).
	FactorWAFGapOrBypass     = "waf_gap_or_bypass"
	FactorIMDSv1Enabled      = "imdsv1_enabled"
	FactorBroadIAM           = "broad_iam"
	FactorUnrestrictedEgress = "unrestricted_egress"
	FactorEOLExploitSurface  = "eol_or_cve_surface"
)

// Compound toxic-combination rule identifiers.
const (
	RuleInternetExposedIMDSv1BroadIAM    = "internet_exposed_imdsv1_broad_iam"
	RuleInternetExposedCVEOrEOLBroadIAM  = "internet_exposed_cve_or_eol_broad_iam"
	RuleInternetExposedWAFGapEgressIAM   = "internet_exposed_waf_gap_egress_broad_iam"
	RuleInternetExposedIMDSv1EgressPivot = "internet_exposed_imdsv1_unrestricted_egress_surface"
	RuleInternetExposedCVEOrEOLNoWAF     = "internet_exposed_cve_or_eol_unprotected_ingress"
)

// Writer defines the bounded graph signal reader and node/edge persistence
// port used by CommitToxicCombinations.
type Writer interface {
	ReadHostRiskSignals(ctx context.Context, hostUIDs []string) ([]HostRiskInput, error)
	WriteToxicCombinationFindings(ctx context.Context, rows []map[string]any, scopeID, generationID, evidenceSource string) error
	RetractToxicCombinationFindings(ctx context.Context, scopeIDs []string, generationID, evidenceSource string) error
	RetractScopeToxicCombinationFindings(ctx context.Context, scopeIDs []string, evidenceSource string) error
}

// HostRiskInput carries graph-derived posture and relationship signals for one host.
type HostRiskInput struct {
	ScopeID                  string
	UID                      string
	ARN                      string
	ResourceID               string
	Name                     string
	AccountID                string
	Region                   string
	Environment              string
	IMDSv2Required           *bool
	IMDSHTTPEndpoint         string
	IMDSHTTPPutHopLimit      *int64
	PublicIPAssociated       *bool
	IndirectlyExposed        *bool
	IndirectWAFPosture       string
	IndirectOriginBypassRisk *bool
	IndirectEntryPointUID    string
	InstanceProfileARN       string
	ExposureEdges            []ExposureEdge
	BroadIAMGrants           []BroadIAMGrant
	UnrestrictedEgress       []EgressRule
	LateralReachCount        int
	LateralPeerUIDs          []string
	LateralEvidenceIDs       []string
	SSMApplications          []SSMPackage
	SSMPlatform              *SSMPlatform
	RepoLinks                []RepoLink
	AdvisoryGroups           []AdvisoryGroup
	RuntimeDeclarations      []RuntimeDecl
}

// ExposureEdge captures an EXPOSED_VIA edge from host to entry point.
type ExposureEdge struct {
	EntryPointUID    string
	EntryPointName   string
	ExposureMode     string
	WAFPosture       string
	OriginBypassRisk bool
	SourceFactIDs    []string
}

// BroadIAMGrant captures a host instance-profile role's broad IAM permission grant.
type BroadIAMGrant struct {
	RoleUID       string
	RoleARN       string
	RoleName      string
	ScopeUID      string
	ScopeKind     string
	Service       string
	WildcardTier  string
	Actions       []string
	Conditioned   bool
	SourceFactIDs []string
}

// EgressRule captures one internet-open egress rule (0.0.0.0/0 or ::/0).
type EgressRule struct {
	SGUID        string
	SGName       string
	RuleUID      string
	IPProtocol   string
	FromPort     *int64
	ToPort       *int64
	CIDR         string
	SourceFactID string
}

// SSMPackage captures one installed SSM application record.
type SSMPackage struct {
	Name         string
	Version      string
	Release      string
	Architecture string
	SourceFactID string
}

// SSMPlatform captures the SSM platform OS record for a host.
type SSMPlatform struct {
	PlatformType    string
	PlatformName    string
	PlatformVersion string
	SourceFactID    string
}

// RepoLink captures one repository link back to the host.
type RepoLink struct {
	RepoID     string
	RepoName   string
	LinkSource string
}

// AdvisoryGroup captures one repository CVE / advisory vulnerability group.
type AdvisoryGroup struct {
	RepoID          string
	AdvisoryGroupID string
	CVEIDs          []string
	AdvisoryIDs     []string
	Ecosystem       string
	PURL            string
}

// RuntimeDecl captures one declared language or framework version from a linked repo.
type RuntimeDecl struct {
	RepoID       string
	Runtime      string
	RawSpec      string
	SpecKind     string
	VersionMajor *int64
	VersionMinor *int64
	Distribution string
}

// Factor describes one explainable risk signal contributing to a finding.
type Factor struct {
	ID          string   `json:"id"`
	Label       string   `json:"label"`
	Weight      int      `json:"weight"`
	Summary     string   `json:"summary"`
	EvidenceIDs []string `json:"evidence_ids,omitempty"`
	Provenance  string   `json:"provenance"`
}

// InvolvedResource names a CloudResource linked via INVOLVES_RESOURCE.
type InvolvedResource struct {
	ResourceUID string
	Role        string
}

// Finding represents one deterministic compound host risk finding.
type Finding struct {
	UID               string
	RuleID            string
	Title             string
	Severity          string
	RiskScore         int
	Factors           []Factor
	EvidenceIDs       []string
	OmittedCollectors []string
	HostUID           string
	HostARN           string
	HostResourceID    string
	HostName          string
	AccountID         string
	Region            string
	Environment       string
	InvolvedResources []InvolvedResource
}

// FindingUID returns the deterministic finding identifier for (scopeID, ruleID, hostUID).
func FindingUID(scopeID, ruleID, hostUID string) string {
	sum := sha256.Sum256([]byte("toxic_combination:" + strings.TrimSpace(scopeID) + ":" + strings.TrimSpace(ruleID) + ":" + strings.TrimSpace(hostUID)))
	return "tcf:" + hex.EncodeToString(sum[:16])
}

// ToRow converts a Finding into the Cypher parameter row consumed by
// WriteToxicCombinationFindings using strictly snake_case keys.
func (f Finding) ToRow() (map[string]any, error) {
	factorsJSON, err := json.Marshal(f.Factors)
	if err != nil {
		return nil, fmt.Errorf("marshal finding factors for %s: %w", f.UID, err)
	}
	factorIDs := make([]string, 0, len(f.Factors))
	for _, fac := range f.Factors {
		factorIDs = append(factorIDs, fac.ID)
	}
	involved := make([]map[string]string, 0, len(f.InvolvedResources))
	for _, res := range f.InvolvedResources {
		involved = append(involved, map[string]string{
			"resource_uid":  res.ResourceUID,
			"resource_role": res.Role,
		})
	}
	return map[string]any{
		"uid":                f.UID,
		"rule_id":            f.RuleID,
		"finding_title":      f.Title,
		"finding_severity":   f.Severity,
		"risk_score":         f.RiskScore,
		"factor_count":       len(f.Factors),
		"factors_json":       string(factorsJSON),
		"factor_ids":         factorIDs,
		"evidence_ids":       nonNilStrings(f.EvidenceIDs),
		"omitted_collectors": nonNilStrings(f.OmittedCollectors),
		"host_uid":           f.HostUID,
		"host_arn":           f.HostARN,
		"host_resource_id":   f.HostResourceID,
		"host_name":          f.NameOrFallback(),
		"account_id":         f.AccountID,
		"region":             f.Region,
		"environment":        f.Environment,
		"involved_resources": involved,
	}, nil
}

// NameOrFallback returns HostName if present, otherwise HostResourceID.
func (f Finding) NameOrFallback() string {
	if strings.TrimSpace(f.HostName) != "" {
		return f.HostName
	}
	return f.HostResourceID
}

func nonNilStrings(in []string) []string {
	if len(in) == 0 {
		return []string{}
	}
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		if _, dup := seen[s]; dup {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}
