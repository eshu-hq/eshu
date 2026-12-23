// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package correlation

import (
	"slices"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/packageidentity"
	"github.com/eshu-hq/eshu/go/internal/reducer/factload"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
	"github.com/eshu-hq/eshu/go/internal/reducer/securityalert"
)

// This file is package correlation's manifest-consumption bridge for the
// securityalert family (issue #6061). ExtractSecurityAlertManifestConsumptions
// and securityAlertManifestConsumptionMatches moved here with package
// consumption correlation, rather than with the rest of
// securityalert/reconciliation.go, because they depend on
// ExtractPackageManifestDependencies and PackageConsumptionKeys: decode and
// package-identity-normalization logic shared with families that have not
// moved out of root yet (supply_chain_impact). A family subpackage may never
// import the reducer root, so this bridge is wired into
// securityalert.SecurityAlertReconciliationHandler at its one construction
// site instead (defaults_additive_domains_supply_chain.go), and called
// directly by security_alert.go, which does not go through
// a builder; see securityalert.ManifestConsumptionExtractor.

type securityAlertManifestIndexKey struct {
	repo           string
	consumptionKey string
}

// ExtractSecurityAlertManifestConsumptions matches decoded provider alerts
// against Eshu-observed manifest/lockfile dependency evidence, admitting one
// securityalert.SecurityAlertConsumption per match. Indexed in O(|alerts| +
// |dependencies|) while preserving exact dependency-major, alert-minor output
// order (#13244). Exported because the reducer root wires it into the
// security-alert reconciliation handler and supply-chain impact calls it
// directly.
func ExtractSecurityAlertManifestConsumptions(
	alerts []securityalert.ProviderSecurityAlert,
	envelopes []facts.Envelope,
) []securityalert.SecurityAlertConsumption {
	if len(alerts) == 0 {
		return nil
	}
	dependencies := ExtractPackageManifestDependencies(envelopes)
	if len(dependencies) == 0 {
		return nil
	}
	byRepoID := make(map[securityAlertManifestIndexKey][]int, len(alerts))
	byRepoName := make(map[securityAlertManifestIndexKey][]int, len(alerts))
	for i, alert := range alerts {
		if strings.TrimSpace(alert.PackageID) == "" {
			continue
		}
		repoID := strings.TrimSpace(alert.RepositoryID)
		repoName := strings.ToLower(strings.TrimSpace(alert.RepositoryName))
		if repoID == "" && repoName == "" {
			continue
		}
		keys := PackageConsumptionKeys(
			alert.Ecosystem,
			securityalert.SecurityAlertPackageNameCandidates(alert)...,
		)
		if len(keys) == 0 {
			continue
		}
		seenKey := make(map[string]struct{}, len(keys))
		for _, key := range keys {
			if _, dup := seenKey[key]; dup {
				continue
			}
			seenKey[key] = struct{}{}
			if repoID != "" {
				k := securityAlertManifestIndexKey{repo: repoID, consumptionKey: key}
				byRepoID[k] = append(byRepoID[k], i)
			}
			if repoName != "" {
				k := securityAlertManifestIndexKey{repo: repoName, consumptionKey: key}
				byRepoName[k] = append(byRepoName[k], i)
			}
		}
	}
	if len(byRepoID) == 0 && len(byRepoName) == 0 {
		return nil
	}

	consumptions := make([]securityalert.SecurityAlertConsumption, 0)
	seenGen := make([]int, len(alerts))
	matched := make([]int, 0, 8)
	for depIdx, dependency := range dependencies {
		depRepoID := strings.TrimSpace(dependency.RepositoryID)
		depRepoName := strings.ToLower(strings.TrimSpace(dependency.RepositoryName))
		if depRepoID == "" && depRepoName == "" {
			continue
		}
		depKeys := dependency.ConsumptionKeys(PackageManifestDependencyNameCandidates(dependency)...)
		if len(depKeys) == 0 {
			continue
		}
		gen := depIdx + 1
		matched = matched[:0]
		for _, key := range depKeys {
			if depRepoID != "" {
				for _, alertIdx := range byRepoID[securityAlertManifestIndexKey{repo: depRepoID, consumptionKey: key}] {
					if seenGen[alertIdx] != gen {
						seenGen[alertIdx] = gen
						matched = append(matched, alertIdx)
					}
				}
			}
			if depRepoName != "" {
				for _, alertIdx := range byRepoName[securityAlertManifestIndexKey{repo: depRepoName, consumptionKey: key}] {
					if seenGen[alertIdx] != gen {
						seenGen[alertIdx] = gen
						matched = append(matched, alertIdx)
					}
				}
			}
		}
		if len(matched) == 0 {
			continue
		}
		if len(matched) > 1 {
			slices.Sort(matched)
		}
		for _, alertIdx := range matched {
			alert := alerts[alertIdx]
			consumptions = append(consumptions, securityalert.SecurityAlertConsumption{
				FactID:                    dependency.FactID,
				EvidenceKind:              factload.FactKindContentEntity,
				RepositoryID:              dependency.RepositoryID,
				RepositoryName:            dependency.RepositoryName,
				PackageID:                 alert.PackageID,
				RelativePath:              dependency.RelativePath,
				ObservedAt:                dependency.ObservedAt,
				DependencyRange:           dependency.DependencyRange,
				ObservedVersion:           dependency.ObservedVersion,
				InstalledVersion:          dependency.InstalledVersion,
				RequestedRange:            dependency.RequestedRange,
				DependencyPath:            append([]string(nil), dependency.DependencyPath...),
				DependencyDepth:           dependency.DependencyDepth,
				DirectDependency:          payloadcore.CloneBoolPointer(dependency.DirectDependency),
				DependencyScope:           dependency.DependencyScope,
				Lockfile:                  dependency.Lockfile,
				DependencyResolutionState: dependency.DependencyResolutionState,
			})
		}
	}
	return consumptions
}

