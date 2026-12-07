// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cypher

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/collector/terraformstate"
	"github.com/eshu-hq/eshu/go/internal/content"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/projector/canonical"
	"github.com/eshu-hq/eshu/go/internal/relationships/tfstatebackend"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/tfstate"
)

type recordingConfigMatchResolver struct {
	queries []TerraformStateConfigMatchQuery
	counts  map[string]int
}

func (r *recordingConfigMatchResolver) CountConfigMatchCandidates(
	_ context.Context,
	queries []TerraformStateConfigMatchQuery,
) (map[string]int, error) {
	r.queries = append([]TerraformStateConfigMatchQuery(nil), queries...)
	out := make(map[string]int, len(queries))
	for _, q := range queries {
		out[q.UID] = r.counts[q.OwningRepoID+"\x00"+q.Address]
	}
	return out, nil
}

// TestCanonicalNodeWriterMatchesAndTracksStateAcceptance is the #12220
// acceptance proof covering:
//   - root resource -> MATCHES_STATE with resolution_method = "exact_address"
//   - local module + indexed resource -> MATCHES_STATE with normalized config address and resolution_method = "resolved_module_address"
//   - external registry module resource (count == 0) -> zero MATCHES_STATE rows
//   - multi-root monorepo collision (count > 1) -> zero MATCHES_STATE rows (fail closed)
//   - TRACKS_STATE linking the single owning TerraformBackend (no monorepo fan-out) to every resolved TerraformStateResource
func TestCanonicalNodeWriterMatchesAndTracksStateAcceptance(t *testing.T) {
	t.Parallel()

	prodLocator := "s3://mono-tfstate/envs/prod/terraform.tfstate"
	prodHash := terraformstate.ScopeLocatorHash(terraformstate.BackendS3, prodLocator)
	prodBackendUID := content.CanonicalEntityID("repo-mono", "envs/prod/backend.tf", "TerraformBackend", "s3", 2)
	observedAt := time.Date(2026, time.December, 7, 1, 0, 0, 0, time.UTC)

	backendQuery := tfstate.PostgresTerraformBackendQuery{
		DB: fakeBackendCanonicalQueryer{
			repoID:     "repo-mono",
			scopeID:    "repository:repo-mono",
			genID:      "gen-mono-1",
			observedAt: observedAt,
			localPath:  "/repos/repo-mono",
			rawContext: []byte(`{
				"terraform_backends":[
					{"name":"s3","backend_kind":"s3","path":"/repos/repo-mono/envs/dev/backend.tf","line_number":2,"bucket":"mono-tfstate","key":"envs/dev/terraform.tfstate","region":"us-east-1","bucket_is_literal":true,"key_is_literal":true,"region_is_literal":true},
					{"name":"s3","backend_kind":"s3","path":"/repos/repo-mono/envs/prod/backend.tf","line_number":2,"bucket":"mono-tfstate","key":"envs/prod/terraform.tfstate","region":"us-east-1","bucket_is_literal":true,"key_is_literal":true,"region_is_literal":true}
				],
				"terraform_variables":[],
				"terraform_locals":[]
			}`),
		},
	}
	ownershipAdapter := &crossPackageOwnershipAdapter{
		resolver: tfstatebackend.NewResolver(backendQuery),
	}
	matchResolver := &recordingConfigMatchResolver{
		counts: map[string]int{
			"repo-mono\x00aws_instance.root_web":   1,
			"repo-mono\x00aws_subnet.private":      1,
			"repo-mono\x00aws_s3_bucket.ambiguous": 2,
			"repo-mono\x00aws_iam_role.external":   0,
		},
	}

	sc, err := scope.NewTerraformStateSnapshotScope("repo-mono", "s3", prodLocator, nil)
	if err != nil {
		t.Fatalf("NewTerraformStateSnapshotScope() error = %v", err)
	}
	exec := &recordingExecutor{}
	writer := NewCanonicalNodeWriter(exec, 500, nil).
		WithTerraformStateOwnershipResolver(ownershipAdapter).
		WithTerraformStateConfigMatchResolver(matchResolver)

	mat := canonical.CanonicalMaterialization{
		ScopeID:         sc.ScopeID,
		GenerationID:    "gen-state-1",
		FirstGeneration: true,
		TerraformStateResources: []canonical.TerraformStateResourceRow{
			{
				UID:              "uid-root",
				Address:          "aws_instance.root_web",
				Mode:             "managed",
				ResourceType:     "aws_instance",
				Name:             "root_web",
				BackendKind:      "s3",
				LocatorHash:      prodHash,
				ScopeLocatorHash: prodHash,
				SourceConfidence: facts.SourceConfidenceObserved,
				CollectorKind:    "terraform_state",
			},
			{
				UID:              "uid-module-indexed",
				Address:          `module.vpc["primary"].aws_subnet.private[index:1]`,
				Mode:             "managed",
				ResourceType:     "aws_subnet",
				Name:             "private",
				ModuleAddress:    `module.vpc["primary"]`,
				BackendKind:      "s3",
				LocatorHash:      prodHash,
				ScopeLocatorHash: prodHash,
				SourceConfidence: facts.SourceConfidenceObserved,
				CollectorKind:    "terraform_state",
			},
			{
				UID:              "uid-external-module",
				Address:          "module.eks.aws_iam_role.external[key:deadbeef]",
				Mode:             "managed",
				ResourceType:     "aws_iam_role",
				Name:             "external",
				ModuleAddress:    "module.eks",
				BackendKind:      "s3",
				LocatorHash:      prodHash,
				ScopeLocatorHash: prodHash,
				SourceConfidence: facts.SourceConfidenceObserved,
				CollectorKind:    "terraform_state",
			},
			{
				UID:              "uid-ambiguous",
				Address:          "module.app.aws_s3_bucket.ambiguous",
				Mode:             "managed",
				ResourceType:     "aws_s3_bucket",
				Name:             "ambiguous",
				ModuleAddress:    "module.app",
				BackendKind:      "s3",
				LocatorHash:      prodHash,
				ScopeLocatorHash: prodHash,
				SourceConfidence: facts.SourceConfidenceObserved,
				CollectorKind:    "terraform_state",
			},
		},
	}

	if err := writer.Write(context.Background(), mat); err != nil {
		t.Fatalf("Write() error = %v", err)
	}

	// Verify normalized addresses reached CountConfigMatchCandidates.
	gotQueried := map[string]string{}
	for _, q := range matchResolver.queries {
		gotQueried[q.UID] = q.Address
	}
	if gotQueried["uid-module-indexed"] != "aws_subnet.private" {
		t.Fatalf("normalized query address for uid-module-indexed = %q, want %q", gotQueried["uid-module-indexed"], "aws_subnet.private")
	}

	matchesRows := map[string]map[string]any{}
	tracksRows := map[string]map[string]any{}
	for _, stmt := range exec.calls {
		if strings.Contains(stmt.Cypher, "MERGE (c)-[e:MATCHES_STATE]->(s)") {
			if !strings.Contains(stmt.Cypher, "resolution_method") {
				t.Fatalf("MATCHES_STATE Cypher missing resolution_method SET:\n%s", stmt.Cypher)
			}
			for _, row := range stmt.Parameters["rows"].([]map[string]any) {
				matchesRows[row["uid"].(string)] = row
			}
		}
		if strings.Contains(stmt.Cypher, "MERGE (b)-[e:TRACKS_STATE]->(s)") {
			for _, row := range stmt.Parameters["rows"].([]map[string]any) {
				tracksRows[row["uid"].(string)] = row
			}
		}
	}

	if len(matchesRows) != 2 {
		t.Fatalf("MATCHES_STATE emitted %d rows, want 2 (root + unique local module/indexed): %#v", len(matchesRows), matchesRows)
	}
	if got := matchesRows["uid-root"]["resolution_method"]; got != "exact_address" {
		t.Fatalf("uid-root resolution_method = %#v, want %q", got, "exact_address")
	}
	if got := matchesRows["uid-module-indexed"]["address"]; got != "aws_subnet.private" {
		t.Fatalf("uid-module-indexed config match address = %#v, want %q", got, "aws_subnet.private")
	}
	if got := matchesRows["uid-module-indexed"]["resolution_method"]; got != "resolved_module_address" {
		t.Fatalf("uid-module-indexed resolution_method = %#v, want %q", got, "resolved_module_address")
	}
	if _, leaked := matchesRows["uid-external-module"]; leaked {
		t.Fatalf("uid-external-module (count == 0) unexpectedly emitted MATCHES_STATE row")
	}
	if _, leaked := matchesRows["uid-ambiguous"]; leaked {
		t.Fatalf("uid-ambiguous (count == 2) unexpectedly emitted MATCHES_STATE row")
	}

	if len(tracksRows) != 4 {
		t.Fatalf("TRACKS_STATE emitted %d rows, want all 4 resolved state resources: %#v", len(tracksRows), tracksRows)
	}
	for uid, row := range tracksRows {
		if got := row["backend_uid"]; got != prodBackendUID {
			t.Fatalf("TRACKS_STATE row %s backend_uid = %#v, want %q (must anchor uniquely to prod backend without monorepo fan-out)", uid, got, prodBackendUID)
		}
	}
}
