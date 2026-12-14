// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"fmt"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract/entity"

	"github.com/eshu-hq/eshu/go/internal/query/codemodel"
	"github.com/eshu-hq/eshu/go/internal/query/impact"
	"github.com/eshu-hq/eshu/go/internal/query/language"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/queryplan"
)

const (
	// handlerQueryplanSafeVariantFamilySHA256 is recomputed below (via the
	// package test) after each production-variant-affecting change; it must
	// reflect BOTH the RUNS_IMAGE/#5600 and TerraformStateResource/#5443
	// additions to allInfraLabels and the resource-investigation selector
	// labels, and the CrossplaneClaim/#5478 removal from both, once this file
	// lands on main.
	handlerQueryplanSafeVariantFamilySHA256       = "9600a5b169b6a01166226f4c2b07de111f8cb84fe46e7a2e4570663e72a8a989"
	cloudResourcePageQueryplanFamilySHA256        = "b889ab41aab08cd5aea478ae22f6b5c5b558043ff8f49e98fad21c51a97c8236"
	entityNameSearchQueryplanVariantFamilySHA256  = "4d4f47c1555b8a42caa91d20a5971902fc19b6ef65d3c77440f9be5df4333ef5"
	entityNameSearchQueryplanBuilderSourceSHA256  = "2f4738bd6dd5067e7a97d8ac0968941c99412da5f75d4060f59ca9ca9af0fc03"
	entityNameSearchQueryplanExpectedVariantCount = 17
	// resourceSelectorQueryplanExpectedVariantCount dropped by 24 (issue
	// #5478): CrossplaneClaim's removal from resourceInvestigationDefaultLabels
	// drops one label from the default/queue/database shapes, each spanning
	// access(2) x environment(2) x phase(2) = 8 combinations, for 3 x 8 = 24
	// fewer variants.
	// resourceSelectorQueryplanExpectedVariantCount increased by 32 (#12222):
	// adding DNSRecord to resourceInvestigationDefaultLabels adds 24 variants
	// across default/queue/database (3 x 8 combinations) plus 8 variants for the
	// dedicated dns_record resource_type selector shape (total = 344).
	// resourceSelectorQueryplanExpectedVariantCount increased by 96 (#12259):
	// adding ContainerImage, Package, SBOMDocument, and AdvisoryGroup to
	// resourceInvestigationDefaultLabels adds 4 x 3 x 8 = 96 variants
	// (total = 440).
	// resourceSelectorQueryplanExpectedVariantCount increased by 120 (#12264):
	// adding WorkItem, DocumentationDocument, SecretsIAMVaultAuthRole,
	// SecretsIAMVaultPolicy, and SecretsIAMSecretMetadataPath to
	// resourceInvestigationDefaultLabels adds 5 x 3 x 8 = 120 variants
	// (total = 560).
	resourceSelectorQueryplanExpectedVariantCount = 560
)

func TestHandlerQueryplanProductionVariantFamiliesStayExplicit(t *testing.T) {
	t.Parallel()

	safe := handlerQueryplanSafeCypherVariants()
	// 17 = the 13 standalone handler variants plus the four #6541 directory
	// language-query variants (two caller classes x filtered/unfiltered).
	// The +10 is the #12428 CloudResource uid and uid-arn identities, each
	// one workloads read plus four repository-path reads.
	wantSafe := 17 + len(allInfraLabels)*10 + 10 + importDependencyQueryplanExpectedVariantCount + resourceSelectorQueryplanExpectedVariantCount
	if got := len(safe); got != wantSafe {
		t.Fatalf("safe production variant count = %d, want %d", got, wantSafe)
	}
	if got := queryplan.ProductionCypherFamilySHA256(safe); got != handlerQueryplanSafeVariantFamilySHA256 {
		t.Fatalf("safe production variant family SHA-256 = %s, want %s; live PROFILE coverage must change with the family", got, handlerQueryplanSafeVariantFamilySHA256)
	}
}

func TestResourceSelectorQueryplanVariantsCoverEveryReachableShape(t *testing.T) {
	t.Parallel()

	variants := resourceSelectorQueryplanVariants()
	if got, want := len(variants), resourceSelectorQueryplanExpectedVariantCount; got != want {
		t.Fatalf("resource selector variant count = %d, want %d", got, want)
	}
	for name, cypher := range variants {
		if strings.Contains(cypher, "MATCH (n)\n") {
			t.Errorf("resource selector variant %q contains a whole-graph match", name)
		}
		if !strings.HasPrefix(strings.TrimSpace(cypher), "MATCH (n:") {
			t.Errorf("resource selector variant %q is not directly label-anchored", name)
		}
	}
}

