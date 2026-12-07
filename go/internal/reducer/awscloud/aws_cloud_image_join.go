// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package awscloud

import (
	"sort"
	"strings"

	awsv1 "github.com/eshu-hq/eshu-sdk/factschema/aws/v1"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/graph/edgetype"
	ociregistry "github.com/eshu-hq/eshu/go/internal/oci/registry"
	"github.com/eshu-hq/eshu/go/internal/reducer/cloudjoin"
	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
	"github.com/eshu-hq/eshu/go/internal/reducer/schemadecode"
)

// lambdaFunctionUsesImageRelationshipType and
// ecsTaskDefinitionUsesImageRelationshipType are the two "uses image"
// aws_relationship verbs issue #5450 disposes of. They duplicate
// catalog.RelationshipLambdaFunctionUsesImage /
// RelationshipECSTaskDefinitionUsesImage (go/internal/collector/awscloud/
// catalog/compute.go) as literals rather than importing the
// collector package: the reducer package does not depend on collector
// packages (package-boundary rule), and every other AWS relationship_type
// value the reducer reads already flows through as an opaque fact string
// (aws_relationship_join.go's resolveCloudResourceTarget never imports
// awscloud either).
const (
	lambdaFunctionUsesImageRelationshipType    = "lambda_function_uses_image"
	ecsTaskDefinitionUsesImageRelationshipType = "ecs_task_definition_uses_image"
)

// awsCloudImageEdgeSkipReason names why an otherwise-matched "uses image"
// relationship fact did not produce a CloudResource -> ContainerImage edge.
// These are POLICY dispositions (a deliberate #5472 EXACT-ONLY decision), not
// resolution failures — the bounded, honest tally the completion log surfaces.
type awsCloudImageEdgeSkipReason string

const (
	// awsCloudImageSkipTagOnlyPostgresOnly marks ecs_task_definition_uses_image
	// relationships: a task DEFINITION's container image is tag-only (no
	// digest — ecs/relationships.go's taskDefinitionImageRelationships never
	// carries one), so per #5472 EXACT-ONLY policy it stays Postgres-only
	// rather than resolving through container_image_identity's derived
	// tag-resolution (see the #5450 design decision recorded in this package's
	// doc comment).
	awsCloudImageSkipTagOnlyPostgresOnly awsCloudImageEdgeSkipReason = "tag_only_postgres_only_policy"
	// awsCloudImageSkipNoDigest marks a lambda_function_uses_image relationship
	// whose resolved_image_uri attribute is empty (a non-container-image
	// Lambda package, or a container-image function AWS has not yet resolved a
	// digest for): no exact digest reference exists to promote.
	awsCloudImageSkipNoDigest awsCloudImageEdgeSkipReason = "no_resolved_digest"
	// awsCloudImageSkipUnparseableRef marks a resolved_image_uri that is
	// present but does not parse as a registry/repository@sha256:digest
	// reference: the value is not a fabricable ContainerImage identity.
	awsCloudImageSkipUnparseableRef awsCloudImageEdgeSkipReason = "unparseable_digest_ref"
	// awsCloudImageSkipSourceUnresolved marks a relationship whose source
	// CloudResource endpoint did not resolve in this scope generation's join
	// index.
	awsCloudImageSkipSourceUnresolved awsCloudImageEdgeSkipReason = "source_unresolved"
	// awsCloudImageSkipTargetNotMaterialized marks a row whose ref parsed to a
	// well-formed exact digest reference but whose target :ContainerImage node
	// does not (yet) exist in the canonical graph — the OCI registry has not
	// scanned/materialized that digest. ExtractAWSCloudImageEdgeRows itself has
	// no graph access and cannot detect this; AWSCloudImageMaterializationHandler
	// applies this reclassification AFTER extraction via ContainerImageExistence,
	// moving the row out of tally.resolved before any metric or evidence reads
	// it (issue #5450 P1 follow-up: extraction previously counted a row
	// resolved purely from ref-parseability, over-reporting
	// eshu_dp_aws_cloud_image_edges_total / CanonicalWrites / edge_count for a
	// digest the two-MATCH-MERGE write would silently no-op on).
	awsCloudImageSkipTargetNotMaterialized awsCloudImageEdgeSkipReason = "target_not_materialized"
)

