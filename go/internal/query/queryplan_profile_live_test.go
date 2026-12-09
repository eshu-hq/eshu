// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build queryplan_profile_live

package query

import (
	"context"
	"fmt"
	"os"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/graph"
	"github.com/eshu-hq/eshu/go/internal/queryplan"
	neo4jdriver "github.com/neo4j/neo4j-go-driver/v5/neo4j"
)

const (
	queryplanProfileLiveEnv     = "ESHU_QUERYPLAN_PROFILE_LIVE"
	queryplanProfileIsolatedEnv = "ESHU_QUERYPLAN_PROFILE_ISOLATED"
)

func TestQueryplanBoundedAnchorOperatorPolicyIsClosed(t *testing.T) {
	tests := map[string][]string{
		"QP-GRAPH-ENTITY-COUNT":                           {"NodeCountFromCountStore"},
		"QP-GRAPH-ENTITY-LIST":                            {"NodeByLabelScan"},
		"QP-RESOURCE-INVESTIGATION-SELECTOR":              {"NodeByLabelScan"},
		"QP-RESOURCE-INVESTIGATION-WORKLOADS":             {"NodeUniqueIndexSeek"},
		"QP-RESOURCE-INVESTIGATION-REPO-PATHS":            {"NodeUniqueIndexSeek"},
		"QP-CODE-REL-STORY-ANCHOR-COLLISION":              {"NodeByLabelScan"},
		"QP-RELATIONSHIPS-CATALOG-COUNT":                  {"RelationshipCountFromCountStore"},
		"QP-REPOSITORY-DEPENDS-ON-EDGE-COUNT":             {"RelationshipCountFromCountStore"},
		"QP-REPOSITORY-DEPENDS-ON-GROUPED-EDGES":          {"NodeByLabelScan", "DirectedRelationshipTypeScan"},
		"QP-REPOSITORY-DEPENDS-ON-GROUP-SIZES":            {"NodeByLabelScan", "DirectedRelationshipTypeScan"},
		"QP-RELATIONSHIPS-EDGES":                          {"NodeIndexScan", "NodeIndexSeek"},
		"QP-RELATIONSHIPS-CATALOG-SOURCE-TOOL-REPOSITORY": {"NodeByLabelScan"},
		"QP-RELATIONSHIPS-CATALOG-SOURCE-TOOL-INSTANCE":   {"DirectedRelationshipTypeScan"},
		"QP-INFRA-RESOURCE-SEARCH":                        {"NodeByLabelScan"},
		"QP-INFRA-RESOURCE-AGGREGATE":                     {"NodeByLabelScan"},
		"QP-INFRA-RESOURCE-AGGREGATE-GRAPH":               {"NodeByLabelScan", "NodeIndexSeek"},
		"QP-INFRA-RESOURCE-SEARCH-FULLTEXT":               {"ProcedureCall"},
		"QP-CLOUD-RESOURCE-RESOLVE-PREFIX":                {"NodeIndexSeekByRange"},
		"QP-CLOUD-RESOURCE-RESOLVE-PREFIX-RESOURCE-ID":    {"NodeIndexSeekByRange"},
		"QP-CLOUD-RESOURCE-RESOLVE-PREFIX-ARN":            {"NodeIndexSeekByRange"},
		"QP-CLOUD-RESOURCE-RESOLVE-PREFIX-UID":            {"NodeUniqueIndexSeekByRange"},
		"QP-CLOUD-RESOURCE-RESOLVE-PREFIX-SCOPED":         {"NodeIndexSeekByRange"},
		"unregistered-or-indexed-production-path":         {"NodeIndexSeek", "NodeUniqueIndexSeek", "NodeCountFromCountStore"},
	}
	for entryID, want := range tests {
		if got := queryplanBoundedAnchorOperators(entryID); !slices.Equal(got, want) {
			t.Errorf("queryplanBoundedAnchorOperators(%q) = %v, want %v", entryID, got, want)
		}
	}
	variantTests := map[string][]string{
		"cloud-resource-list/unfiltered":                                          {"NodeByLabelScan"},
		"cloud-resource-list/provider+region+account":                             {"NodeByLabelScan"},
		"cloud-resource-list/resource-type":                                       {"NodeIndexSeek", "NodeUniqueIndexSeek"},
		"cloud-resource-list/cursor":                                              {"NodeIndexSeek", "NodeUniqueIndexSeek"},
		"resource-selector/all/default/any-environment/exact/label-cloudresource": {"NodeByLabelScan"},
		"resource/CloudResource/uid/workloads":                                    {"NodeUniqueIndexSeek", "NodeIndexSeek"},
		"resource/CloudResource/uid/paths/outgoing/depth-8":                       {"NodeUniqueIndexSeek", "NodeIndexSeek"},
		"resource/CloudResource/uid-arn/paths/incoming/depth-1":                   {"NodeUniqueIndexSeek", "NodeIndexSeek"},
		"resource/CloudResource/resource-id/workloads":                            {"DirectedRelationshipTypeScan"},
	}
	for name, want := range variantTests {
		if got := queryplanProductionVariantAnchorOperators(name); !slices.Equal(got, want) {
			t.Errorf("queryplanProductionVariantAnchorOperators(%q) = %v, want %v", name, got, want)
		}
	}
}

