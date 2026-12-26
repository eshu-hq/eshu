// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package manifestdep

import (
	"fmt"
	"path"
	"sort"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/factload"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
	"github.com/eshu-hq/eshu/go/internal/reducer/schemadecode"
	"github.com/eshu-hq/eshu/go/internal/reducer/sharedintent"
	"github.com/eshu-hq/eshu/go/internal/relationships"
)

// EvidenceSource labels repo-to-repo DEPENDS_ON edges derived from first-party
// in-tree package manifest dependencies (issue #12707). It is distinct from
// projection/code-imports, projection/package-consumption, and
// resolver/cross-repo so manifest edges retract independently.
const EvidenceSource = "projection/manifest-dependencies"

// RepoEdgeConfidence is the fixed confidence for in-tree manifest-dependency
// edges, aligned with DefaultConfidenceRegistry's manifest evidence entries.
const RepoEdgeConfidence = 0.88

// RepoDependencyInput carries one scope's file envelopes plus the active
// in-tree manifest owner index and acceptance coordinates.
type RepoDependencyInput struct {
	ScopeID       string
	GenerationID  string
	SourceRunID   string
	CreatedAt     time.Time
	FileEnvelopes []facts.Envelope
	Owners        OwnerIndex
}

// Counts tallies per-dependency outcomes for one manifest-dependency pass.
type Counts struct {
	Considered           int
	Written              int
	SkippedNoOwner       int
	SkippedAmbiguous     int
	SkippedSelf          int
	SkippedMalformedFile int
}

// RefreshCounts tallies per-pass outcomes for BuildRepoEdgeRefreshIntents.
type RefreshCounts struct {
	Written              int
	SkippedMalformedFile int
}

// SourceRunID returns the stable scope-only acceptance source-run identity for
// manifest-dependency intents so re-projecting the same scope refreshes prior
// edges cleanly.
func SourceRunID(scopeID string) string {
	scopeID = strings.TrimSpace(scopeID)
	if scopeID == "" {
		return "manifest_dep_repo_dependency"
	}
	return "manifest_dep_repo_dependency:" + scopeID
}

// BuildRepoDependencyIntents scans parsed manifest file envelopes
// (package.json, pom.xml, composer.json, pyproject.toml), resolves declared
// dependencies against input.Owners, and emits deduplicated consumer-repo
// DEPENDS_ON owner-repo upsert intents plus outcome counts.
func BuildRepoDependencyIntents(input RepoDependencyInput) ([]sharedintent.Row, Counts) {
	var counts Counts
	if len(input.FileEnvelopes) == 0 {
		return nil, counts
	}

	type edgeAccumulator struct {
		consumerRepoID string
		ownerRepoID    string
		packageCoords  map[string]struct{}
		evidenceKinds  map[string]struct{}
	}

	edges := make(map[string]*edgeAccumulator)
	order := make([]string, 0)

	for _, envelope := range input.FileEnvelopes {
		if envelope.FactKind != factload.FactKindFile || envelope.IsTombstone {
			continue
		}
		file, err := schemadecode.DecodeCodegraphFile(envelope)
		if err != nil {
			counts.SkippedMalformedFile++
			continue
		}
		consumerRepoID := strings.TrimSpace(file.RepoID)
		if consumerRepoID == "" {
			counts.SkippedMalformedFile++
			continue
		}
		manifestEco, ok := manifestEcosystemForPath(file.RelativePath)
		if !ok {
			continue
		}
		for _, row := range payloadcore.MapSlice(file.ParsedFileData["variables"]) {
			eco, depName, eligible := extractManifestDependency(manifestEco, row)
			if !eligible {
				continue
			}
			counts.Considered++
			ownerRepoID, status := input.Owners.Lookup(eco, depName)
			switch status {
			case LookupAmbiguous:
				counts.SkippedAmbiguous++
				continue
			case LookupNoOwner:
				counts.SkippedNoOwner++
				continue
			case LookupResolved:
				if ownerRepoID == consumerRepoID {
					counts.SkippedSelf++
					continue
				}
			}

			kind, _, _, ok := ecosystemMetadata(eco)
			if !ok {
				continue
			}
			edgeKey := consumerRepoID + "\x00" + ownerRepoID
			acc, exists := edges[edgeKey]
			if !exists {
				acc = &edgeAccumulator{
					consumerRepoID: consumerRepoID,
					ownerRepoID:    ownerRepoID,
					packageCoords:  make(map[string]struct{}),
					evidenceKinds:  make(map[string]struct{}),
				}
				edges[edgeKey] = acc
				order = append(order, edgeKey)
			}
			acc.packageCoords[eco+":"+depName] = struct{}{}
			acc.evidenceKinds[string(kind)] = struct{}{}
		}
	}

	if len(edges) == 0 {
		return nil, counts
	}

	sort.Strings(order)
	rows := make([]sharedintent.Row, 0, len(order))
	for _, edgeKey := range order {
		acc := edges[edgeKey]
		rows = append(rows, buildUpsertIntent(
			input,
			acc.consumerRepoID,
			acc.ownerRepoID,
			len(acc.packageCoords),
			payloadcore.SortedKeys(acc.evidenceKinds),
		))
	}
	counts.Written = len(rows)
	return rows, counts
}

