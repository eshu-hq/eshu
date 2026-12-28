// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package lifecycle

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	runtimedeclarationv1 "github.com/eshu-hq/eshu-sdk/factschema/runtimedeclaration/v1"
	"github.com/eshu-hq/eshu/go/internal/env/eol"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/schemadecode"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychainmodel"
)

const (
	// ConfidenceEOLCatalog marks standalone lifecycle risk findings emitted from
	// the embedded endoflife.date / curated framework catalog.
	ConfidenceEOLCatalog = "eol_catalog"
	// StandaloneStatusEOL is the canonical SupplyChainImpactStatus for
	// standalone EOL findings without a specific CVE/GHSA.
	StandaloneStatusEOL = "possibly_affected"
)

// StandaloneSpec describes a standalone EOL risk finding ready to be converted
// into a core.SupplyChainImpactFinding when no CVE exists for an owned artifact.
type StandaloneSpec struct {
	AdvisoryID          string
	Ecosystem           string
	PackageID           string
	PackageName         string
	PURL                string
	ObservedVersion     string
	RequestedRange      string
	MatchReason         string
	Status              string
	Confidence          string
	PriorityScore       int
	PriorityBucket      string
	PriorityReason      string
	RepositoryID        string
	SubjectDigest       string
	SubjectKind         string
	SubjectID           string
	HostInstanceID      string
	RuntimeReachability string
	DependencyScope     string
	DependencyPath      []string
	DependencyDepth     int
	DirectDependency    *bool
	EvidencePath        []string
	EvidenceFactIDs     []string
	EOLRisk             supplychainmodel.EOLRisk
}

// StandalonePriority derives deterministic triage score and bucket from an
// actionable EOL lifecycle answer.
func StandalonePriority(risk supplychainmodel.EOLRisk) (score int, bucket, reason string) {
	switch risk.Status {
	case eol.StatusEOL:
		if risk.MaintenanceStatus == eol.MaintenanceUnmaintained {
			return 70, "high", fmt.Sprintf("%s %s is end-of-life and unmaintained (%s)", risk.Product, risk.Cycle, risk.EOLDate)
		}
		if risk.EOLDate != "" {
			return 65, "high", fmt.Sprintf("%s %s reached end-of-life on %s", risk.Product, risk.Cycle, risk.EOLDate)
		}
		return 65, "high", fmt.Sprintf("%s %s has reached end-of-life", risk.Product, risk.Cycle)
	case eol.StatusSupportEnding:
		return 45, "medium", fmt.Sprintf("%s %s active support has ended (security-only until %s)", risk.Product, risk.Cycle, risk.EOLDate)
	default:
		return 0, "", ""
	}
}

// IsActionableEOL reports whether an EOLRisk warrants standalone finding emission.
func IsActionableEOL(risk supplychainmodel.EOLRisk) bool {
	return risk.Status == eol.StatusEOL || risk.Status == eol.StatusSupportEnding
}

// StandaloneAdvisoryID returns a canonical deterministic identifier for an EOL
// finding distinct from CVEs andGHSAs.
func StandaloneAdvisoryID(risk supplychainmodel.EOLRisk) string {
	prod := strings.TrimSpace(strings.ToLower(risk.Product))
	cycle := strings.TrimSpace(strings.ToLower(risk.Cycle))
	if prod == "" {
		prod = "runtime"
	}
	if cycle != "" {
		return "eol:" + prod + ":" + cycle
	}
	return "eol:" + prod
}

// ResolveRuntimeDeclaration evaluates EOL risk for a declared runtime fact.
func ResolveRuntimeDeclaration(env facts.Envelope, asOf time.Time) (StandaloneSpec, bool, error) {
	if env.IsTombstone {
		return StandaloneSpec{}, false, nil
	}
	v, err := schemadecode.DecodeRuntimeDeclarationVersion(env)
	if err != nil {
		return StandaloneSpec{}, false, err
	}
	ans, ok := resolveRuntimeDeclAnswer(v, asOf)
	if !ok {
		return StandaloneSpec{}, false, nil
	}
	risk, ok := FromAnswer(ans)
	if !ok || !IsActionableEOL(risk) {
		return StandaloneSpec{}, false, nil
	}
	score, bucket, reason := StandalonePriority(risk)
	obsVer := strings.TrimSpace(v.RawSpec)
	if obsVer == "" && v.VersionMajor != nil {
		obsVer = strconv.Itoa(*v.VersionMajor)
	}
	return StandaloneSpec{
		AdvisoryID:      StandaloneAdvisoryID(risk),
		Ecosystem:       "runtime",
		PackageID:       "eol:runtime:" + v.RepoID + ":" + v.RelativePath + ":" + risk.Product,
		PackageName:     v.Runtime,
		ObservedVersion: obsVer,
		RequestedRange:  v.RawSpec,
		MatchReason:     "eol_lifecycle_" + risk.Status,
		Status:          StandaloneStatusEOL,
		Confidence:      ConfidenceEOLCatalog,
		PriorityScore:   score,
		PriorityBucket:  bucket,
		PriorityReason:  reason,
		RepositoryID:    strings.TrimSpace(v.RepoID),
		EvidencePath:    []string{env.FactKind, "eol_catalog"},
		EvidenceFactIDs: []string{env.FactID},
		EOLRisk:         risk,
	}, true, nil
}

func resolveRuntimeDeclAnswer(v runtimedeclarationv1.Version, asOf time.Time) (eol.Answer, bool) {
	if asOf.IsZero() {
		asOf = time.Now().UTC()
	}
	vendor := ""
	if v.Distribution != nil {
		vendor = strings.TrimSpace(*v.Distribution)
	}
	rt := strings.ToLower(strings.TrimSpace(v.Runtime))
	if spec, ok := eol.NormalizeJava(rt, vendor, v.RawSpec); ok {
		ans := eol.ResolveProduct("java", spec.Vendor, strconv.Itoa(spec.Major), asOf)
		return ans, ans.Status != "" && ans.Status != eol.StatusUnknown
	}
	if v.VersionMajor != nil {
		minor := 0
		hasMinor := false
		if v.VersionMinor != nil {
			minor = *v.VersionMinor
			hasMinor = true
		}
		ans := eol.ResolveDefault(rt, *v.VersionMajor, minor, hasMinor, asOf)
		if ans.Status != "" && ans.Status != eol.StatusUnknown {
			return ans, true
		}
	}
	ans := eol.ResolveProduct(rt, vendor, v.RawSpec, asOf)
	return ans, ans.Status != "" && ans.Status != eol.StatusUnknown
}
