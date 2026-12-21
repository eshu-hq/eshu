// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"errors"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

// Compile-time check that *FactStore satisfies the reducer's optional
// scopeContainerImageContentEntityFactLoader seam (#12993).
var _ interface {
	ListScopeContainerImageContentEntityFacts(ctx context.Context, scopeID, generationID string) ([]facts.Envelope, error)
} = (*FactStore)(nil)

func TestFactStoreListActiveContainerImageIdentityFactsUsesActiveIdentityGenerations(t *testing.T) {
	t.Parallel()

	db := &fakeExecQueryer{
		queryResponses: []queueFakeRows{
			{
				rows: [][]any{{
					"fact-oci-tag-1",
					"oci-registry://registry.example.com/team/api",
					"generation-oci",
					"oci_registry.image_tag_observation",
					"oci-tag:team-api:prod",
					"1.0.0",
					"oci_registry",
					int64(0),
					"reported",
					"oci_registry",
					"oci-tag:team-api:prod",
					"oci://registry.example.com/team/api:prod",
					"team/api:prod",
					time.Date(2026, time.May, 15, 10, 0, 0, 0, time.UTC),
					false,
					[]byte(`{"registry":"registry.example.com","repository":"team/api","tag":"prod","resolved_digest":"sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}`),
				}, {
					"fact-aws-image-1",
					"aws:123456789012:us-east-1:ecr",
					"generation-aws",
					"aws_image_reference",
					"aws-image:team-api",
					"1.0.0",
					"aws_cloud",
					int64(0),
					"reported",
					"aws",
					"aws-image:team-api",
					"arn:aws:ecr:us-east-1:123456789012:repository/team/api",
					"team/api@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
					time.Date(2026, time.May, 15, 10, 0, 1, 0, time.UTC),
					false,
					[]byte(`{"account_id":"123456789012","region":"us-east-1","repository_name":"team/api","image_digest":"sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}`),
				}, {
					"fact-git-entity-1",
					"repo:team-api",
					"generation-git",
					"content_entity",
					"content_entity:repo:team-api:deploy",
					"1.0.0",
					"git",
					int64(0),
					"reported",
					"git",
					"content_entity:repo:team-api:deploy",
					"https://example.test/team/api/deploy.yaml",
					"deploy.yaml",
					time.Date(2026, time.May, 15, 10, 0, 2, 0, time.UTC),
					false,
					[]byte(`{"entity_type":"KubernetesResource","entity_metadata":{"container_images":["registry.example.com/team/api:prod"]}}`),
				}, {
					"fact-gcp-image-1",
					"gcp:project:demo:run:resource:global",
					"generation-gcp",
					"gcp_image_reference",
					"gcp-image:team-api",
					"1.0.0",
					"gcp",
					int64(0),
					"reported",
					"gcp",
					"gcp-image:team-api",
					"gcp://cloud-run/demo-service",
					"team/api@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
					time.Date(2026, time.May, 15, 10, 0, 3, 0, time.UTC),
					false,
					[]byte(`{"owning_full_resource_name":"//run.googleapis.com/projects/demo/locations/us-central1/services/api","image_reference":"registry.example.com/team/api:prod","image_digest":"sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}`),
				}, {
					"fact-azure-image-1",
					"azure:tenant:subscription:demo:containerapps:global:resources",
					"generation-azure",
					"azure_image_reference",
					"azure-image:team-api",
					"1.0.0",
					"azure",
					int64(0),
					"reported",
					"azure",
					"azure-image:team-api",
					"azure://container-apps/demo-api",
					"team/api@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
					time.Date(2026, time.May, 15, 10, 0, 4, 0, time.UTC),
					false,
					[]byte(`{"owning_arm_resource_id":"/subscriptions/demo/resourceGroups/rg/providers/Microsoft.App/containerApps/api","image_reference":"contoso.azurecr.io/team/api:prod","image_digest":"sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}`),
				}},
			},
		},
	}
	store := NewFactStore(db)

	loaded, err := store.ListActiveContainerImageIdentityFacts(context.Background())
	if err != nil {
		t.Fatalf("ListActiveContainerImageIdentityFacts() error = %v, want nil", err)
	}
	if got, want := len(loaded), 5; got != want {
		t.Fatalf("ListActiveContainerImageIdentityFacts() len = %d, want %d", got, want)
	}
	if got, want := loaded[0].FactKind, "oci_registry.image_tag_observation"; got != want {
		t.Fatalf("FactKind = %q, want %q", got, want)
	}
	if got, want := loaded[1].FactKind, "aws_image_reference"; got != want {
		t.Fatalf("FactKind = %q, want %q", got, want)
	}
	if got, want := loaded[2].FactKind, "content_entity"; got != want {
		t.Fatalf("FactKind = %q, want %q", got, want)
	}
	if got, want := loaded[3].FactKind, "gcp_image_reference"; got != want {
		t.Fatalf("FactKind = %q, want %q", got, want)
	}
	if got, want := loaded[4].FactKind, "azure_image_reference"; got != want {
		t.Fatalf("FactKind = %q, want %q", got, want)
	}
	query := db.queries[0].query
	for _, want := range []string{
		"(fact.scope_id, fact.generation_id) IN (",
		"scope.active_generation_id",
		"generation.status = 'active'",
		"OR FALSE",
		"fact.fact_kind IN ('oci_registry.image_tag_observation', 'oci_registry.image_manifest', 'oci_registry.image_index')",
		"fact.fact_kind = 'aws_image_reference'",
		"fact.fact_kind = 'aws_relationship'",
		"fact.fact_kind = 'gcp_image_reference'",
		"fact.fact_kind = 'azure_image_reference'",
		"fact.fact_kind = 'content_entity'",
		"fact.payload->'entity_metadata' ? 'container_images'",
		"fact.is_tombstone = FALSE",
		"ORDER BY fact.observed_at ASC, fact.fact_id ASC",
		"LIMIT $3",
	} {
		if !strings.Contains(query, want) {
			t.Fatalf("query missing %q:\n%s", want, query)
		}
	}
}