// BuildRepoEdgeRefreshIntents returns one retract-only intent per consumer
// repository present in input.FileEnvelopes that emitted zero manifest-
// dependency upserts this generation, plus counts of written refresh intents
// and skipped malformed file envelopes. The shared repo-dependency lane uses it
// to retract stale projection/manifest-dependencies edges when dependencies
// are removed or when an owner disappears or becomes ambiguous.
func BuildRepoEdgeRefreshIntents(input RepoDependencyInput) ([]sharedintent.Row, RefreshCounts) {
	var counts RefreshCounts
	covered := make(map[string]struct{})
	candidates := make(map[string]struct{})
	candidateOrder := make([]string, 0)

	for _, envelope := range input.FileEnvelopes {
		if envelope.FactKind != factload.FactKindFile || envelope.IsTombstone {
			continue
		}
		file, err := schemadecode.DecodeCodegraphFile(envelope)
		if err != nil {
			counts.SkippedMalformedFile++
			continue
		}
		consumerRepoID := strings.TrimSpace(file.RepoID)
		if consumerRepoID == "" {
			counts.SkippedMalformedFile++
			continue
		}
		if _, seen := candidates[consumerRepoID]; !seen {
			candidates[consumerRepoID] = struct{}{}
			candidateOrder = append(candidateOrder, consumerRepoID)
		}
		if _, alreadyCovered := covered[consumerRepoID]; alreadyCovered {
			continue
		}
		manifestEco, ok := manifestEcosystemForPath(file.RelativePath)
		if !ok {
			continue
		}
		for _, row := range payloadcore.MapSlice(file.ParsedFileData["variables"]) {
			eco, depName, eligible := extractManifestDependency(manifestEco, row)
			if !eligible {
				continue
			}
			ownerRepoID, status := input.Owners.Lookup(eco, depName)
			if status == LookupResolved && ownerRepoID != "" && ownerRepoID != consumerRepoID {
				covered[consumerRepoID] = struct{}{}
				break
			}
		}
	}

	sort.Strings(candidateOrder)
	rows := make([]sharedintent.Row, 0, len(candidateOrder))
	for _, consumerRepoID := range candidateOrder {
		if _, ok := covered[consumerRepoID]; ok {
			continue
		}
		rows = append(rows, buildRetractIntent(input, consumerRepoID))
	}
	if len(rows) == 0 {
		return nil, counts
	}
	counts.Written = len(rows)
	return rows, counts
}

func buildUpsertIntent(
	input RepoDependencyInput,
	consumerRepoID string,
	ownerRepoID string,
	packageCount int,
	evidenceKinds []string,
) sharedintent.Row {
	primaryKind := ""
	if len(evidenceKinds) > 0 {
		primaryKind = evidenceKinds[0]
	}
	evidenceType, sourceTool := primaryEvidenceAttributes(primaryKind)
	rationale := fmt.Sprintf(
		"Consumer repository package manifest declares %d first-party dependency(ies) owned by target repository",
		packageCount,
	)
	payload := map[string]any{
		"action":            "upsert",
		"repo_id":           consumerRepoID,
		"target_repo_id":    ownerRepoID,
		"relationship_type": "DEPENDS_ON",
		"evidence_source":   EvidenceSource,
		"evidence_type":     evidenceType,
		"source_tool":       sourceTool,
		"resolution_source": EvidenceSource,
		"confidence":        RepoEdgeConfidence,
		"evidence_count":    packageCount,
		"evidence_kinds":    evidenceKinds,
		"generation_id":     input.GenerationID,
		"rationale":         rationale,
		"resolved_id":       "manifest-dependencies:" + consumerRepoID + "->" + ownerRepoID,
	}

	return sharedintent.Build(sharedintent.Input{
		ProjectionDomain: reducercontract.DomainRepoDependency,
		PartitionKey:     fmt.Sprintf("repo:%s->%s", consumerRepoID, ownerRepoID),
		ScopeID:          input.ScopeID,
		AcceptanceUnitID: consumerRepoID,
		RepositoryID:     consumerRepoID,
		SourceRunID:      strings.TrimSpace(input.SourceRunID),
		GenerationID:     input.GenerationID,
		Payload:          payload,
		CreatedAt:        input.CreatedAt,
	})
}

