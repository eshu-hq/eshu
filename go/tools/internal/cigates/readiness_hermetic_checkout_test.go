// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cigates

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// readinessHermeticFetchDepth keeps full history on a manual dispatch, where
// the shard planner's per-change weights gate measures against the merge base
// with origin/main, and depth 2 otherwise.
const readinessHermeticFetchDepth = "${{ github.event_name == 'workflow_dispatch' && '0' || '2' }}"

// TestReadinessHermeticCheckoutCanFindADispatchBase pins the hermetic job's
// checkout depth. A depth-2 checkout of a dispatched branch has no
// origin/main, so scripts/lib/live_postgres_readiness_weights_delta.py finds
// no base commit and the job fails before it checks anything.
func TestReadinessHermeticCheckoutCanFindADispatchBase(t *testing.T) {
	t.Parallel()

	data, err := os.ReadFile(filepath.Join("..", "..", "..", "..", ".github", "workflows", "postgres-and-concurrency.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var workflow readinessWorkflow
	if err := yaml.Unmarshal(data, &workflow); err != nil {
		t.Fatal(err)
	}
	var depths []string
	for _, step := range workflow.Jobs["hermetic"].Steps {
		if strings.HasPrefix(step.Uses, "actions/checkout@") {
			depths = append(depths, step.With["fetch-depth"])
		}
	}
	if len(depths) != 1 || depths[0] != readinessHermeticFetchDepth {
		t.Fatalf("hermetic checkout fetch-depth = %q, want one checkout with %q", depths, readinessHermeticFetchDepth)
	}
}
