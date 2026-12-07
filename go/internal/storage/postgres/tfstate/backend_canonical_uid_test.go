// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

import (
	"context"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/content"
)

func TestPostgresTerraformBackendQueryCopiesBackendUID(t *testing.T) {
	t.Parallel()

	const (
		repoID = "repo-uid-copy"
		bucket = "uid-copy-bucket"
		key    = "prod/terraform.tfstate"
	)
	hash := expectedLocatorHash(bucket, key)
	observed := time.Date(2026, time.December, 1, 12, 0, 0, 0, time.UTC)
	payload := []byte(`[{
		"backend_kind":"s3",
		"bucket":"` + bucket + `",
		"bucket_is_literal":true,
		"key":"` + key + `",
		"key_is_literal":true,
		"region":"us-east-1",
		"region_is_literal":true,
		"path":"/repos/` + repoID + `/envs/prod/backend.tf",
		"line_number":7
	}]`)

	db := &fakeExecQueryer{
		queryResponses: []queueFakeRows{{rows: [][]any{{
			repoID,
			"repo_snapshot:" + repoID,
			"gen-1",
			observed,
			"/repos/" + repoID,
			payload,
		}}}},
	}
	query := PostgresTerraformBackendQuery{DB: db}

	rows, err := query.ListTerraformBackendsByLocator(context.Background(), "s3", hash)
	if err != nil {
		t.Fatalf("ListTerraformBackendsByLocator() error = %v, want nil", err)
	}
	wantUID := content.CanonicalEntityID(repoID, "envs/prod/backend.tf", "TerraformBackend", "s3", 7)
	if len(rows) != 1 || rows[0].BackendUID != wantUID {
		t.Fatalf("rows = %#v, want single row with BackendUID=%q", rows, wantUID)
	}
}