// PackageManifestDependencyNameCandidates returns the registry package name
// forms a manifest dependency can match against security alerts.
func PackageManifestDependencyNameCandidates(dependency PackageManifestDependency) []string {
	if packageidentity.LowerASCII(strings.TrimSpace(dependency.PackageManager)) == "sbt" {
		return sbtDependencyNameCandidates(dependency)
	}
	names := []string{dependency.DependencyName}
	namespace := strings.TrimSpace(dependency.PackageNamespace)
	name := strings.TrimSpace(dependency.DependencyName)
	if namespace != "" && name != "" {
		names = append(names, namespace+"/"+name)
	}
	return payloadcore.UniqueSortedStrings(names)
}

// SecurityAlertPackageNameMatchesDependency reports whether any name form of
// a manifest dependency matches a provider alert's package identity.
// Exported because supply-chain impact scopes manifest evidence to alerts
// without going through the consumption builder.
func SecurityAlertPackageNameMatchesDependency(
	alert securityalert.ProviderSecurityAlert,
	dependency PackageManifestDependency,
) bool {
	for _, dependencyName := range PackageManifestDependencyNameCandidates(dependency) {
		if SecurityAlertPackageNameMatches(alert, dependencyName) {
			return true
		}
	}
	return false
}

// SecurityAlertPackageNameMatches reports whether a manifest dependency name
// matches a provider alert's package identity in any of its forms: the raw
// alert package name, or a name parsed from the alert package ID as either an
// Eshu package-registry URI or a package URL. Case folds ASCII letters only,
// so a name with a non-ASCII lookalike letter never matches the ASCII package
// (#9584). It travels with the manifest-dependency bridge (it takes
// securityalert.ProviderSecurityAlert, so payloadcore's no-family-dependencies
// boundary excludes it) and is exported because supply-chain impact scopes
// manifest evidence through it.
func SecurityAlertPackageNameMatches(alert securityalert.ProviderSecurityAlert, dependencyName string) bool {
	dependencyName = packageidentity.LowerASCII(strings.TrimSpace(dependencyName))
	if dependencyName == "" {
		return false
	}
	for _, candidate := range []string{
		alert.PackageName,
		payloadcore.PackageNameFromPackageID(alert.PackageID),
		payloadcore.PackageNameFromPURL(alert.PackageID),
	} {
		if packageidentity.LowerASCII(strings.TrimSpace(candidate)) == dependencyName {
			return true
		}
	}
	return false
}

// sbtDependencyNameCandidates returns the registry names an sbt row can be
// matched on by name alone: the exact organization:name for a `%` row, only
// the derived Scala-suffixed artifact for a `%%` row, and nothing for a row
// whose artifact is unknown (`%%` without one binary version, `%%%`, custom
// cross, or no label). A `%%` row's own name is unsuffixed and never names a
// published artifact, so it must not match an alert on that coordinate.
func sbtDependencyNameCandidates(dependency PackageManifestDependency) []string {
	switch strings.TrimSpace(dependency.SBTCrossVersion) {
	case "none":
		return payloadcore.UniqueSortedStrings([]string{strings.TrimSpace(dependency.DependencyName)})
	case "binary":
		if artifact := strings.TrimSpace(dependency.SBTBinaryArtifact); artifact != "" {
			return []string{artifact}
		}
	}
	return nil
}