func buildRetractIntent(input RepoDependencyInput, consumerRepoID string) sharedintent.Row {
	payload := map[string]any{
		"action":          "retract",
		"repo_id":         consumerRepoID,
		"evidence_source": EvidenceSource,
		"generation_id":   input.GenerationID,
	}
	return sharedintent.Build(sharedintent.Input{
		ProjectionDomain: reducercontract.DomainRepoDependency,
		PartitionKey:     fmt.Sprintf("retract:repo:%s|%s", consumerRepoID, EvidenceSource),
		ScopeID:          input.ScopeID,
		AcceptanceUnitID: consumerRepoID,
		RepositoryID:     consumerRepoID,
		SourceRunID:      strings.TrimSpace(input.SourceRunID),
		GenerationID:     input.GenerationID,
		Payload:          payload,
		CreatedAt:        input.CreatedAt,
	})
}

func manifestEcosystemForPath(relativePath string) (string, bool) {
	if IsExcludedManifestPath(relativePath) {
		return "", false
	}
	base := strings.ToLower(path.Base(strings.ReplaceAll(strings.TrimSpace(relativePath), "\\", "/")))
	switch base {
	case "package.json":
		return EcosystemNPM, true
	case "pom.xml":
		return EcosystemMaven, true
	case "composer.json":
		return EcosystemComposer, true
	case "pyproject.toml":
		return EcosystemPyPI, true
	default:
		return "", false
	}
}

func extractManifestDependency(manifestEco string, row map[string]any) (string, string, bool) {
	if strings.TrimSpace(stringField(row, "config_kind")) != "dependency" {
		return "", "", false
	}
	if boolField(row, "lockfile") || boolField(row, "central_version_declaration") || boolField(row, "source_ambiguous") {
		return "", "", false
	}
	eco := NormalizeEcosystem(stringField(row, "package_manager"))
	if eco == "" {
		eco = manifestEco
	}
	if eco != manifestEco {
		return "", "", false
	}
	if eco == EcosystemMaven {
		section := strings.ToLower(strings.TrimSpace(stringField(row, "section")))
		if section == "dependencymanagement" || strings.HasPrefix(section, "dependencymanagement:") {
			return "", "", false
		}
	}
	rawName := strings.TrimSpace(stringField(row, "name"))
	if rawName == "" {
		return "", "", false
	}
	if eco == EcosystemNPM {
		rawValue := strings.TrimSpace(stringField(row, "value"))
		if strings.HasPrefix(rawValue, "npm:") {
			target, ok := parseNpmAliasTarget(rawValue)
			if !ok {
				return "", "", false
			}
			rawName = target
		}
	}
	normalized, ok := NormalizePackageName(eco, rawName)
	if !ok {
		return "", "", false
	}
	return eco, normalized, true
}

func parseNpmAliasTarget(spec string) (string, bool) {
	rest := strings.TrimSpace(strings.TrimPrefix(spec, "npm:"))
	if rest == "" {
		return "", false
	}
	target := rest
	if strings.HasPrefix(target, "@") {
		if at := strings.Index(target[1:], "@"); at >= 0 {
			target = target[:1+at]
		}
	} else if at := strings.Index(target, "@"); at >= 0 {
		target = target[:at]
	}
	target = strings.TrimSpace(target)
	if target == "" || strings.ContainsAny(target, " \t\r\n\\:") {
		return "", false
	}
	switch target[0] {
	case '.', '/', '#':
		return "", false
	}
	if scope, name, ok := strings.Cut(target, "/"); ok {
		if !strings.HasPrefix(scope, "@") || len(scope) <= 1 || name == "" || strings.Contains(name, "/") {
			return "", false
		}
		return target, true
	}
	if strings.HasPrefix(target, "@") {
		return "", false
	}
	return target, true
}

func ecosystemMetadata(ecosystem string) (relationships.EvidenceKind, string, string, bool) {
	switch NormalizeEcosystem(ecosystem) {
	case EcosystemNPM:
		return relationships.EvidenceKindNpmManifestDependency, "npm_manifest_dependency", "npm", true
	case EcosystemMaven:
		return relationships.EvidenceKindMavenManifestDependency, "maven_manifest_dependency", "maven", true
	case EcosystemComposer:
		return relationships.EvidenceKindComposerManifestDependency, "composer_manifest_dependency", "composer", true
	case EcosystemPyPI:
		return relationships.EvidenceKindPyPIManifestDependency, "pypi_manifest_dependency", "pip", true
	default:
		return "", "", "", false
	}
}

func primaryEvidenceAttributes(primaryKind string) (string, string) {
	switch relationships.EvidenceKind(primaryKind) {
	case relationships.EvidenceKindNpmManifestDependency:
		return "npm_manifest_dependency", "npm"
	case relationships.EvidenceKindMavenManifestDependency:
		return "maven_manifest_dependency", "maven"
	case relationships.EvidenceKindComposerManifestDependency:
		return "composer_manifest_dependency", "composer"
	case relationships.EvidenceKindPyPIManifestDependency:
		return "pypi_manifest_dependency", "pip"
	default:
		return "manifest_dependency", "unknown"
	}
}

func stringField(row map[string]any, key string) string {
	value, _ := row[key].(string)
	return value
}

func boolField(row map[string]any, key string) bool {
	value, _ := row[key].(bool)
	return value
}