// awsCloudImageResolutionMode is the single resolution mode this domain's
// edge-projection counter and completion log use for a materialized edge: the
// two-MATCH-MERGE target is always an exact registry+repository@digest
// reference, never a derived or tag-resolved one.
const awsCloudImageResolutionMode = "container_image_digest"

// awsCloudImageEdgeTally is the bounded, honest accounting surface for the AWS
// cloud-image edge projection (mirrors awsRelationshipEdgeTally). resolved
// counts materialized edges; skipped counts every non-materializing "uses
// image" relationship fact keyed by its policy/resolution disposition, so an
// operator can distinguish "the tag-only ECS policy skip" from "the digest was
// unparseable" from "the source endpoint was not scanned" without a per-edge
// log line.
type awsCloudImageEdgeTally struct {
	resolved int
	skipped  map[awsCloudImageEdgeSkipReason]int
}

func newAWSCloudImageEdgeTally() awsCloudImageEdgeTally {
	return awsCloudImageEdgeTally{skipped: make(map[awsCloudImageEdgeSkipReason]int)}
}

func (t *awsCloudImageEdgeTally) totalSkipped() int {
	total := 0
	for _, count := range t.skipped {
		total += count
	}
	return total
}

// ExtractAWSCloudImageEdgeRows builds canonical CloudResource -> ContainerImage
// edge rows for the lambda_function_uses_image relationship (issue #5450) and
// digest-resolved aws_ecs_task container images (issue #12221).
// Unlike ExtractAWSRelationshipEdgeRows (CloudResource -> CloudResource), the
// target here is a :ContainerImage node whose uid is computed directly from
// the relationship's resolved_image_uri attribute (Lambda) or the normalized
// container image reference + image_digest (ECS task) — never resolved
// against the aws_resource join index, because a container image is not an
// aws_resource. Both endpoints are still validated only through a two-MATCH
// (see the writer): an unscanned ContainerImage produces a no-op, never a
// fabricated node.
//
// tally.resolved here counts REF-PARSEABILITY only — this function has no
// graph access, so it cannot know whether the target ContainerImage node
// actually exists. A row this function marks resolved may still turn out to
// be a graceful two-MATCH-MERGE no-op if the OCI registry never scanned that
// digest. Callers (AWSCloudImageMaterializationHandler.Handle) MUST run the
// returned rows through a target-existence check
// (ContainerImageExistenceLookup) and reclassify a miss as
// awsCloudImageSkipTargetNotMaterialized BEFORE treating tally.resolved /
// len(rows) as the materialized edge count for any metric or evidence
// surface (issue #5450 P1 follow-up).
//
// ecs_task_definition_uses_image relationship facts are recognized but always
// skipped with awsCloudImageSkipTagOnlyPostgresOnly (the #5472 EXACT-ONLY
// policy decision documented on that constant) — they never produce a row.
// Every other relationship_type is ignored (out of this domain's scope).
//
// Returned rows are deduplicated by (source_uid, target_uid) and sorted
// deterministically so the batched write is stable across retries and
// reprojections.
func ExtractAWSCloudImageEdgeRows(
	resourceEnvelopes []facts.Envelope,
	relationshipEnvelopes []facts.Envelope,
) ([]map[string]any, awsCloudImageEdgeTally, []factdecode.QuarantinedFact, error) {
	tally := newAWSCloudImageEdgeTally()
	if len(resourceEnvelopes) == 0 && len(relationshipEnvelopes) == 0 {
		return nil, tally, nil, nil
	}

	index, quarantined, err := cloudjoin.BuildCloudResourceJoinIndex(resourceEnvelopes)
	if err != nil {
		return nil, tally, nil, err
	}

	type edgeKey struct {
		source  string
		relType string
		target  string
	}
	seen := make(map[edgeKey]struct{}, len(relationshipEnvelopes)+len(resourceEnvelopes))
	rows := make([]map[string]any, 0, len(relationshipEnvelopes)+len(resourceEnvelopes))
	appendRow := func(sourceUID, relType, targetUID string) {
		key := edgeKey{source: sourceUID, relType: relType, target: targetUID}
		if _, dup := seen[key]; dup {
			return
		}
		seen[key] = struct{}{}
		tally.resolved++
		rows = append(rows, map[string]any{
			"source_uid":        sourceUID,
			"target_uid":        targetUID,
			"relationship_type": relType,
			"resolution_mode":   awsCloudImageResolutionMode,
		})
	}

	for _, env := range resourceEnvelopes {
		if env.FactKind != cloud.AWSResourceFactKind || env.IsTombstone {
			continue
		}
		resource, decodeErr := schemadecode.DecodeAWSResource(env)
		if decodeErr != nil {
			// BuildCloudResourceJoinIndex already partitioned/quarantined top-level
			// aws_resource decode failures on resourceEnvelopes.
			continue
		}
		if !isECSRunningTaskResourceType(resource.ResourceType) {
			continue
		}
		sourceUID, sourceOK := cloudjoin.ResolveSource(index, payloadcore.DerefString(resource.ARN), resource.ResourceID)
		if !sourceOK {
			tally.skipped[awsCloudImageSkipSourceUnresolved]++
			continue
		}
		taskAttrs, attrErr := awsv1.DecodeResourceECSTaskAttributes(resource)
		if attrErr != nil {
			quarantined = append(quarantined, factdecode.QuarantinedAttributeShapeFact(env, attrErr))
			continue
		}
		for _, container := range taskAttrs.Containers {
			targetUID, skipReason, ok := containerImageNodeUIDFromECSTaskContainer(container)
			if !ok {
				tally.skipped[skipReason]++
				continue
			}
			appendRow(sourceUID, string(edgetype.RunsImage), targetUID)
		}
	}

	for _, env := range relationshipEnvelopes {
		if env.FactKind != cloud.AWSRelationshipFactKind || env.IsTombstone {
			continue
		}
		relationship, err := schemadecode.DecodeAWSRelationship(env)
		if err != nil {
			q, ok, fatal := factdecode.PartitionDecodeFailures(env, err)
			if fatal != nil {
				return nil, tally, nil, fatal
			}
			if ok {
				quarantined = append(quarantined, q)
			}
			continue
		}

		switch relationship.RelationshipType {
		case ecsTaskDefinitionUsesImageRelationshipType:
			tally.skipped[awsCloudImageSkipTagOnlyPostgresOnly]++
			continue
		case lambdaFunctionUsesImageRelationshipType:
			// handled below
		default:
			continue
		}

		sourceARN := payloadcore.DerefString(relationship.SourceARN)
		sourceResourceID := relationship.SourceResourceID
		sourceUID, sourceOK := cloudjoin.ResolveSource(index, sourceARN, sourceResourceID)
		if !sourceOK {
			tally.skipped[awsCloudImageSkipSourceUnresolved]++
			continue
		}

		imageAttrs, err := awsv1.DecodeRelationshipLambdaFunctionUsesImageAttributes(relationship)
		if err != nil {
			quarantined = append(quarantined, factdecode.QuarantinedAttributeShapeFact(env, err))
			continue
		}
		if imageAttrs.ResolvedImageURI == "" {
			tally.skipped[awsCloudImageSkipNoDigest]++
			continue
		}

		targetUID, ok := containerImageNodeUIDFromDigestRef(imageAttrs.ResolvedImageURI)
		if !ok {
			tally.skipped[awsCloudImageSkipUnparseableRef]++
			continue
		}

		appendRow(sourceUID, relationship.RelationshipType, targetUID)
	}

	if len(rows) == 0 {
		return nil, tally, quarantined, nil
	}

	sort.Slice(rows, func(a, b int) bool {
		left := payloadcore.AnyToString(rows[a]["source_uid"]) + "|" + payloadcore.AnyToString(rows[a]["relationship_type"]) + "->" + payloadcore.AnyToString(rows[a]["target_uid"])
		right := payloadcore.AnyToString(rows[b]["source_uid"]) + "|" + payloadcore.AnyToString(rows[b]["relationship_type"]) + "->" + payloadcore.AnyToString(rows[b]["target_uid"])
		return left < right
	})
	return rows, tally, quarantined, nil
}

