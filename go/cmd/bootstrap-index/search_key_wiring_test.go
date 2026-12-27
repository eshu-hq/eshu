// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/projector/canonical"
	runtimecfg "github.com/eshu-hq/eshu/go/internal/runtime"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/infra/search"
)

// infraSearchKeyRecorder records the statements a canonical write executes.
type infraSearchKeyRecorder struct{ calls []sourcecypher.Statement }

func (r *infraSearchKeyRecorder) Execute(_ context.Context, stmt sourcecypher.Statement) error {
	r.calls = append(r.calls, stmt)
	return nil
}

// TestBootstrapIndexWiringResolvesInfraSearchKeyFromGraphBackend proves this
// binary's canonical writer composition writes the #7245 key on Neo4j and
// rejects unknown graph backends.
func TestBootstrapIndexWiringResolvesInfraSearchKeyFromGraphBackend(t *testing.T) {
	t.Parallel()

	mat := canonical.CanonicalMaterialization{
		ScopeID: "scope-7245", GenerationID: "gen-7245", RepoID: "repo-7245",
		Repository: &canonical.RepositoryRow{RepoID: "repo-7245", Name: "r", Path: "/repos/r"},
		Files:      []canonical.FileRow{{Path: "/repos/r/main.tf", RelativePath: "main.tf", Name: "main.tf", Language: "hcl", RepoID: "repo-7245", DirPath: "/repos/r"}},
		Entities:   []canonical.EntityRow{{EntityID: "tfvar-1", Label: "TerraformVariable", EntityName: "region", FilePath: "/repos/r/main.tf", RelativePath: "main.tf", StartLine: 1, EndLine: 3, Language: "hcl", RepoID: "repo-7245"}},
	}
	rec := &infraSearchKeyRecorder{}
	writer, err := newBootstrapCanonicalNodeWriter(rec, runtimecfg.GraphBackendNeo4j, 500, nil)
	if err != nil {
		t.Fatalf("neo4j builder error = %v", err)
	}
	writer = configureBootstrapCanonicalWriter(writer, bootstrapCanonicalWriterConfig{GraphBackend: runtimecfg.GraphBackendNeo4j})
	if err := writer.Write(context.Background(), mat); err != nil {
		t.Fatalf("neo4j Write() error = %v", err)
	}
	found := false
	for _, call := range rec.calls {
		if !strings.Contains(call.Cypher, "MERGE (n:TerraformVariable {uid") {
			continue
		}
		found = true
		if !strings.HasSuffix(call.Cypher, "\n"+search.Clause("n")) {
			t.Errorf("neo4j entity upsert missing infra search key suffix:\n%s", call.Cypher)
		}
	}
	if !found {
		t.Fatal("neo4j wrote no TerraformVariable upsert")
	}
	if _, err := newBootstrapCanonicalNodeWriter(&infraSearchKeyRecorder{}, "memgraph", 500, nil); err == nil {
		t.Fatal("builder accepted an unknown graph backend")
	}
}