func TestQueryplanForbiddenOperatorPolicyIsClosed(t *testing.T) {
	entry := queryplan.Entry{Plan: queryplan.PlanExpectation{ForbiddenOperators: []string{"Eager"}}}
	want := []string{"AllNodesScan", "CartesianProduct", "Eager"}
	if got := queryplanForbiddenOperators(entry); !slices.Equal(got, want) {
		t.Fatalf("queryplanForbiddenOperators() = %v, want %v", got, want)
	}
	scalarEntry := queryplan.Entry{ID: "QP-GRAPH-ENTITY-COUNT"}
	if got, want := queryplanForbiddenOperators(scalarEntry), []string{"AllNodesScan"}; !slices.Equal(got, want) {
		t.Fatalf("queryplanForbiddenOperators(scalar count) = %v, want %v", got, want)
	}
}

func TestProductionQueryplanProfilesRejectWholeGraphScans(t *testing.T) {
	if os.Getenv(queryplanProfileLiveEnv) != "1" {
		t.Skipf("set %s=1 to run live handler PROFILE assertions", queryplanProfileLiveEnv)
	}
	if os.Getenv(queryplanProfileIsolatedEnv) != "1" {
		t.Fatal("ESHU_QUERYPLAN_PROFILE_ISOLATED=1 is required because this test creates schema objects")
	}
	uri := strings.TrimSpace(os.Getenv("ESHU_NEO4J_URI"))
	if uri == "" {
		t.Fatal("ESHU_NEO4J_URI is required")
	}
	username := strings.TrimSpace(os.Getenv("ESHU_NEO4J_USERNAME"))
	password := os.Getenv("ESHU_NEO4J_PASSWORD")
	auth := neo4jdriver.NoAuth()
	if username != "" {
		auth = neo4jdriver.BasicAuth(username, password, "")
	}
	driver, err := neo4jdriver.NewDriverWithContext(uri, auth)
	if err != nil {
		t.Fatalf("open graph driver: %v", err)
	}
	defer func() { _ = driver.Close(context.Background()) }()

	// Each phase below owns its deadline. One shared context used to cover
	// connect, schema setup and every PROFILE subtest, so `db.awaitIndexes(120)`
	// could spend the whole budget and the subtests then failed en masse with
	// the driver's connectivity wording. See queryplan_profile_deadlines_test.go
	// for the budgets and the measurements behind them.
	// The wall-clock backstop starts here, before the first graph call, so it
	// bounds the run an operator actually waits on: connect and schema included.
	gateStarted := time.Now()
	connectCtx, cancelConnect := context.WithTimeout(t.Context(), queryplanProfileConnectBudget)
	defer cancelConnect()
	connectStarted := time.Now()
	if err := driver.VerifyConnectivity(connectCtx); err != nil {
		t.Fatal(queryplanProfileStepError(connectCtx, "verify graph connectivity",
			time.Since(connectStarted), queryplanProfileConnectBudget, err))
	}
	session := driver.NewSession(t.Context(), neo4jdriver.SessionConfig{
		AccessMode:   neo4jdriver.AccessModeWrite,
		DatabaseName: strings.TrimSpace(os.Getenv("ESHU_NEO4J_DATABASE")),
	})
	defer func() { _ = session.Close(context.Background()) }()
	manifest, err := queryplan.LoadManifestFile("../queryplan/testdata/handler-hot-cypher.yaml")
	if err != nil {
		t.Fatalf("load handler queryplan manifest: %v", err)
	}
	manifest, err = queryplan.BindProductionCypher(manifest, handlerQueryplanProductionCypher())
	if err != nil {
		t.Fatalf("bind production handler Cypher: %v", err)
	}
	legacyManifest, err := queryplan.LoadManifestFile("../queryplan/testdata/hot-cypher.yaml")
	if err != nil {
		t.Fatalf("load legacy queryplan manifest: %v", err)
	}
	legacyManifest, err = queryplan.BindProductionCypher(legacyManifest, legacyQueryplanProductionCypher(t))
	if err != nil {
		t.Fatalf("bind production legacy Cypher: %v", err)
	}
	manifest.Entries = append(manifest.Entries, legacyManifest.Entries...)
	applyQueryplanProfileSchema(t, session, manifest)
	profiled := 0
	for _, entry := range manifest.Entries {
		entry := entry
		if strings.TrimSpace(entry.Cypher) == "" {
			continue
		}
		statements := queryplan.SplitProfileStatements(entry.Cypher)
		if len(statements) == 0 {
			continue
		}
		for index, statement := range statements {
			statement := statement
			if err := queryplanProfileTotalBudgetError(time.Since(gateStarted), profiled); err != nil {
				t.Fatal(err)
			}
			profiled++
			name := entry.ID
			if len(statements) > 1 {
				name = fmt.Sprintf("%s/part-%d", entry.ID, index+1)
			}
			t.Run(name, func(t *testing.T) {
				queryCtx, cancelQuery := context.WithTimeout(t.Context(), queryplanProfileQueryBudget)
				defer cancelQuery()
				step := "PROFILE " + name
				queryStarted := time.Now()
				result, err := session.Run(queryCtx, "PROFILE "+statement, queryplanProfileParams())
				if err != nil {
					t.Fatal(queryplanProfileStepError(queryCtx, step,
						time.Since(queryStarted), queryplanProfileQueryBudget, err))
				}
				summary, err := result.Consume(queryCtx)
				if err != nil {
					t.Fatal(queryplanProfileStepError(queryCtx, "consume "+step,
						time.Since(queryStarted), queryplanProfileQueryBudget, err))
				}
				profile := summary.Profile()
				if profile == nil {
					t.Fatal("PROFILE returned no plan")
				}
				operators := profiledPlanOperators(profile)
				assertProfileExcludesOperators(t, entry, operators)
				assertProfileCartesianBound(t, entry, operators)
				assertProfileHasBoundedAnchor(t, entry, operators)
				assertNoUnboundedVarLength(t, name, profile)
				t.Logf("operators=%s", strings.Join(operators, ","))
			})
		}
	}
	profileQueryplanSafeProductionVariants(t, session, gateStarted, profiled)
}