func isECSRunningTaskResourceType(resourceType string) bool {
	switch strings.ToLower(strings.TrimSpace(resourceType)) {
	case "aws_ecs_task", "ecs.task":
		return true
	default:
		return false
	}
}

func containerImageNodeUIDFromECSTaskContainer(container awsv1.ResourceECSTaskContainerImage) (string, awsCloudImageEdgeSkipReason, bool) {
	rawDigest := strings.TrimSpace(container.ImageDigest)
	if rawDigest == "" {
		return "", awsCloudImageSkipNoDigest, false
	}
	rawImage := strings.TrimSpace(container.Image)
	if rawImage == "" {
		return "", awsCloudImageSkipUnparseableRef, false
	}
	normalizedDigest := strings.ToLower(rawDigest)
	if !strings.HasPrefix(normalizedDigest, "sha256:") || len(normalizedDigest) <= len("sha256:") {
		return "", awsCloudImageSkipUnparseableRef, false
	}
	repoAndTag := rawImage
	if before, embeddedDigest, hasAt := strings.Cut(rawImage, "@"); hasAt {
		if strings.ToLower(strings.TrimSpace(embeddedDigest)) != normalizedDigest {
			return "", awsCloudImageSkipUnparseableRef, false
		}
		repoAndTag = before
	}
	lastSlash := strings.LastIndex(repoAndTag, "/")
	lastColon := strings.LastIndex(repoAndTag, ":")
	if lastColon > lastSlash {
		if lastColon == len(repoAndTag)-1 {
			return "", awsCloudImageSkipUnparseableRef, false
		}
		repoAndTag = repoAndTag[:lastColon]
	}
	normalized, ok := normalizeECSTaskRepositoryIdentity(repoAndTag)
	if !ok {
		return "", awsCloudImageSkipUnparseableRef, false
	}
	return "oci-descriptor://" + strings.TrimPrefix(normalized.RepositoryID, "oci-registry://") + "@" + normalizedDigest, "", true
}

