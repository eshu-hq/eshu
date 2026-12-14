// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package deployment

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

// impactAnchorLabels is the ordered label set the by-id impact reads anchor on,
// derived from impactAnchorLabelDisjunction. A `MATCH (n:A|B|C) WHERE n.id = $id`
// disjunction anchor matches zero rows on the pinned NornicDB build, so callers
// resolve a by-id node with a per-label inline-property anchor instead (#5286).
// impactAnchorLabels appends ContainerImage and DNSRecord for
// trace_resource_to_code / entity-map anchor resolution while leaving
// ImpactAnchorLabelDisjunction unchanged so NornicDB infra/relationships
// statements stay byte-identical (#12222, #12461).
var impactAnchorLabels = append(strings.Split(impactAnchorLabelDisjunction, "|"), "ContainerImage", "DNSRecord", "Package", "SBOMDocument", "AdvisoryGroup", "WorkItem", "DocumentationDocument", "SecretsIAMVaultAuthRole", "SecretsIAMVaultPolicy", "SecretsIAMSecretMetadataPath")

// uidAnchoredImpactLabels lists anchor labels whose canonical graph identity is
// a <label>_uid_unique constraint rather than an indexed id property. Anchoring
// traversals on `{uid: $id}` gives Neo4j a NodeUniqueIndexSeek instead of a
// label scan (#12428, #12461).
var uidAnchoredImpactLabels = map[string]struct{}{
	"CloudResource":                {},
	"ContainerImage":               {},
	"DataAsset":                    {},
	"DNSRecord":                    {},
	"DocumentationDocument":        {},
	"KubernetesWorkload":           {},
	"Package":                      {},
	"SecretsIAMSecretMetadataPath": {},
	"SecretsIAMVaultAuthRole":      {},
	"SecretsIAMVaultPolicy":        {},
	"TerraformModule":              {},
	"TerraformOutput":              {},
	"TerraformResource":            {},
	"TerraformStateResource":       {},
	"WorkItem":                     {},
}

// ResolvedImpactAnchor is a by-id node resolved to its canonical label.
//
// Exported because the impact package resolves anchors through the path-probe
// backend (#6060 lane B2). Field writes happen only in this package; readers
// use the exported fields and Pattern.
type ResolvedImpactAnchor struct {
	ID     string
	Name   string
	Label  string
	Labels []string
	// UID and RepoID are the anchor's uid and repo_id properties (empty when
	// the node carries none). The scoped impact reads judge the anchor's
	// ownership from them before any traversal (#5167).
	UID    string
	RepoID string
}

// Pattern returns the single-label inline-property start pattern for the
// resolved node, e.g. `(start:CloudResource {uid: $id})`. The variable name and
// the id parameter name are caller-supplied so the pattern can fold into a
// single-clause traversal. Callers bind AnchorValue to idParam; the two stay
// in lockstep so the pattern property and the bound value cannot drift.
//
// Labels backed by a uid uniqueness constraint (CloudResource, ContainerImage,
// TerraformStateResource, TerraformResource, TerraformModule, TerraformOutput,
// KubernetesWorkload, DataAsset, DNSRecord) anchor on uid whenever a uid is
// present (#12428, #12461). Their id property has no Neo4j index, so `{id: $id}`
// plans a full label scan and lets Neo4j seed a scoped traversal backwards from
// the granted Repository side. Labels keyed by an id uniqueness constraint
// (Repository, Workload, WorkloadInstance, Platform, Endpoint, CloudAction,
// EvidenceArtifact) and nodes carrying no uid keep the id anchor.
func (a ResolvedImpactAnchor) Pattern(variable, idParam string) string {
	if a.Label == "DNSRecord" || a.anchorsOnUID() {
		return fmt.Sprintf("(%s:%s {uid: $%s})", variable, a.Label, idParam)
	}
	return fmt.Sprintf("(%s:%s {id: $%s})", variable, a.Label, idParam)
}

// AnchorValue returns the value to bind to the id parameter Pattern names: the
// uid for a uid-anchored node, otherwise the resolved id (DNSRecord resolution
// already sets ID to the record uid).
func (a ResolvedImpactAnchor) AnchorValue() string {
	if a.anchorsOnUID() {
		return a.UID
	}
	return a.ID
}

// anchorsOnUID reports whether Pattern anchors this node on a uid uniqueness
// constraint.
func (a ResolvedImpactAnchor) anchorsOnUID() bool {
	if a.UID == "" {
		return false
	}
	_, ok := uidAnchoredImpactLabels[a.Label]
	return ok
}