// profileQueryplanSafeProductionVariants profiles the safe production Cypher
// variants. gateStarted and profiled carry the enclosing test's wall-clock
// backstop across both loops, so the gate accounts for one run rather than two.
func profileQueryplanSafeProductionVariants(
	t *testing.T,
	session neo4jdriver.SessionWithContext,
	gateStarted time.Time,
	profiled int,
) {
	t.Helper()
	variants := handlerQueryplanSafeCypherVariants()
	names := make([]string, 0, len(variants))
	for name := range variants {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		name := name
		if err := queryplanProfileTotalBudgetError(time.Since(gateStarted), profiled); err != nil {
			t.Fatal(err)
		}
		profiled++
		t.Run("production-variant/"+name, func(t *testing.T) {
			queryCtx, cancelQuery := context.WithTimeout(t.Context(), queryplanProfileQueryBudget)
			defer cancelQuery()
			step := "PROFILE production variant " + name
			queryStarted := time.Now()
			result, err := session.Run(queryCtx, "PROFILE "+variants[name], queryplanProfileParams())
			if err != nil {
				t.Fatal(queryplanProfileStepError(queryCtx, step,
					time.Since(queryStarted), queryplanProfileQueryBudget, err))
			}
			summary, err := result.Consume(queryCtx)
			if err != nil {
				t.Fatal(queryplanProfileStepError(queryCtx, "consume "+step,
					time.Since(queryStarted), queryplanProfileQueryBudget, err))
			}
			profile := summary.Profile()
			if profile == nil {
				t.Fatal("production variant PROFILE returned no plan")
			}
			operators := profiledPlanOperators(profile)
			assertProductionVariantOperators(t, name, operators)
			assertNoUnboundedVarLength(t, "production variant "+name, profile)
			t.Logf("operators=%s", strings.Join(operators, ","))
		})
	}
}