func TestHandlerQueryplanCloudResourceListVariantsStayCovered(t *testing.T) {
	t.Parallel()

	variants := cloudResourceListQueryplanVariants()
	if got, want := len(variants), 64; got != want {
		t.Fatalf("cloud resource list reachable variant count = %d, want %d", got, want)
	}
	if got := queryplan.ProductionCypherFamilySHA256(variants); got != cloudResourcePageQueryplanFamilySHA256 {
		t.Fatalf("cloud resource SQL family SHA-256 = %s, want %s; all production variants must remain registered", got, cloudResourcePageQueryplanFamilySHA256)
	}
}

func TestEntityNameSearchQueryplanVariantsStayRegisteredAndSourceBound(t *testing.T) {
	t.Parallel()

	variants := entityNameSearchQueryplanVariants(t)
	if err := validateEntityNameSearchQueryplanVariants(variants); err != nil {
		t.Fatal(err)
	}

	drifted := make(map[string]string, len(variants))
	for name, query := range variants {
		drifted[name] = query
	}
	drifted["entity-name/all/code/exact/any-language"] += " /* unreviewed drift */"
	if err := validateEntityNameSearchQueryplanVariants(drifted); err == nil || !strings.Contains(err.Error(), "family SHA-256") {
		t.Fatalf("drift validation error = %v, want family SHA-256 rejection", err)
	}

	manifest := entityNameSearchQueryplanSourceManifest()
	manifest.Entries[0].Source.SourceSHA256 = strings.Repeat("0", 64)
	if err := queryplan.ValidateManifestSources(manifest, "../../.."); err == nil || !strings.Contains(err.Error(), "source_sha256") {
		t.Fatalf("source drift validation error = %v, want source_sha256 rejection", err)
	}
}

func entityNameSearchQueryplanVariants(t *testing.T) map[string]string {
	t.Helper()

	variants := make(map[string]string, entityNameSearchQueryplanExpectedVariantCount)
	for _, scope := range []struct {
		name          string
		value         entity.EntityNameScope
		repositoryIDs []string
	}{
		{name: "all", value: entity.EntityNameScopeAll},
		{name: "scoped", value: entity.EntityNameScopeRepositories, repositoryIDs: []string{"proof-repository"}},
	} {
		addVariant := func(name string, search entity.EntityNameSearch) {
			search.Name = "proof"
			search.Scope = scope.value
			search.RepositoryIDs = scope.repositoryIDs
			search.Limit = 10
			normalized, empty, err := normalizeEntityNameSearch(search)
			if err != nil || empty {
				t.Fatalf("normalize %s/%s: empty=%v err=%v", scope.name, name, empty, err)
			}
			query, _ := buildEntityNameSearchQuery(normalized)
			variants[fmt.Sprintf("entity-name/%s/%s", scope.name, name)] = query
		}

		for _, entityType := range []struct {
			name          string
			entityType    string
			metadataKey   string
			metadataValue string
		}{
			{name: "entity/label", entityType: "Function"},
			{name: "entity/semantic", entityType: "Function", metadataKey: "semantic_kind", metadataValue: "guard"},
			{name: "entity/module", entityType: "Module", metadataKey: "module_kind", metadataValue: "protocol_implementation"},
			{name: "entity/attribute", entityType: "Variable", metadataKey: "attribute_kind", metadataValue: "module_attribute"},
		} {
			addVariant(entityType.name, entity.EntityNameSearch{
				Match: entity.EntityNameMatchExact, EntityType: entityType.entityType,
				MetadataKey: entityType.metadataKey, MetadataValue: entityType.metadataValue,
			})
		}

		for _, match := range []struct {
			name  string
			value entity.EntityNameMatch
		}{
			{name: "exact", value: entity.EntityNameMatchExact},
			{name: "substring", value: entity.EntityNameMatchSubstring},
		} {
			for _, language := range []struct {
				name  string
				value []string
			}{
				{name: "any-language"},
				{name: "language", value: []string{"go"}},
			} {
				addVariant(fmt.Sprintf("code/%s/%s", match.name, language.name), entity.EntityNameSearch{
					Match: match.value, Languages: language.value,
				})
			}
		}
	}

	_, empty, err := normalizeEntityNameSearch(entity.EntityNameSearch{
		Name: "proof", Match: entity.EntityNameMatchExact, Scope: entity.EntityNameScopeRepositories, Limit: 10,
	})
	if err != nil || !empty {
		t.Fatalf("normalize empty grants: empty=%v err=%v", empty, err)
	}
	variants["entity-name/scoped/empty-grants"] = ""
	return variants
}