// SamePhysicalNode reports when both resolutions can bind one graph node.
// The per-label resolver may choose different rows for a multi-label node;
// matching uid (for uid-constrained labels) or id plus any shared label
// identifies it because canonical keys are unique within each anchor label.
// Impact's dependency-path handler uses this check before shortestPath, which
// rejects equal endpoints on Neo4j.
func (a ResolvedImpactAnchor) SamePhysicalNode(other ResolvedImpactAnchor) bool {
	if a.hasLabel("DNSRecord") && other.hasLabel("DNSRecord") {
		aKey, oKey := a.UID, other.UID
		if aKey == "" {
			aKey = a.ID
		}
		if oKey == "" {
			oKey = other.ID
		}
		return aKey != "" && aKey == oKey
	}
	if a.UID != "" && other.UID != "" {
		for label := range uidAnchoredImpactLabels {
			if label == "DNSRecord" {
				continue
			}
			if a.hasLabel(label) && other.hasLabel(label) {
				return a.UID == other.UID
			}
		}
	}
	if a.ID == "" || a.ID != other.ID {
		return false
	}
	if a.Label == other.Label {
		return true
	}
	for _, label := range a.Labels {
		if slices.Contains(other.Labels, label) {
			return true
		}
	}
	return false
}

func (a ResolvedImpactAnchor) hasLabel(label string) bool {
	return a.Label == label || slices.Contains(a.Labels, label)
}

// ImpactRelProvenance is one relationship's provenance decoded from a
// relationships(path) element (used by the by-id impact reads, #5286). The
// driver-typed decoding lives in package query (neo4j.go), which is the only
// non-test code allowed to import the graph driver; this plain struct crosses
// the package boundary so the impact family can shape hops without naming
// driver types. See #6060.
type ImpactRelProvenance struct {
	RelType    string
	Confidence float64
	HasConf    bool
	Reason     string
}

// ImpactNodeIdentity is the id/name of a nodes(path) element. Same boundary
// rationale as ImpactRelProvenance. See #6060.
type ImpactNodeIdentity struct {
	ID   string
	Name string
	// UID, RepoID, and Labels feed the #5167 scoped ownership check
	// (impact/ownership); hop shaping reads only ID and Name.
	UID string
	// RepoID is the repository ownership signal used by scoped path checks.
	RepoID string
	// Labels identify the canonical graph labels for this path node.
	Labels []string
	// ResourceType is the CloudResource type, when present.
	ResourceType string
	// DataType is the legacy CloudResource type fallback, when present.
	DataType string
}

// impactAnchorResolveCypher builds the CALL{UNION} that resolves a node to its
// canonical label and id from a caller-supplied identifier using only indexed
// label-property seeks (#12461) plus Repository.name for human repository names.
// Each branch bounds its own output with LIMIT 1 so broad selectors never
// materialize unbounded scans before the outer LIMIT 1.
func impactAnchorResolveCypher(idParam string) string {
	return impactAnchorResolveUnion(idParam, "1") + "\nRETURN label, id, name, labels, uid, repo_id\nLIMIT 1"
}

type impactAnchorBranchSpec struct {
	props        []string
	where        string
	returnClause string
}