func normalizeECSTaskRepositoryIdentity(raw string) (ociregistry.NormalizedRepositoryIdentity, bool) {
	trimmed := strings.Trim(strings.TrimSpace(raw), "/")
	if trimmed == "" || strings.Contains(trimmed, "//") || strings.Contains(trimmed, "://") {
		return ociregistry.NormalizedRepositoryIdentity{}, false
	}
	first, rest, hasSlash := strings.Cut(trimmed, "/")
	var identity ociregistry.RepositoryIdentity
	switch {
	case !hasSlash:
		if isExplicitOCIRegistryHost(trimmed) {
			return ociregistry.NormalizedRepositoryIdentity{}, false
		}
		var err error
		identity, err = ociregistry.DockerHubRepositoryIdentity(trimmed)
		if err != nil {
			return ociregistry.NormalizedRepositoryIdentity{}, false
		}
	case !isExplicitOCIRegistryHost(first):
		var err error
		identity, err = ociregistry.DockerHubRepositoryIdentity(trimmed)
		if err != nil {
			return ociregistry.NormalizedRepositoryIdentity{}, false
		}
	default:
		repo := strings.Trim(strings.TrimSpace(rest), "/")
		if repo == "" || strings.Contains(repo, "//") {
			return ociregistry.NormalizedRepositoryIdentity{}, false
		}
		if isDockerHubRegistryHost(first) {
			var err error
			repo, err = ociregistry.DockerHubRepositoryName(repo)
			if err != nil {
				return ociregistry.NormalizedRepositoryIdentity{}, false
			}
		}
		identity = ociregistry.RepositoryIdentity{
			Provider:   inferECSTaskRegistryProvider(first),
			Registry:   first,
			Repository: repo,
		}
	}
	normalized, err := ociregistry.NormalizeRepositoryIdentity(identity)
	if err != nil {
		return ociregistry.NormalizedRepositoryIdentity{}, false
	}
	return normalized, true
}

func isExplicitOCIRegistryHost(segment string) bool {
	return strings.ContainsAny(segment, ".:") || strings.EqualFold(segment, "localhost")
}

func isDockerHubRegistryHost(host string) bool {
	return strings.EqualFold(host, ociregistry.DockerHubRegistryHost) ||
		strings.EqualFold(host, "index.docker.io") ||
		strings.EqualFold(host, "registry-1.docker.io")
}