func validateEntityNameSearchQueryplanVariants(variants map[string]string) error {
	if got := len(variants); got != entityNameSearchQueryplanExpectedVariantCount {
		return fmt.Errorf("entity-name SQL variant count = %d, want %d", got, entityNameSearchQueryplanExpectedVariantCount)
	}
	if got := queryplan.ProductionCypherFamilySHA256(variants); got != entityNameSearchQueryplanVariantFamilySHA256 {
		return fmt.Errorf("entity-name SQL family SHA-256 = %s, want %s", got, entityNameSearchQueryplanVariantFamilySHA256)
	}
	if err := queryplan.ValidateManifestSources(entityNameSearchQueryplanSourceManifest(), "../../.."); err != nil {
		return fmt.Errorf("entity-name SQL source binding: %w", err)
	}
	return nil
}

func entityNameSearchQueryplanSourceManifest() queryplan.Manifest {
	return queryplan.Manifest{Entries: []queryplan.Entry{{
		ID: "QP-ENTITY-NAME-SEARCH-SQL",
		Source: queryplan.SourceRef{
			File:         "go/internal/query/content_reader_entity_names.go",
			Symbol:       "buildEntityNameSearchQuery",
			SourceSHA256: entityNameSearchQueryplanBuilderSourceSHA256,
		},
	}}}
}

func cloudResourceListQueryplanVariants() map[string]string {
	variants := make(map[string]string, 64)
	for _, access := range []struct {
		name   string
		filter CloudResourceListPageFilter
	}{
		{name: "all", filter: CloudResourceListPageFilter{AllScopes: true}},
		{name: "scoped", filter: CloudResourceListPageFilter{
			AllowedRepositoryIDs: []string{"proof-repository"},
			AllowedScopeIDs:      []string{"proof-scope"},
		}},
	} {
		for mask := 0; mask < 32; mask++ {
			filter := access.filter
			filter.Limit = 10
			parts := make([]string, 0, 5)
			if mask&1 != 0 {
				filter.Provider = "proof-provider"
				parts = append(parts, "provider")
			}
			if mask&2 != 0 {
				filter.ResourceType = "proof-type"
				parts = append(parts, "resource-type")
			}
			if mask&4 != 0 {
				filter.Region = "proof-region"
				parts = append(parts, "region")
			}
			if mask&8 != 0 {
				filter.AccountID = "proof-account"
				parts = append(parts, "account")
			}
			if mask&16 != 0 {
				filter.AfterResourceType = "proof-type"
				filter.AfterID = "proof-id"
				parts = append(parts, "cursor")
			}
			if len(parts) == 0 {
				parts = append(parts, "unfiltered")
			}
			query, _ := buildCloudResourceIdentityListQuery(filter)
			variants["cloud-resource-list/"+access.name+"/"+strings.Join(parts, "+")] = query
		}
	}
	return variants
}

