// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package graphmodel

import (
	"encoding/json"
	"math"
	"strconv"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
	"github.com/eshu-hq/eshu/go/internal/reducer/schemadecode"
)

// Alert kinds stamped on SecurityAlert.alert_kind.
const (
	AlertKindDependency     = "dependency"
	AlertKindCodeScanning   = "code_scanning"
	AlertKindSecretScanning = "secret_scanning"
)

// anchorAdvisories keys the advisory reference set in the conflict check.
const anchorAdvisories = "advisories"

// SecurityAlertInput is one scope generation's security alert facts.
type SecurityAlertInput struct {
	ScopeID      string
	GenerationID string
	// Envelopes are the handler's loaded facts; only the three alert kinds
	// of this scope generation are projected.
	Envelopes []facts.Envelope
	// ResolveRepository maps an alert's provider repository identity to the
	// canonical Repository.id the FLAGS_REPOSITORY edge and
	// SecurityAlert.repository_id carry. Nil keeps the decoded repository_id
	// as both.
	ResolveRepository RepositoryResolver
}

// Repository resolution outcomes.
const (
	// RepositoryResolved names exactly one canonical repository.
	RepositoryResolved = "resolved"
	// RepositoryUnresolved names no canonical repository.
	RepositoryUnresolved = "unresolved"
	// RepositoryAmbiguous names more than one canonical repository.
	RepositoryAmbiguous = "ambiguous"
)

// RepositoryResolution is one provider repository's canonical identity.
// RepositoryID is set only when Outcome is RepositoryResolved.
type RepositoryResolution struct {
	RepositoryID string
	Outcome      string
}

// RepositoryResolver resolves an alert's decoded repository_id and optional
// repository_name to the canonical repository. It must fail closed: two
// candidate repositories are ambiguous, never a pick.
type RepositoryResolver func(repositoryID, repositoryName string) RepositoryResolution

// SecurityAlertFactKinds are the kinds BuildSecurityAlertGraph reads.
func SecurityAlertFactKinds() []string {
	return []string{
		facts.SecurityAlertRepositoryAlertFactKind,
		facts.SecurityAlertCodeScanningAlertFactKind,
		facts.SecurityAlertSecretScanningAlertFactKind,
	}
}

// SecurityAlertNodeID is the SecurityAlert node identity.
func SecurityAlertNodeID(kind, provider, repositoryID, alertKey string) string {
	return "security_alert:" + kind + ":" + strings.TrimSpace(provider) + ":" + strings.TrimSpace(repositoryID) + ":" + strings.TrimSpace(alertKey)
}

type alertFact struct {
	kind, provider, repositoryID, key string
	repositoryName                    string
	props                             map[string]any
	advisories                        []string
}