func impactAnchorBranchSpecForLabel(label string) impactAnchorBranchSpec {
	switch label {
	case "CloudResource":
		return impactAnchorBranchSpec{
			props:        []string{"uid", "arn", "resource_id", "name"},
			where:        " WHERE coalesce(n.resource_type, '') <> 'aws_appsync_api_key' AND coalesce(n.data_type, '') <> 'aws_appsync_api_key'",
			returnClause: "coalesce(n.id, n.uid, '') AS id, coalesce(n.name, '') AS name, labels(n) AS labels, n.uid AS uid, coalesce(n.repo_id, n.owning_repo_id, '') AS repo_id",
		}
	case "ContainerImage":
		return impactAnchorBranchSpec{
			props:        []string{"uid", "digest"},
			returnClause: "coalesce(n.id, n.uid, '') AS id, coalesce(n.name, n.digest, '') AS name, labels(n) AS labels, n.uid AS uid, coalesce(n.repo_id, '') AS repo_id",
		}
	case "Package":
		return impactAnchorBranchSpec{
			props:        []string{"uid", "normalized_name"},
			returnClause: "coalesce(n.id, n.uid, '') AS id, coalesce(n.name, n.normalized_name, n.uid, '') AS name, labels(n) AS labels, n.uid AS uid, coalesce(n.repo_id, '') AS repo_id",
		}
	case "SBOMDocument":
		return impactAnchorBranchSpec{
			props:        []string{"id"},
			returnClause: "n.id AS id, coalesce(n.name, n.document_digest, n.id, '') AS name, labels(n) AS labels, n.uid AS uid, coalesce(n.repo_id, '') AS repo_id",
		}
	case "AdvisoryGroup":
		return impactAnchorBranchSpec{
			props:        []string{"id"},
			returnClause: "n.id AS id, coalesce(n.cve_id, n.id, '') AS name, labels(n) AS labels, n.uid AS uid, coalesce(n.repo_id, '') AS repo_id",
		}
	case "WorkItem":
		return impactAnchorBranchSpec{
			props:        []string{"uid", "work_item_key"},
			returnClause: "coalesce(n.uid, n.id, '') AS id, coalesce(n.work_item_key, n.summary, '') AS name, labels(n) AS labels, n.uid AS uid, '' AS repo_id",
		}
	case "DocumentationDocument":
		return impactAnchorBranchSpec{
			props:        []string{"uid", "source_url"},
			returnClause: "coalesce(n.uid, n.id, '') AS id, coalesce(n.title, n.document_id, '') AS name, labels(n) AS labels, n.uid AS uid, '' AS repo_id",
		}
	case "SecretsIAMVaultAuthRole", "SecretsIAMVaultPolicy", "SecretsIAMSecretMetadataPath":
		return impactAnchorBranchSpec{
			props:        []string{"uid"},
			returnClause: "coalesce(n.uid, n.id, '') AS id, coalesce(n.uid, '') AS name, labels(n) AS labels, n.uid AS uid, '' AS repo_id",
		}
	case "TerraformStateResource":
		return impactAnchorBranchSpec{
			props:        []string{"uid", "address", "name"},
			returnClause: "coalesce(n.id, n.uid, '') AS id, coalesce(n.name, n.address, '') AS name, labels(n) AS labels, n.uid AS uid, coalesce(n.repo_id, '') AS repo_id",
		}
	case "TerraformResource":
		return impactAnchorBranchSpec{
			props:        []string{"uid", "name"},
			returnClause: "coalesce(n.id, n.uid, '') AS id, coalesce(n.name, '') AS name, labels(n) AS labels, n.uid AS uid, coalesce(n.repo_id, '') AS repo_id",
		}
	case "TerraformModule", "TerraformOutput", "KubernetesWorkload", "DataAsset":
		return impactAnchorBranchSpec{
			props:        []string{"uid"},
			returnClause: "coalesce(n.id, n.uid, '') AS id, coalesce(n.name, '') AS name, labels(n) AS labels, n.uid AS uid, coalesce(n.repo_id, '') AS repo_id",
		}
	case "Repository", "Workload":
		return impactAnchorBranchSpec{
			props:        []string{"id", "name"},
			returnClause: "n.id AS id, n.name AS name, labels(n) AS labels, n.uid AS uid, n.repo_id AS repo_id",
		}
	default:
		return impactAnchorBranchSpec{
			props:        []string{"id"},
			returnClause: "n.id AS id, n.name AS name, labels(n) AS labels, n.uid AS uid, n.repo_id AS repo_id",
		}
	}
}

// impactAnchorResolveUnion is the per-label indexed CALL{UNION} both anchor
// resolvers wrap. Every high-cardinality label seeks only schema-indexed
// properties (schema_tables.go / schema_tables_indexes.go), and each branch
// applies branchLimit so broad bare selectors stay bounded before UNION merge.
func impactAnchorResolveUnion(idParam, branchLimit string) string {
	limitClause := ""
	if branchLimit != "" {
		limitClause = " LIMIT " + branchLimit
	}
	branches := make([]string, 0, len(impactAnchorLabels)*2+6)
	for _, label := range impactAnchorLabels {
		if label == "DNSRecord" {
			const dnsReturn = "'DNSRecord' AS label, coalesce(n.uid, n.id, '') AS id, coalesce(n.record_name, n.name, '') AS name, labels(n) AS labels, n.uid AS uid, coalesce(n.repo_id, n.owning_repo_id, '') AS repo_id"
			for _, prop := range []string{"uid", "record_name"} {
				branches = append(branches, fmt.Sprintf(
					"MATCH (n:DNSRecord {%s: $%s}) RETURN %s%s",
					prop, idParam, dnsReturn, limitClause))
			}
			branches = append(branches, fmt.Sprintf(
				"MATCH (n:DNSRecord {normalized_record_name: $%s_normalized}) RETURN %s%s",
				idParam, dnsReturn, limitClause))
			continue
		}
		spec := impactAnchorBranchSpecForLabel(label)
		for _, prop := range spec.props {
			branches = append(branches, fmt.Sprintf(
				"MATCH (n:%s {%s: $%s})%s RETURN '%s' AS label, %s%s",
				label, prop, idParam, spec.where, label, spec.returnClause, limitClause))
		}
	}
	return "CALL {\n" + strings.Join(branches, "\nUNION\n") + "\n}"
}