// TestIdentityFactFilterAdmitsDockerfileBaseImages is the regression guard for
// the #5460 gap the B-7 golden-corpus gate caught: the identity fact filter
// admitted a content_entity ONLY when its payload carried
// entity_metadata.container_images or metadata.container_images. A Dockerfile
// content_entity carries neither -- its base image lives in
// parsed_file_data.dockerfile_stages -- so every Dockerfile was filtered out in
// SQL and the base-image extraction path downstream never saw one. Reducer-level
// unit tests could not catch this: they hand a constructed envelope straight to
// the extractor and never cross this loader.
func TestIdentityFactFilterAdmitsDockerfileBaseImages(t *testing.T) {
	t.Parallel()

	// The Dockerfile base lives on a `file` fact, never a content_entity: the
	// original #5460 bug admitted dockerfile_stages under the content_entity arm,
	// where no fact ever carries it, so the feature was inert end to end. This
	// asserts the `file` fact_kind is the one paired with dockerfile_stages so a
	// future edit cannot silently reattach it to the wrong kind.
	fileArm := "fact.fact_kind = 'file'"
	armStart := strings.Index(identityFactFilterSQL, fileArm)
	if armStart < 0 {
		t.Fatalf("identity fact filter must admit `file` facts for Dockerfile base images (#5460):\n%s", identityFactFilterSQL)
	}
	fileArmClause := identityFactFilterSQL[armStart:]
	if !strings.Contains(fileArmClause, "parsed_file_data") || !strings.Contains(fileArmClause, "dockerfile_stages") {
		t.Fatalf("the `file` arm must key on parsed_file_data.dockerfile_stages (#5460):\n%s", identityFactFilterSQL)
	}
}