func handlerQueryplanSafeCypherVariants() map[string]string {
	allAccess := querycontract.RepositoryAccessFilter{AllScopes: true}
	scopedAccess := queryplanScopedRepositoryAccess()
	variants := make(map[string]string, 17+len(allInfraLabels)*10+importDependencyQueryplanExpectedVariantCount+resourceSelectorQueryplanExpectedVariantCount)

	for name, cypher := range importDependencyQueryplanVariants() {
		variants[name] = cypher
	}

	for name, cypher := range resourceSelectorQueryplanVariants() {
		variants[name] = cypher
	}

	for _, entityType := range []struct {
		name string
		kind string
	}{
		{name: "untyped"},
		{name: "label", kind: "function"},
		{name: "semantic-kind", kind: "guard"},
		{name: "module-kind", kind: "protocol_implementation"},
		{name: "attribute-kind", kind: "module_attribute"},
	} {
		cypher, _ := buildResolveEntityGraphQuery(resolveEntityRequest{
			Name:   "proof",
			Type:   entityType.kind,
			RepoID: "proof-repository",
		}, 10, allAccess)
		variants["entity/repository/"+entityType.name] = cypher
	}
	for _, exact := range []bool{false, true} {
		for _, language := range []string{"", "go"} {
			matchName := "contains"
			if exact {
				matchName = "exact"
			}
			languageName := "any-language"
			if language != "" {
				languageName = "language"
			}
			cypher, _ := codemodel.BuildSearchGraphEntitiesQuery("proof-repository", "proof", language, 10, exact, allAccess)
			variants[fmt.Sprintf("code/repository/%s/%s", matchName, languageName)] = cypher
		}
	}
	for _, access := range []struct {
		name   string
		filter querycontract.RepositoryAccessFilter
	}{
		{name: "all", filter: allAccess},
		{name: "scoped", filter: scopedAccess},
	} {
		property, relationship, _ := buildResolveWorkloadQueries("proof", "", 10, access.filter)
		variants["workload/"+access.name+"/property"] = property
		variants["workload/"+access.name+"/relationship"] = relationship
	}
	// The directory language-query statement (#6541). Both caller classes are
	// enumerated because they render the same text but are reached differently:
	// a scoped caller's repository-id list is derived from its grant, and an
	// unscoped caller's is read from the graph and passed in. The name filter
	// is the only optional clause the builder splices.
	for _, access := range []struct {
		name   string
		filter querycontract.RepositoryAccessFilter
		ids    []string
	}{
		{name: "all", filter: allAccess, ids: []string{"proof-repository"}},
		{name: "scoped", filter: scopedAccess},
	} {
		for _, nameQuery := range []struct {
			name  string
			query string
		}{
			{name: "unfiltered"},
			{name: "name-query", query: "proof"},
		} {
			cypher, _ := language.BuildCypherWithSemanticFilter(
				"go", "Directory", nameQuery.query, "", 10, "", "", access.filter, access.ids,
			)
			variants["language-directory/"+access.name+"/"+nameQuery.name] = cypher
		}
	}
	for _, label := range allInfraLabels {
		identities := []struct {
			name    string
			withUID bool
			withARN bool
		}{
			{name: "resource-id"},
			{name: "arn", withARN: true},
		}
		if label == "CloudResource" {
			// #12428: a CloudResource candidate carrying a uid anchors on the
			// cloud_resource_uid_unique constraint (plus the arn index when
			// it has an arn) instead of the legacy coalesce identity.
			identities = append(identities,
				struct {
					name    string
					withUID bool
					withARN bool
				}{name: "uid", withUID: true},
				struct {
					name    string
					withUID bool
					withARN bool
				}{name: "uid-arn", withUID: true, withARN: true},
			)
		}
		for _, identity := range identities {
			selected := &impact.ResourceInvestigationCandidate{
				ID:     "proof-resource",
				Labels: []string{label},
			}
			if identity.withUID {
				selected.UID = "proof-resource"
			}
			if identity.withARN {
				selected.Arn = "arn:proof"
			}
			prefix := fmt.Sprintf("resource/%s/%s", label, identity.name)
			variants[prefix+"/workloads"] = impact.ResourceInvestigationWorkloadsCypher(selected)
			for _, depth := range []int{1, impact.ResourceInvestigationMaxDepth} {
				for _, direction := range []string{"incoming", "outgoing"} {
					variants[fmt.Sprintf("%s/paths/%s/depth-%d", prefix, direction, depth)] = impact.ResourceInvestigationRepoPathsCypher(
						impact.ResourceInvestigationRequest{MaxDepth: depth, Limit: 10},
						selected,
						direction,
					)
				}
			}
		}
	}
	return variants
}

func resourceSelectorQueryplanVariants() map[string]string {
	variants := make(map[string]string, resourceSelectorQueryplanExpectedVariantCount)
	accesses := []struct {
		name   string
		filter querycontract.RepositoryAccessFilter
	}{
		{name: "all", filter: querycontract.RepositoryAccessFilter{AllScopes: true}},
		{name: "scoped", filter: queryplanScopedRepositoryAccess()},
	}
	shapes := []struct {
		name         string
		resourceType string
	}{
		{name: "default"},
		{name: "queue", resourceType: "queue"},
		{name: "database", resourceType: "database"},
		{name: "cloud", resourceType: "cloud"},
		{name: "k8s", resourceType: "k8s"},
		{name: "terraform", resourceType: "terraform"},
		{name: "module", resourceType: "module"},
		{name: "dns_record", resourceType: "dns_record"},
	}
	phases := []struct {
		phase      string
		predicates []string
	}{
		{phase: "exact", predicates: impact.ResourceInvestigationExactSelectorPredicates},
		{phase: "fuzzy", predicates: impact.ResourceInvestigationFuzzySelectorPredicates},
	}
	for _, access := range accesses {
		for _, shape := range shapes {
			for _, environment := range []struct {
				name  string
				value string
			}{
				{name: "any-environment"},
				{name: "environment", value: "proof-environment"},
			} {
				for _, phase := range phases {
					for _, label := range impact.ResourceInvestigationSelectorLabels(shape.resourceType) {
						req := impact.ResourceInvestigationRequest{
							Query:        "proof",
							ResourceType: shape.resourceType,
							Environment:  environment.value,
							Limit:        10,
						}
						name := fmt.Sprintf(
							"resource-selector/%s/%s/%s/%s/label-%s",
							access.name,
							shape.name,
							environment.name,
							phase.phase,
							strings.ToLower(label),
						)
						variants[name] = impact.ResourceInvestigationSelectorLabelCypher(
							req,
							access.filter,
							label,
							phase.predicates,
						)
					}
				}
			}
		}
	}
	return variants
}

func queryplanScopedRepositoryAccess() querycontract.RepositoryAccessFilter {
	return querycontract.RepositoryAccessFilter{
		AllowedScopeIDs:      []string{"proof-scope"},
		AllowedRepositoryIDs: []string{"proof-repository"},
		Allowed:              map[string]struct{}{"proof-scope": {}, "proof-repository": {}},
	}
}