// ImpactAnchorCandidateLimit caps the anchor candidates a caller's identifier
// resolves to (#5167, #12461). Scoped callers filter out ungranted candidates
// before judging uniqueness, and trace_resource_to_code fails closed with 409
// when more than one visible candidate matches.
const ImpactAnchorCandidateLimit = 32

// impactAnchorCandidatesCypher is the candidate-list form of
// impactAnchorResolveCypher: the same indexed union, bounded per branch and
// ordered by (id, label) on the RETURN clause capped at $candidate_limit.
func impactAnchorCandidatesCypher(idParam string) string {
	return impactAnchorResolveUnion(idParam, "$candidate_limit") +
		"\nRETURN label, id, name, labels, uid, repo_id\nORDER BY id, label\nLIMIT $candidate_limit"
}

// ImpactRepoPathCypher is the trace-resource-to-code traversal from a resolved
// start node to Repository nodes. %s is the resolved single-label inline-property
// start pattern (anchored on the resolved canonical id, which is indexed) and %d
// is the max traversal depth. It projects the raw relationships(path) list,
// unwound into per-hop provenance in Go.
//
// Exported because the impact package formats this traversal for its by-id
// reads (#6060 lane B2).
const ImpactRepoPathCypher = `MATCH path = %s-[*1..%d]->(repo:Repository)
RETURN repo.id AS repo_id, repo.name AS repo_name, length(path) AS depth, relationships(path) AS rels
ORDER BY depth, repo_name, repo_id
LIMIT $limit`

// ImpactScopedRepoPathCypher is the scoped-caller form of ImpactRepoPathCypher
// (#5167, the proven P1 shape). The terminal Repository binds to the caller's
// grant in the anchoring MATCH's WHERE, before ORDER BY and LIMIT, so the page
// holds only granted terminals. It also projects the raw nodes(path) list as
// ns: predicates over nodes(path) do not filter on the pinned NornicDB build,
// so the interior nodes are judged in Go (impact/ownership) over the bounded
// page. ORDER BY and LIMIT stay on the RETURN clause; a WITH ... ORDER BY ...
// LIMIT ... RETURN form drops the ORDER BY on this build.
const ImpactScopedRepoPathCypher = `MATCH path = %s-[*1..%d]->(repo:Repository)
WHERE (repo.id IN $allowed_repository_ids OR repo.id IN $allowed_scope_ids)
RETURN repo.id AS repo_id, repo.name AS repo_name, length(path) AS depth, nodes(path) AS ns, relationships(path) AS rels
ORDER BY depth, repo_name, repo_id
LIMIT $limit`

// ResolveImpactAnchorNode resolves a by-id node to its canonical label so a
// caller can anchor a single-label inline-property traversal. It returns nil when
// no anchor-label node carries the id.
//
// Exported because the impact package resolves anchors through the path-probe
// backend (#6060 lane B2). It names only the GraphQuery port and row decoders,
// never driver types.
func ResolveImpactAnchorNode(ctx context.Context, reader querycontract.GraphQuery, idParam, id string) (*ResolvedImpactAnchor, error) {
	row, err := reader.RunSingle(ctx, impactAnchorResolveCypher(idParam), map[string]any{
		idParam:                 id,
		idParam + "_normalized": strings.ToLower(strings.TrimSuffix(strings.TrimSpace(id), ".")),
	})
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, nil
	}
	label := querycontract.StringVal(row, "label")
	if label == "" {
		return nil, nil
	}
	uid := querycontract.StringVal(row, "uid")
	resolvedID := querycontract.FirstNonEmptyString(querycontract.StringVal(row, "id"), uid)
	return &ResolvedImpactAnchor{
		ID:     resolvedID,
		Name:   querycontract.StringVal(row, "name"),
		Label:  label,
		Labels: querycontract.StringSliceVal(row, "labels"),
		UID:    uid,
		RepoID: querycontract.StringVal(row, "repo_id"),
	}, nil
}