func assertProductionVariantOperators(t *testing.T, name string, operators []string) {
	t.Helper()
	for _, forbidden := range []string{"AllNodesScan", "CartesianProduct"} {
		for _, operator := range operators {
			if strings.EqualFold(operator, forbidden) {
				t.Fatalf("production variant %s contains forbidden operator %s: %v", name, operator, operators)
			}
		}
	}
	allowed := queryplanProductionVariantAnchorOperators(name)
	for _, operator := range operators {
		for _, candidate := range allowed {
			if strings.EqualFold(operator, candidate) {
				return
			}
		}
	}
	t.Fatalf("production variant %s has no bounded anchor operator (%s): %v", name, fmt.Sprint(allowed), operators)
}

func queryplanProductionVariantAnchorOperators(name string) []string {
	switch {
	case strings.HasPrefix(name, "import-dependencies/"):
		return []string{"NodeIndexSeek", "NodeUniqueIndexSeek", "NodeByLabelScan", "DirectedRelationshipTypeScan"}
	case strings.HasPrefix(name, "cloud-resource-list/") &&
		!strings.Contains(name, "resource-type") &&
		!strings.Contains(name, "cursor"):
		return []string{"NodeByLabelScan"}
	case strings.HasPrefix(name, "resource/CloudResource/uid") && strings.HasSuffix(name, "/workloads"):
		// #12428: the uid-anchored workloads read seeds from the
		// cloud_resource_uid_unique constraint (and the arn index for uid-arn).
		return []string{"NodeUniqueIndexSeek", "NodeIndexSeek"}
	case strings.HasPrefix(name, "resource/CloudResource/uid") && strings.Contains(name, "/paths/"):
		// #12428: uid and uid-arn CloudResource path variants must seed from
		// the uid unique constraint (and arn index), never a label scan.
		return []string{"NodeUniqueIndexSeek", "NodeIndexSeek"}
	case strings.HasPrefix(name, "resource/") && strings.HasSuffix(name, "/workloads"):
		return []string{"DirectedRelationshipTypeScan"}
	case strings.HasPrefix(name, "resource/") && strings.Contains(name, "/paths/"):
		return []string{"NodeByLabelScan", "NodeIndexSeek", "NodeUniqueIndexSeek"}
	case strings.HasPrefix(name, "resource-selector/") && strings.Contains(name, "/exact/") && strings.Contains(name, "/label-dnsrecord"):
		return []string{"NodeIndexSeek", "NodeUniqueIndexSeek"}
	case strings.HasPrefix(name, "resource-selector/"):
		return []string{"NodeByLabelScan"}
	default:
		return []string{"NodeIndexSeek", "NodeUniqueIndexSeek"}
	}
}

