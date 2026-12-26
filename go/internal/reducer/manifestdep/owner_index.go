// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package manifestdep

import (
	"sort"
	"strings"

	"github.com/eshu-hq/eshu-sdk/parsercontract/manifest/composer"
	pymanifest "github.com/eshu-hq/eshu-sdk/parsercontract/manifest/python"
	"github.com/eshu-hq/eshu-sdk/parsercontract/pathrule"
)

// Canonical package ecosystems supported by the in-tree manifest owner index.
const (
	// EcosystemNPM identifies npm package.json manifests.
	EcosystemNPM = "npm"
	// EcosystemMaven identifies Maven pom.xml manifests.
	EcosystemMaven = "maven"
	// EcosystemComposer identifies PHP Composer composer.json manifests.
	EcosystemComposer = "composer"
	// EcosystemPyPI identifies Python pyproject.toml manifests.
	EcosystemPyPI = "pypi"
)

// OwnerDeclaration records one repository's in-tree manifest declaration of a
// package it owns.
type OwnerDeclaration struct {
	RepoID       string
	Ecosystem    string
	PackageName  string
	RelativePath string
}

// OwnerEntry is one unambiguous (ecosystem, normalized_package_name) -> repo
// mapping returned by OwnerIndex.UniqueOwners.
type OwnerEntry struct {
	Ecosystem   string
	PackageName string
	RepoID      string
}

// OwnerKey is one normalized (ecosystem, package_name) identity pair.
type OwnerKey struct {
	Ecosystem   string
	PackageName string
}

// LookupStatus classifies one in-tree owner-index lookup.
type LookupStatus int

const (
	// LookupNoOwner means no indexed repository declares ownership of the key.
	LookupNoOwner LookupStatus = iota
	// LookupResolved means exactly one indexed repository owns the key.
	LookupResolved
	// LookupAmbiguous means 2+ distinct repositories declare the same key.
	LookupAmbiguous
)

// OwnerIndex resolves normalized (ecosystem, package_name) pairs to a unique
// owning repository ID, failing closed on any multi-repository collision.
type OwnerIndex struct {
	byKey     map[OwnerKey]string
	ambiguous map[OwnerKey]struct{}
}

// BuildOwnerIndex builds a fail-closed in-tree package owner index from active
// manifest declarations. Vendored and fixture-directory manifests are ignored.
// When two or more distinct repositories declare the same normalized
// (ecosystem, package_name), the key is removed from byKey and recorded in
// ambiguous so lookups never guess a winner.
func BuildOwnerIndex(declarations []OwnerDeclaration) OwnerIndex {
	if len(declarations) == 0 {
		return OwnerIndex{}
	}
	byKey := make(map[OwnerKey]string, len(declarations))
	ambiguous := make(map[OwnerKey]struct{})
	for _, decl := range declarations {
		repoID := strings.TrimSpace(decl.RepoID)
		if repoID == "" || IsExcludedManifestPath(decl.RelativePath) {
			continue
		}
		ecosystem := NormalizeEcosystem(decl.Ecosystem)
		if ecosystem == "" {
			continue
		}
		normalizedName, ok := NormalizePackageName(ecosystem, decl.PackageName)
		if !ok {
			continue
		}
		key := OwnerKey{Ecosystem: ecosystem, PackageName: normalizedName}
		if _, bad := ambiguous[key]; bad {
			continue
		}
		if existing, seen := byKey[key]; seen {
			if existing != repoID {
				delete(byKey, key)
				ambiguous[key] = struct{}{}
			}
			continue
		}
		byKey[key] = repoID
	}
	return OwnerIndex{byKey: byKey, ambiguous: ambiguous}
}

// Empty reports whether the index has neither unique nor ambiguous entries.
func (idx OwnerIndex) Empty() bool {
	return len(idx.byKey) == 0 && len(idx.ambiguous) == 0
}