func inferECSTaskRegistryProvider(host string) ociregistry.Provider {
	lower := strings.ToLower(strings.TrimSpace(host))
	switch {
	case isDockerHubRegistryHost(lower):
		return ociregistry.ProviderDockerHub
	case lower == ociregistry.GHCRRegistryHost:
		return ociregistry.ProviderGHCR
	case strings.HasSuffix(lower, ".amazonaws.com") || strings.HasSuffix(lower, ".amazonaws.com.cn"):
		return ociregistry.ProviderECR
	case strings.HasSuffix(lower, "-docker.pkg.dev"):
		return ociregistry.ProviderGoogleArtifactRegistry
	case strings.HasSuffix(lower, ".azurecr.io"):
		return ociregistry.ProviderAzureContainerRegistry
	default:
		return ociregistry.Provider("oci")
	}
}

// containerImageNodeUIDFromDigestRef computes the exact :ContainerImage node
// uid a registry+repository@sha256:digest reference resolves to, matching the
// OCI registry canonical writer's own uid formula
// (internal/projector.ociDescriptorUID / ociResolvedDescriptorUID): given a
// repository_id of the form "oci-registry://<registry>/<repository>", the
// node uid is "oci-descriptor://<registry>/<repository>@<digest>". This
// function does NOT re-derive that formula through the projector package (the
// reducer package does not import projector); it independently computes the
// identical literal string from the two inputs both formulas share: the
// registry/repository portion before "@" and the digest after it.
//
// The registry/repository portion AND the digest are lowercased to match the
// OCI registry normalization
// (internal/oci/registry/identity.go NormalizeRepositoryIdentity; digest rules
// moved to the extracted satellite with #10620): the normalization
// unconditionally lowercases the scanned registry, repository, and digest
// before computing repository_id/descriptor identity, so the REAL
// :ContainerImage node uid is always lowercase
// regardless of the case the source (an ECR API response, a Docker Hub
// manifest, etc.) reported. resolved_image_uri, by contrast, is read directly
// from the Lambda GetFunction API response and never passes through that
// collector normalization, so it can carry any case the registry/repository
// name happens to have. Without lowercasing here, a registry or repository
// name containing an uppercase character (ECR host/repo names are
// conventionally lowercase, but this is a documented AWS convention, not a
// hard API guarantee this reducer should silently depend on) would compute a
// uid that can never MATCH the real node the OCI registry collector creates —
// exactly the silent no-op #5450 exists to close.
//
// This fast-path string form is equivalent specifically for pre-qualified
// ECR-hosted references — the only shape Lambda's resolved_image_uri produces,
// since AWS Lambda container images are exclusively ECR-hosted (a platform
// restriction, not a convention). By contrast, ECS task containers can name
// arbitrary registries including Docker Hub shorthands ("nginx", "myorg/app"),
// so containerImageNodeUIDFromECSTaskContainer normalizes through
// internal/oci/registry (NormalizeRepositoryIdentity and
// DockerHubRepositoryIdentity) instead of calling this function on bare refs.
// For ECR hostnames, normalizeRegistry lowercases only the leading host
// segment when its input contains an embedded path; a bare ECR hostname never
// contains a "/", so normalizeRegistry always takes its whole-string
// lowercase path for every Lambda reference.
//
// Returns ok=false for anything that is not a digest-qualified reference
// (no "@sha256:" suffix) or has an empty registry/repository portion — never
// a fabricated or partial uid.
func containerImageNodeUIDFromDigestRef(ref string) (string, bool) {
	trimmed := strings.TrimSpace(ref)
	before, rawDigest, ok := strings.Cut(trimmed, "@")
	if !ok {
		return "", false
	}
	// Lowercase first, matching the collector's own normalizeDigest order
	// (lowercase, then validate/use), so a mixed-case "SHA256:" prefix or hex
	// body normalizes identically to how the OCI registry collector would
	// have recorded the same digest.
	digest := strings.ToLower(strings.TrimSpace(rawDigest))
	if !strings.HasPrefix(digest, "sha256:") || len(digest) <= len("sha256:") {
		return "", false
	}
	repositoryKey := strings.ToLower(strings.Trim(strings.TrimSpace(before), "/"))
	if repositoryKey == "" {
		return "", false
	}
	return "oci-descriptor://" + repositoryKey + "@" + digest, true
}