// applyQueryplanProfileSchema creates the indexes and constraints the profiled
// queries need, then waits for them to come online.
//
// It derives its own deadline rather than taking one from the caller: the
// `CALL db.awaitIndexes(120)` below is allowed two minutes by its own argument,
// and on a shared context that one statement could consume everything the
// PROFILE subtests had left. Index population is slow on a cold container by
// nature; that is this phase's cost to pay, not the subtests'.
func applyQueryplanProfileSchema(
	t *testing.T,
	session neo4jdriver.SessionWithContext,
	manifest queryplan.Manifest,
) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), queryplanProfileSchemaBudget)
	defer cancel()
	schemaStarted := time.Now()
	statements, err := graph.SchemaStatementsForBackend(graph.SchemaBackendNeo4j)
	if err != nil {
		t.Fatalf("Neo4j schema statements: %v", err)
	}
	required := make(map[string]struct{})
	for _, entry := range manifest.Entries {
		for _, schemaName := range entry.RequiredSchema {
			required[schemaName] = struct{}{}
		}
	}
	for _, statement := range statements {
		fields := strings.Fields(statement)
		// CREATE FULLTEXT INDEX <name> (#7245 infra_search_key_ft) carries
		// its name one field later than CREATE INDEX|CONSTRAINT <name>.
		if len(fields) > 3 && strings.EqualFold(fields[1], "FULLTEXT") {
			fields = append(fields[:1], fields[2:]...)
		}
		if len(fields) < 3 || strings.ToUpper(fields[0]) != "CREATE" {
			continue
		}
		if _, ok := required[fields[2]]; !ok {
			continue
		}
		result, err := session.Run(ctx, statement, nil)
		if err != nil {
			t.Fatal(queryplanProfileStepError(ctx, fmt.Sprintf("apply PROFILE proof schema %q", statement),
				time.Since(schemaStarted), queryplanProfileSchemaBudget, err))
		}
		if _, err := result.Consume(ctx); err != nil {
			t.Fatal(queryplanProfileStepError(ctx, fmt.Sprintf("consume PROFILE proof schema %q", statement),
				time.Since(schemaStarted), queryplanProfileSchemaBudget, err))
		}
	}
	result, err := session.Run(ctx, "CALL db.awaitIndexes(120)", nil)
	if err != nil {
		t.Fatal(queryplanProfileStepError(ctx, "await PROFILE proof indexes",
			time.Since(schemaStarted), queryplanProfileSchemaBudget, err))
	}
	if _, err := result.Consume(ctx); err != nil {
		t.Fatal(queryplanProfileStepError(ctx, "consume index wait",
			time.Since(schemaStarted), queryplanProfileSchemaBudget, err))
	}
}

func profiledPlanOperators(plan neo4jdriver.ProfiledPlan) []string {
	operator, _, _ := strings.Cut(plan.Operator(), "@")
	operators := []string{operator}
	for _, child := range plan.Children() {
		operators = append(operators, profiledPlanOperators(child)...)
	}
	sort.Strings(operators)
	return operators
}

func assertProfileExcludesOperators(t *testing.T, entry queryplan.Entry, operators []string) {
	t.Helper()
	for _, forbidden := range queryplanForbiddenOperators(entry) {
		for _, operator := range operators {
			if strings.EqualFold(operator, forbidden) {
				t.Fatalf("PROFILE contains forbidden operator %s: %v", operator, operators)
			}
		}
	}
}

func queryplanForbiddenOperators(entry queryplan.Entry) []string {
	forbidden := []string{"AllNodesScan"}
	if entry.ID != "QP-GRAPH-ENTITY-COUNT" {
		forbidden = append(forbidden, "CartesianProduct")
	}
	seen := make(map[string]struct{}, len(forbidden))
	for _, operator := range forbidden {
		seen[operator] = struct{}{}
	}
	for _, operator := range entry.Plan.ForbiddenOperators {
		operator = strings.TrimSpace(operator)
		if operator == "" {
			continue
		}
		if _, ok := seen[operator]; ok {
			continue
		}
		seen[operator] = struct{}{}
		forbidden = append(forbidden, operator)
	}
	return forbidden
}

func assertProfileCartesianBound(t *testing.T, entry queryplan.Entry, operators []string) {
	t.Helper()
	want := 0
	if entry.ID == "QP-GRAPH-ENTITY-COUNT" {
		want = len(graphEntityKinds) - 1
	}
	got := 0
	for _, operator := range operators {
		if strings.EqualFold(operator, "CartesianProduct") {
			got++
		}
	}
	if got != want {
		t.Fatalf("PROFILE CartesianProduct count = %d, want exactly %d: %v", got, want, operators)
	}
	if entry.ID != "QP-GRAPH-ENTITY-COUNT" {
		return
	}
	countStoreAnchors := 0
	for _, operator := range operators {
		if strings.EqualFold(operator, "NodeCountFromCountStore") {
			countStoreAnchors++
		}
	}
	if countStoreAnchors != len(graphEntityKinds) {
		t.Fatalf("PROFILE NodeCountFromCountStore count = %d, want exactly %d: %v",
			countStoreAnchors, len(graphEntityKinds), operators)
	}
}