// Lookup resolves (ecosystem, rawName) to its unique owning repository ID or
// reports LookupAmbiguous / LookupNoOwner.
func (idx OwnerIndex) Lookup(ecosystem, rawName string) (string, LookupStatus) {
	eco := NormalizeEcosystem(ecosystem)
	if eco == "" {
		return "", LookupNoOwner
	}
	normalizedName, ok := NormalizePackageName(eco, rawName)
	if !ok {
		return "", LookupNoOwner
	}
	key := OwnerKey{Ecosystem: eco, PackageName: normalizedName}
	if _, bad := idx.ambiguous[key]; bad {
		return "", LookupAmbiguous
	}
	if repoID := idx.byKey[key]; repoID != "" {
		return repoID, LookupResolved
	}
	return "", LookupNoOwner
}

// UniqueOwners returns all unambiguous owner mappings in deterministic order.
func (idx OwnerIndex) UniqueOwners() []OwnerEntry {
	if len(idx.byKey) == 0 {
		return nil
	}
	entries := make([]OwnerEntry, 0, len(idx.byKey))
	for key, repoID := range idx.byKey {
		entries = append(entries, OwnerEntry{
			Ecosystem:   key.Ecosystem,
			PackageName: key.PackageName,
			RepoID:      repoID,
		})
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].Ecosystem != entries[j].Ecosystem {
			return entries[i].Ecosystem < entries[j].Ecosystem
		}
		return entries[i].PackageName < entries[j].PackageName
	})
	return entries
}

// AmbiguousKeys returns all collided keys in deterministic order.
func (idx OwnerIndex) AmbiguousKeys() []OwnerKey {
	if len(idx.ambiguous) == 0 {
		return nil
	}
	keys := make([]OwnerKey, 0, len(idx.ambiguous))
	for key := range idx.ambiguous {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].Ecosystem != keys[j].Ecosystem {
			return keys[i].Ecosystem < keys[j].Ecosystem
		}
		return keys[i].PackageName < keys[j].PackageName
	})
	return keys
}

// NormalizeEcosystem maps supported manifest package-manager labels to one of
// the four canonical in-tree manifest ecosystems.
func NormalizeEcosystem(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "npm":
		return EcosystemNPM
	case "maven":
		return EcosystemMaven
	case "composer":
		return EcosystemComposer
	case "pypi", "pip", "python":
		return EcosystemPyPI
	default:
		return ""
	}
}

// NormalizePackageName canonicalizes one package name under its ecosystem.
// Invalid or empty names return ("", false) so callers fail closed.
func NormalizePackageName(ecosystem, raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", false
	}
	switch NormalizeEcosystem(ecosystem) {
	case EcosystemNPM:
		return strings.ToLower(trimmed), true
	case EcosystemMaven:
		groupID, artifactID, ok := strings.Cut(trimmed, ":")
		groupID = strings.TrimSpace(groupID)
		artifactID = strings.TrimSpace(artifactID)
		if !ok || groupID == "" || artifactID == "" || strings.Contains(artifactID, ":") {
			return "", false
		}
		if strings.Contains(groupID, "${") || strings.Contains(artifactID, "${") {
			return "", false
		}
		return strings.ToLower(groupID + ":" + artifactID), true
	case EcosystemComposer:
		normalized := strings.ToLower(trimmed)
		if !composer.ValidPackageName(normalized) {
			return "", false
		}
		return normalized, true
	case EcosystemPyPI:
		normalized := pymanifest.NormalizePEP503Name(trimmed)
		if normalized == "" {
			return "", false
		}
		return normalized, true
	default:
		return "", false
	}
}

// IsExcludedManifestPath reports whether relativePath sits under a vendored
// dependency tree (node_modules*, vendor/) or a fixture-style directory
// (test, tests, fixtures, testdata, examples).
func IsExcludedManifestPath(relativePath string) bool {
	cleaned := strings.TrimSpace(strings.ReplaceAll(relativePath, "\\", "/"))
	if cleaned == "" {
		return false
	}
	if pathrule.InFixtureDir(cleaned) {
		return true
	}
	for _, segment := range strings.Split(strings.ToLower(cleaned), "/") {
		if segment == "vendor" || strings.HasPrefix(segment, "node_modules") {
			return true
		}
	}
	return false
}