// ResolveImpactAnchorCandidates resolves an identifier (id, uid, arn,
// resource_id, digest, address, record_name, or name) to every anchor-label
// node carrying it, up to ImpactAnchorCandidateLimit, sorted by (id, label)
// and deduplicated by physical node identity (a multi-label node matches one
// branch per label; its first label in that order is kept). It returns nil
// when nothing carries the identifier.
func ResolveImpactAnchorCandidates(ctx context.Context, reader querycontract.GraphQuery, idParam, id string) ([]ResolvedImpactAnchor, error) {
	rows, err := reader.Run(ctx, impactAnchorCandidatesCypher(idParam), map[string]any{
		idParam:                 id,
		idParam + "_normalized": strings.ToLower(strings.TrimSuffix(strings.TrimSpace(id), ".")),
		"candidate_limit":       ImpactAnchorCandidateLimit,
	})
	if err != nil {
		return nil, err
	}
	candidates := make([]ResolvedImpactAnchor, 0, len(rows))
	for _, row := range rows {
		label := querycontract.StringVal(row, "label")
		if label == "" {
			continue
		}
		uid := querycontract.StringVal(row, "uid")
		resolvedID := querycontract.FirstNonEmptyString(querycontract.StringVal(row, "id"), uid)
		candidates = append(candidates, ResolvedImpactAnchor{
			ID:     resolvedID,
			Name:   querycontract.StringVal(row, "name"),
			Label:  label,
			Labels: querycontract.StringSliceVal(row, "labels"),
			UID:    uid,
			RepoID: querycontract.StringVal(row, "repo_id"),
		})
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		if candidates[i].ID != candidates[j].ID {
			return candidates[i].ID < candidates[j].ID
		}
		return candidates[i].Label < candidates[j].Label
	})
	out := make([]ResolvedImpactAnchor, 0, len(candidates))
	for _, candidate := range candidates {
		if slices.ContainsFunc(out, func(existing ResolvedImpactAnchor) bool {
			return existing.SamePhysicalNode(candidate)
		}) {
			continue
		}
		out = append(out, candidate)
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

// ImpactTraceHops builds the trace-resource-to-code hop provenance ({type,
// confidence, reason}) from decoded per-edge provenance. The driver-typed
// decoding runs in package query; this shaper takes the plain decoded slice
// so no driver import crosses the package boundary. See #6060.
func ImpactTraceHops(rels []ImpactRelProvenance) []map[string]any {
	hops := make([]map[string]any, 0, len(rels))
	for _, rel := range rels {
		hop := map[string]any{"type": rel.RelType}
		if rel.HasConf {
			hop["confidence"] = rel.Confidence
		}
		if rel.Reason != "" {
			hop["reason"] = rel.Reason
		}
		hops = append(hops, hop)
	}
	return hops
}

// ImpactDependencyHops builds the explain-dependency-path hop provenance
// ({from_id, from_name, to_id, to_name, type, confidence, reason}) by zipping
// decoded nodes(path) identities with decoded relationships(path) provenance.
// The from/to endpoints follow the path traversal order (source toward
// target); rels[i] connects nodes[i] and nodes[i+1]. Same boundary rationale
// as ImpactTraceHops. See #6060.
func ImpactDependencyHops(nodes []ImpactNodeIdentity, rels []ImpactRelProvenance) []map[string]any {
	hops := make([]map[string]any, 0, len(rels))
	for i, rel := range rels {
		hop := map[string]any{"type": rel.RelType}
		if i < len(nodes) {
			hop["from_id"] = nodes[i].ID
			hop["from_name"] = nodes[i].Name
		}
		if i+1 < len(nodes) {
			hop["to_id"] = nodes[i+1].ID
			hop["to_name"] = nodes[i+1].Name
		}
		if rel.HasConf {
			hop["confidence"] = rel.Confidence
		}
		if rel.Reason != "" {
			hop["reason"] = rel.Reason
		}
		hops = append(hops, hop)
	}
	return hops
}