func TestFactStoreListScopeContainerImageContentEntityFactsSQLAndPagination(t *testing.T) {
	t.Parallel()

	t1 := time.Date(2026, time.May, 15, 10, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, time.May, 15, 10, 0, 1, 0, time.UTC)
	t3 := time.Date(2026, time.May, 15, 10, 0, 2, 0, time.UTC)
	row := func(id string, observed time.Time, payload string) []any {
		return []any{
			id,
			"git-repository-scope:repository:r_1",
			"gen-1",
			"content_entity",
			"content_entity:" + id,
			"1.0.0",
			"git",
			int64(0),
			"reported",
			"git",
			"content_entity:" + id,
			"https://example.test/r_1/deploy.yaml",
			"deploy.yaml",
			observed,
			false,
			[]byte(payload),
		}
	}

	db := &fakeExecQueryer{
		queryResponses: []queueFakeRows{
			{
				rows: [][]any{
					row("fact-1", t1, `{"entity_metadata":{"container_images":["registry.example.com/a:1"]}}`),
					row("fact-2", t2, `{"metadata":{"container_images":["registry.example.com/b:1"]}}`),
				},
			},
			{
				rows: [][]any{
					{"fact-3"},
				},
			},
			{
				rows: [][]any{
					row("fact-3", t3, `{"entity_metadata":{"container_images":["registry.example.com/c:1"]}}`),
				},
			},
		},
	}

	store := NewFactStore(db)
	loaded, err := store.listScopeContainerImageContentEntityFactsWithPageSize(
		context.Background(),
		"git-repository-scope:repository:r_1",
		"gen-1",
		2,
	)
	if err != nil {
		t.Fatalf("listScopeContainerImageContentEntityFactsWithPageSize() error = %v", err)
	}
	if got, want := len(loaded), 3; got != want {
		t.Fatalf("len(loaded) = %d, want %d", got, want)
	}
	if got, want := len(db.queries), 3; got != want {
		t.Fatalf("query count = %d, want %d", got, want)
	}
	for _, want := range []string{
		"WITH candidates AS MATERIALIZED (",
		"fact.scope_id = $1",
		"fact.generation_id = $2",
		"(fact.domain_family = 'code' OR fact.domain_family IS NULL)",
		"fact.is_tombstone = FALSE",
		"WHERE fact_kind = 'content_entity'",
		"payload->'entity_metadata' ? 'container_images'",
		"ORDER BY observed_at ASC, fact_id ASC",
		"LIMIT $3",
	} {
		if !strings.Contains(db.queries[0].query, want) {
			t.Fatalf("first-page query missing %q:\n%s", want, db.queries[0].query)
		}
	}
	for _, want := range []string{
		"WITH candidates AS MATERIALIZED (",
		"(fact.domain_family = 'code' OR fact.domain_family IS NULL)",
		"SELECT fact_id",
		"AND (observed_at, fact_id) > ($3::timestamptz, $4::text)",
		"ORDER BY observed_at ASC, fact_id ASC",
	} {
		if !strings.Contains(db.queries[1].query, want) {
			t.Fatalf("tail-keys query missing %q:\n%s", want, db.queries[1].query)
		}
	}
	if got, want := db.queries[1].args[3], "fact-2"; got != want {
		t.Fatalf("tail-keys cursor fact_id arg = %v, want %q", got, want)
	}
	for _, want := range []string{
		"WHERE (domain_family = 'code' OR domain_family IS NULL)",
		"AND fact_id = ANY($1::text[])",
		"AND (scope_id || '') = $2",
		"AND (generation_id || '') = $3",
	} {
		if !strings.Contains(db.queries[2].query, want) {
			t.Fatalf("hydrate query missing %q:\n%s", want, db.queries[2].query)
		}
	}

	// Short first page finishes in one query without tail-keys; pageSize <= 0 defaults.
	shortDB := &fakeExecQueryer{
		queryResponses: []queueFakeRows{{rows: [][]any{row("fact-1", t1, `{}`)}}},
	}
	shortLoaded, err := NewFactStore(shortDB).listScopeContainerImageContentEntityFactsWithPageSize(context.Background(), "s", "g", 0)
	if err != nil || len(shortLoaded) != 1 || len(shortDB.queries) != 1 {
		t.Fatalf("short page = (len=%d, queries=%d, err=%v), want (1, 1, nil)", len(shortLoaded), len(shortDB.queries), err)
	}

	// Empty tail-keys short-circuits without hydrating.
	exactPageDB := &fakeExecQueryer{
		queryResponses: []queueFakeRows{
			{rows: [][]any{row("fact-1", t1, `{"entity_metadata":{"container_images":["reg/a:1"]}}`)}},
			{rows: nil},
		},
	}
	exactLoaded, err := NewFactStore(exactPageDB).listScopeContainerImageContentEntityFactsWithPageSize(
		context.Background(),
		"git-repository-scope:repository:r_1",
		"gen-1",
		1,
	)
	if err != nil || len(exactLoaded) != 1 || len(exactPageDB.queries) != 2 {
		t.Fatalf("exact page = (len=%d, queries=%d, err=%v), want (1, 2, nil)", len(exactLoaded), len(exactPageDB.queries), err)
	}

	// Empty scope/generation short-circuits without hitting Postgres.
	empty, err := store.ListScopeContainerImageContentEntityFacts(context.Background(), " ", "gen-1")
	if err != nil || len(empty) != 0 || len(db.queries) != 3 {
		t.Fatalf("empty scope = (%v, %v, queries=%d), want (nil, nil, 3)", empty, err, len(db.queries))
	}
	emptyGen, err := store.ListScopeContainerImageContentEntityFacts(context.Background(), "s", " ")
	if err != nil || len(emptyGen) != 0 || len(db.queries) != 3 {
		t.Fatalf("empty gen = (%v, %v, queries=%d), want (nil, nil, 3)", emptyGen, err, len(db.queries))
	}

	// Nil database and first-page, tail-keys, and hydrate errors surface wrapped.
	if _, err := (FactStore{}).ListScopeContainerImageContentEntityFacts(context.Background(), "s", "g"); err == nil {
		t.Fatal("nil database error = nil, want error")
	}
	boom := errors.New("boom")
	rowBoom := errors.New("row-boom")
	if _, err := NewFactStore(&fakeExecQueryer{queryResponses: []queueFakeRows{{err: boom}}}).ListScopeContainerImageContentEntityFacts(context.Background(), "s", "g"); !errors.Is(err, boom) {
		t.Fatalf("first-page query error = %v, want %v", err, boom)
	}
	if _, err := NewFactStore(&fakeExecQueryer{queryResponses: []queueFakeRows{{rowErr: rowBoom}}}).ListScopeContainerImageContentEntityFacts(context.Background(), "s", "g"); !errors.Is(err, rowBoom) {
		t.Fatalf("first-page rows.Err() = %v, want %v", err, rowBoom)
	}
	if _, err := NewFactStore(&fakeExecQueryer{queryResponses: []queueFakeRows{{rows: [][]any{{"short-row"}}}}}).ListScopeContainerImageContentEntityFacts(context.Background(), "s", "g"); err == nil || errors.Unwrap(err) == nil {
		t.Fatalf("first-page scan error = %v, want wrapped scan error", err)
	}
	if _, err := NewFactStore(&fakeExecQueryer{queryResponses: []queueFakeRows{{rows: [][]any{row("fact-1", t1, `{}`)}}, {err: boom}}}).listScopeContainerImageContentEntityFactsWithPageSize(context.Background(), "s", "g", 1); !errors.Is(err, boom) {
		t.Fatalf("tail-keys query error = %v, want %v", err, boom)
	}
	if _, err := NewFactStore(&fakeExecQueryer{queryResponses: []queueFakeRows{{rows: [][]any{row("fact-1", t1, `{}`)}}, {rowErr: rowBoom}}}).listScopeContainerImageContentEntityFactsWithPageSize(context.Background(), "s", "g", 1); !errors.Is(err, rowBoom) {
		t.Fatalf("tail-keys rows.Err() = %v, want %v", err, rowBoom)
	}
	if _, err := NewFactStore(&fakeExecQueryer{queryResponses: []queueFakeRows{{rows: [][]any{row("fact-1", t1, `{}`)}}, {rows: [][]any{{"a", "extra"}}}}}).listScopeContainerImageContentEntityFactsWithPageSize(context.Background(), "s", "g", 1); err == nil || errors.Unwrap(err) == nil {
		t.Fatalf("tail-keys scan error = %v, want wrapped scan error", err)
	}
	if _, err := NewFactStore(&fakeExecQueryer{queryResponses: []queueFakeRows{{rows: [][]any{row("fact-1", t1, `{}`)}}, {rows: [][]any{{"fact-2"}}}, {err: boom}}}).listScopeContainerImageContentEntityFactsWithPageSize(context.Background(), "s", "g", 1); !errors.Is(err, boom) {
		t.Fatalf("hydrate query error = %v, want %v", err, boom)
	}
	if _, err := NewFactStore(&fakeExecQueryer{queryResponses: []queueFakeRows{{rows: [][]any{row("fact-1", t1, `{}`)}}, {rows: [][]any{{"fact-2"}}}, {rowErr: rowBoom}}}).listScopeContainerImageContentEntityFactsWithPageSize(context.Background(), "s", "g", 1); !errors.Is(err, rowBoom) {
		t.Fatalf("hydrate rows.Err() = %v, want %v", err, rowBoom)
	}
	if _, err := NewFactStore(&fakeExecQueryer{queryResponses: []queueFakeRows{{rows: [][]any{row("fact-1", t1, `{}`)}}, {rows: [][]any{{"fact-2"}}}, {rows: [][]any{{"short-row"}}}}}).listScopeContainerImageContentEntityFactsWithPageSize(context.Background(), "s", "g", 1); err == nil || errors.Unwrap(err) == nil {
		t.Fatalf("hydrate scan error = %v, want wrapped scan error", err)
	}
}