func assertProfileHasBoundedAnchor(t *testing.T, entry queryplan.Entry, operators []string) {
	t.Helper()
	allowed := queryplanBoundedAnchorOperators(entry.ID)
	for _, operator := range operators {
		for _, candidate := range allowed {
			if strings.EqualFold(operator, candidate) {
				return
			}
		}
	}
	t.Fatalf("PROFILE has no bounded anchor operator (%s): %v", fmt.Sprint(allowed), operators)
}

func queryplanBoundedAnchorOperators(entryID string) []string {
	switch entryID {
	case "QP-GRAPH-ENTITY-LIST", "QP-RESOURCE-INVESTIGATION-SELECTOR",
		"QP-CODE-REL-STORY-ANCHOR-COLLISION",
		"QP-RELATIONSHIPS-CATALOG-SOURCE-TOOL-REPOSITORY",
		"QP-INFRA-RESOURCE-SEARCH", "QP-INFRA-RESOURCE-AGGREGATE":
		return []string{"NodeByLabelScan"}
	case "QP-REPOSITORY-DEPENDS-ON-GROUPED-EDGES", "QP-REPOSITORY-DEPENDS-ON-GROUP-SIZES":
		// The fixed 1-hop typed pattern with both endpoints labelled lets
		// Neo4j's cost planner anchor on either the :Repository label or the
		// DEPENDS_ON relationship-type index, depending on graph statistics.
		// Both bound the read; the type scan is the same walk NornicDB's
		// relationship-aggregation fast path takes.
		return []string{"NodeByLabelScan", "DirectedRelationshipTypeScan"}
	case "QP-INFRA-RESOURCE-AGGREGATE-GRAPH":
		return []string{"NodeByLabelScan", "NodeIndexSeek"}
	case "QP-INFRA-RESOURCE-SEARCH-FULLTEXT":
		// The #7245 full-text read anchors on the infra_search_key_ft
		// FULLTEXT index through db.index.fulltext.queryNodes.
		return []string{"ProcedureCall"}
	case "QP-RELATIONSHIPS-EDGES":
		// The unscoped CALLS probe requires s.uid IS NOT NULL and orders by
		// that indexed key, so its bounded anchor is a node index walk.
		return []string{"NodeIndexScan", "NodeIndexSeek"}
	case "QP-RESOURCE-INVESTIGATION-WORKLOADS", "QP-RESOURCE-INVESTIGATION-REPO-PATHS":
		// #12428: the hot CloudResource candidate carries a uid, so both
		// reads seed from the cloud_resource_uid_unique constraint before the
		// USES expansion or the variable-length path walk.
		return []string{"NodeUniqueIndexSeek"}
	case "QP-RELATIONSHIPS-CATALOG-SOURCE-TOOL-INSTANCE":
		return []string{"DirectedRelationshipTypeScan"}
	case "QP-RELATIONSHIPS-CATALOG-COUNT", "QP-REPOSITORY-DEPENDS-ON-EDGE-COUNT":
		return []string{"RelationshipCountFromCountStore"}
	case "QP-CLOUD-RESOURCE-RESOLVE-PREFIX",
		"QP-CLOUD-RESOURCE-RESOLVE-PREFIX-RESOURCE-ID",
		"QP-CLOUD-RESOURCE-RESOLVE-PREFIX-ARN",
		"QP-CLOUD-RESOURCE-RESOLVE-PREFIX-SCOPED":
		return []string{"NodeIndexSeekByRange"}
	case "QP-CLOUD-RESOURCE-RESOLVE-PREFIX-UID":
		return []string{"NodeUniqueIndexSeekByRange"}
	case "QP-GRAPH-ENTITY-COUNT":
		return []string{"NodeCountFromCountStore"}
	default:
		return []string{"NodeIndexSeek", "NodeUniqueIndexSeek", "NodeCountFromCountStore"}
	}
}