// BuildSecurityAlertGraph builds metadata-only SecurityAlert nodes. Each owns
// a FLAGS_REPOSITORY edge to its Repository and, for a dependency alert, a
// REFERENCES_ADVISORY edge to the AdvisoryGroup of each exact CVE id it names
// (or, when it names no CVE, each GHSA id): the id rule the advisory group
// projection keys its nodes by.
//
// Properties are copied by name from the typed contracts and never include a
// summary, description, message, snippet, or raw secret. Fail closed: two
// facts for one alert at the same fence that disagree on the advisory set
// drop every REFERENCES_ADVISORY edge of that alert, and two that resolve to
// different repositories drop FLAGS_REPOSITORY and keep the provider id on
// repository_id.
func BuildSecurityAlertGraph(in SecurityAlertInput) (Write, BuildStats) {
	write := Write{Family: FamilySecurityAlert, ScopeID: in.ScopeID, GenerationID: in.GenerationID}
	var stats BuildStats
	nodes := map[string]*candidate{}
	for _, env := range ownEnvelopes(in.Envelopes, in.ScopeID, in.GenerationID, SecurityAlertFactKinds()...) {
		// An undecodable live fact returns the zero alertFact, whose blank
		// identity fails this check.
		alert := decodeAlert(env)
		if alert.repositoryID == "" || alert.key == "" || alert.provider == "" {
			stats.UndecodableSkipped++
			continue
		}
		anchor, skip := alert.repositoryID, ""
		if in.ResolveRepository != nil && !env.IsTombstone {
			anchor, skip = resolveAlertRepository(in.ResolveRepository, alert)
		}
		alert.props["alert_kind"] = alert.kind
		alert.props["provider"] = alert.provider
		alert.props["provider_repository_id"] = alert.repositoryID
		alert.props["repository_id"] = payloadcore.FirstNonBlank(anchor, alert.repositoryID)
		// The node identity stays on the provider repository id: a
		// tombstone deletes the node its live fact wrote whatever the
		// resolver says, and a resolution change only resyncs properties
		// and the FLAGS_REPOSITORY edge.
		merge(nodes, env, Node{
			Label: LabelSecurityAlert, ID: SecurityAlertNodeID(alert.kind, alert.provider, alert.repositoryID, alert.key),
			Fence: FenceOf(env), Properties: alert.props,
		}, map[string]string{AnchorRepository: anchor, anchorAdvisories: strings.Join(alert.advisories, "\x00")},
			map[string]string{AnchorRepository: skip})
	}
	write.Nodes, write.Deletions = finish(nodes, &stats, func(c *candidate) []Edge {
		var edges []Edge
		if c.conflicts[AnchorRepository] {
			// Equal-fence facts resolved to different repositories: keep
			// the provider id, never the first fact's canonical id.
			c.node.Properties["repository_id"] = c.node.Properties["provider_repository_id"]
		} else if repo := c.anchors[AnchorRepository]; repo != "" {
			edges = append(edges, Edge{Type: RelFlagsRepository, TargetLabel: AnchorRepository, TargetKey: repo})
		}
		if c.conflicts[anchorAdvisories] || c.anchors[anchorAdvisories] == "" {
			return edges
		}
		for _, id := range strings.Split(c.anchors[anchorAdvisories], "\x00") {
			edges = append(edges, Edge{Type: RelReferencesAdvisory, TargetLabel: AnchorAdvisoryGroup, TargetKey: id})
		}
		return edges
	})
	return write, stats
}

// resolveAlertRepository returns the alert's canonical repository anchor,
// or "" and the skip outcome (RepositoryAmbiguous or RepositoryUnresolved)
// when the resolver names more than one or none. The anchor is never
// guessed; finish counts the skip once per alert node, after the newest
// fence wins and same-fence conflicts are found.
func resolveAlertRepository(resolve RepositoryResolver, alert alertFact) (string, string) {
	res := resolve(alert.repositoryID, alert.repositoryName)
	switch {
	case res.Outcome == RepositoryResolved && strings.TrimSpace(res.RepositoryID) != "":
		return strings.TrimSpace(res.RepositoryID), ""
	case res.Outcome == RepositoryAmbiguous:
		return "", RepositoryAmbiguous
	default:
		return "", RepositoryUnresolved
	}
}

// decodeAlert decodes one alert fact. A live fact that fails decode returns
// the zero alertFact; a tombstone that fails decode keeps only the identity
// its raw payload names.
func decodeAlert(env facts.Envelope) alertFact {
	var (
		alert alertFact
		err   error
	)
	switch env.FactKind {
	case facts.SecurityAlertRepositoryAlertFactKind:
		alert, err = dependencyAlert(env)
	case facts.SecurityAlertCodeScanningAlertFactKind:
		alert, err = codeScanningAlert(env)
	default:
		alert, err = secretScanningAlert(env)
	}
	if err == nil {
		return alert
	}
	if !env.IsTombstone {
		return alertFact{}
	}
	// A tombstone only needs its identity.
	kind := AlertKindSecretScanning
	switch env.FactKind {
	case facts.SecurityAlertRepositoryAlertFactKind:
		kind = AlertKindDependency
	case facts.SecurityAlertCodeScanningAlertFactKind:
		kind = AlertKindCodeScanning
	}
	return alertFact{
		kind:         kind,
		provider:     payloadcore.FirstNonBlank(payloadcore.PayloadStr(env.Payload, "provider"), env.SourceRef.SourceSystem),
		repositoryID: payloadcore.PayloadStr(env.Payload, "repository_id"),
		key:          payloadcore.FirstNonBlank(payloadcore.PayloadStr(env.Payload, "provider_alert_id"), payloadAlertNumber(env.Payload), env.StableFactKey),
		props:        map[string]any{},
	}
}