var identityDomainFamilyInPattern = regexp.MustCompile(`fact\.domain_family\s+IN\s*\(([^)]*)\)`)

// TestIdentityEpochQueriesDomainFamilyPruningShapeAndDriftGuard pins #13121
// partition pruning across probeIdentityEpochQuery,
// listActiveContainerImageIdentityFactsQuery, and the reopen-gate CTE:
//  1. Every query carries the exact domain_family pruning predicate with
//     pre-524 NULL-domain_family parity.
//  2. The hardcoded domain_family IN-list matches the exact distinct sorted set
//     returned by facts.DomainFamilyForFactKind for every fact_kind literal in
//     identityFactFilterSQL (no missing family, no extra family, no duplicates).
func TestIdentityEpochQueriesDomainFamilyPruningShapeAndDriftGuard(t *testing.T) {
	t.Parallel()

	const wantPredicate = `(fact.domain_family IN ('cloud_infra', 'code', 'kubernetes_runtime') OR fact.domain_family IS NULL)`

	kinds := producerEvidenceFactKindsFromFilter(identityFactFilterSQL)
	if len(kinds) == 0 {
		t.Fatal("producerEvidenceFactKindsFromFilter(identityFactFilterSQL) returned 0 kinds")
	}
	if err := checkFilterDerivationCoversEveryMention(identityFactFilterSQL); err != nil {
		t.Fatalf("identityFactFilterSQL fact_kind mention coverage check failed: %v", err)
	}
	familySet := make(map[string]struct{})
	for _, kind := range kinds {
		family, err := facts.DomainFamilyForFactKind(kind)
		if err != nil {
			t.Fatalf("facts.DomainFamilyForFactKind(%q): %v", kind, err)
		}
		familySet[family] = struct{}{}
	}
	wantFamilies := make([]string, 0, len(familySet))
	for family := range familySet {
		wantFamilies = append(wantFamilies, family)
	}
	sort.Strings(wantFamilies)

	for name, query := range map[string]string{
		"probeIdentityEpochQuery":                    probeIdentityEpochQuery,
		"listActiveContainerImageIdentityFactsQuery": listActiveContainerImageIdentityFactsQuery,
		"listContainerIdentityReopenCandidatesQuery": listContainerIdentityReopenCandidatesQuery,
	} {
		if got := strings.Count(query, wantPredicate); got != 1 {
			t.Errorf("%s: occurrences of %q = %d, want 1", name, wantPredicate, got)
		}
		matches := identityDomainFamilyInPattern.FindAllStringSubmatch(query, -1)
		if len(matches) != 1 {
			t.Errorf("%s: found %d fact.domain_family IN (...) clauses, want 1", name, len(matches))
			continue
		}
		rawItems := strings.Split(matches[0][1], ",")
		gotFamilies := make([]string, 0, len(rawItems))
		seen := make(map[string]struct{}, len(rawItems))
		for _, item := range rawItems {
			fam := strings.Trim(strings.TrimSpace(item), "'")
			if fam == "" {
				t.Errorf("%s: blank family literal in %q", name, matches[0][0])
				continue
			}
			if _, dup := seen[fam]; dup {
				t.Errorf("%s: duplicate family literal %q in %q", name, fam, matches[0][0])
			}
			seen[fam] = struct{}{}
			gotFamilies = append(gotFamilies, fam)
		}
		sort.Strings(gotFamilies)
		if !slices.Equal(gotFamilies, wantFamilies) {
			t.Errorf("%s: hardcoded domain_family set = %v, want exact DomainFamilyForFactKind set %v for kinds %v",
				name, gotFamilies, wantFamilies, kinds)
		}
	}
}