// payloadAlertNumber reads a tombstone's raw provider_alert_number as the
// base-10 text the live path's strconv.FormatInt(*number, 10) produces, so
// the tombstone deletes the node the live fact wrote. A JSONB number decodes
// to float64 (or json.Number), which fmt.Sprint renders as 1e+06 from one
// million up. An in-process payload may carry int or int64. A value that is
// not an exact int64 yields "": the live typed decode rejects it too, so no
// live node carries it.
func payloadAlertNumber(payload map[string]any) string {
	var (
		number int64
		err    error
	)
	switch v := payload["provider_alert_number"].(type) {
	case float64:
		// 2^63 is exactly representable; every float64 below it that is
		// integral converts to int64 without loss.
		if v != math.Trunc(v) || v < math.MinInt64 || v >= math.MaxInt64 {
			return ""
		}
		number = int64(v)
	case json.Number:
		number, err = v.Int64()
	case string:
		number, err = strconv.ParseInt(strings.TrimSpace(v), 10, 64)
	case int:
		number = int64(v)
	case int64:
		number = v
	default:
		return ""
	}
	if err != nil {
		return ""
	}
	return strconv.FormatInt(number, 10)
}

// alertKey is the provider alert id, else the provider alert number, else
// the collector's stable fact key: the read-model key rule.
func alertKey(env facts.Envelope, id *string, number *int64) string {
	numberText := ""
	if number != nil {
		numberText = strconv.FormatInt(*number, 10)
	}
	return payloadcore.FirstNonBlank(trimmed(id), numberText, env.StableFactKey)
}

func dependencyAlert(env facts.Envelope) (alertFact, error) {
	a, err := schemadecode.DecodeSecurityAlertRepositoryAlert(env)
	if err != nil {
		return alertFact{}, err
	}
	cves, ghsas := advisoryReferences(a.CVEID, a.CVEIDs, a.GHSAID, a.GHSAIDs)
	refs := cves
	if len(refs) == 0 {
		refs = ghsas
	}
	return alertFact{
		kind: AlertKindDependency, provider: payloadcore.FirstNonBlank(trimmed(a.Provider), env.SourceRef.SourceSystem),
		repositoryID: strings.TrimSpace(a.RepositoryID), key: alertKey(env, a.ProviderAlertID, a.ProviderAlertNumber),
		repositoryName: trimmed(a.RepositoryName),
		advisories:     refs,
		props: map[string]any{
			"provider_alert_id": optional(a.ProviderAlertID), "provider_alert_number": optionalInt(a.ProviderAlertNumber),
			"state": optional(a.ProviderState), "severity": optional(a.Severity), "package_id": optional(a.PackageID),
			"package_name": optional(a.PackageName), "ecosystem": optional(a.Ecosystem),
			"manifest_path": optional(a.ManifestPath), "dependency_scope": optional(a.DependencyScope),
			"vulnerable_range": optional(a.VulnerableRange), "patched_version": optional(a.PatchedVersion),
			"cve_ids": listOrNil(cves), "ghsa_ids": listOrNil(ghsas), "source_url": optional(a.SourceURL),
			"created_at": optional(a.CreatedAt), "updated_at": optional(a.UpdatedAt),
			"fixed_at": optional(a.FixedAt), "dismissed_at": optional(a.DismissedAt),
		},
	}, nil
}

func codeScanningAlert(env facts.Envelope) (alertFact, error) {
	a, err := schemadecode.DecodeSecurityAlertCodeScanningAlert(env)
	if err != nil {
		return alertFact{}, err
	}
	return alertFact{
		kind: AlertKindCodeScanning, provider: payloadcore.FirstNonBlank(trimmed(a.Provider), env.SourceRef.SourceSystem),
		repositoryID: strings.TrimSpace(a.RepositoryID), key: alertKey(env, a.ProviderAlertID, a.ProviderAlertNumber),
		repositoryName: trimmed(a.RepositoryName),
		props: map[string]any{
			"provider_alert_id": optional(a.ProviderAlertID), "provider_alert_number": optionalInt(a.ProviderAlertNumber),
			"state": optional(a.ProviderState), "severity": optional(a.Severity), "rule_id": nonBlank(a.RuleID),
			"rule_name": optional(a.RuleName), "rule_severity": optional(a.RuleSeverity), "cwes": listOrNil(uniqueSorted(a.CWEs)),
			"tool_name": optional(a.ToolName), "tool_version": optional(a.ToolVersion), "category": optional(a.Category),
			"dismissed_reason": optional(a.DismissedReason), "file_path": optional(a.FilePath),
			"start_line": optionalInt(a.StartLine), "end_line": optionalInt(a.EndLine), "commit_sha": optional(a.CommitSHA),
			"ref": optional(a.Ref), "source_url": optional(a.SourceURL),
			"created_at": optional(a.CreatedAt), "updated_at": optional(a.UpdatedAt),
			"fixed_at": optional(a.FixedAt), "dismissed_at": optional(a.DismissedAt),
		},
	}, nil
}

// secretScanningAlert copies only metadata, by name. The typed contract has
// no secret value, snippet, or comment field, and a schema 1.x payload that
// carries any undeclared key fails decode; the writer's per-label property
// allowlist is the final fence.
func secretScanningAlert(env facts.Envelope) (alertFact, error) {
	a, err := schemadecode.DecodeSecurityAlertSecretScanningAlert(env)
	if err != nil {
		return alertFact{}, err
	}
	return alertFact{
		kind: AlertKindSecretScanning, provider: payloadcore.FirstNonBlank(trimmed(a.Provider), env.SourceRef.SourceSystem),
		repositoryID: strings.TrimSpace(a.RepositoryID), key: alertKey(env, a.ProviderAlertID, a.ProviderAlertNumber),
		repositoryName: trimmed(a.RepositoryName),
		props: map[string]any{
			"provider_alert_id": optional(a.ProviderAlertID), "provider_alert_number": optionalInt(a.ProviderAlertNumber),
			"state": optional(a.ProviderState), "secret_type": nonBlank(a.SecretType),
			"secret_type_display_name": optional(a.SecretTypeDisplayName), "validity": optional(a.Validity),
			"resolution": optional(a.Resolution), "push_protection_bypassed": optionalBool(a.PushProtectionBypassed),
			"publicly_leaked": optionalBool(a.PubliclyLeaked), "multi_repo": optionalBool(a.MultiRepo),
			"location_type": optional(a.LocationType), "file_path": optional(a.FilePath),
			"start_line": optionalInt(a.StartLine), "end_line": optionalInt(a.EndLine), "commit_sha": optional(a.CommitSHA),
			"source_url": optional(a.SourceURL), "created_at": optional(a.CreatedAt), "updated_at": optional(a.UpdatedAt),
			"resolved_at": optional(a.ResolvedAt),
		},
	}, nil
}

// advisoryReferences returns the alert's canonical CVE ids (upper-cased, CVE-
// prefixed) and its GHSA ids, each sorted and deduplicated.
func advisoryReferences(cveID *string, cveIDs []string, ghsaID *string, ghsaIDs []string) ([]string, []string) {
	var cves, ghsas []string
	for _, raw := range append([]string{trimmed(cveID)}, cveIDs...) {
		if v := strings.ToUpper(strings.TrimSpace(raw)); strings.HasPrefix(v, "CVE-") && len(v) > len("CVE-") {
			cves = append(cves, v)
		}
	}
	for _, raw := range append([]string{trimmed(ghsaID)}, ghsaIDs...) {
		if v := strings.TrimSpace(raw); strings.HasPrefix(strings.ToUpper(v), "GHSA-") && len(v) > len("GHSA-") {
			ghsas = append(ghsas, v)
		}
	}
	return uniqueSorted(cves), uniqueSorted(ghsas)
}

func listOrNil(values []string) any {
	if len(values) == 0 {
		return nil
	}
	return values
}
