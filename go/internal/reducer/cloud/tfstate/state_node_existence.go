// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

import (
	"context"
	"fmt"
	"sort"
	"strings"
)

// StateNodeExistenceLookup reports which candidate source
// TerraformStateResource node uids already exist in the canonical graph.
// It exists so Handler.Handle can distinguish an ARN match in Postgres whose
// TerraformStateResource node exists in Neo4j from one whose cross-scope
// node is absent (so the two-MATCH-MERGE APPLIED_AS write would silently no-op
// instead of creating an edge).
type StateNodeExistenceLookup interface {
	// ExistingTerraformStateResourceUIDs returns the subset of uids that
	// currently exist as :TerraformStateResource nodes. Empty uids are ignored.
	// A nil/empty result with a nil error means none of the candidates exist.
	ExistingTerraformStateResourceUIDs(ctx context.Context, uids []string) (map[string]struct{}, error)
}

// GraphQueryRunner executes read-only graph queries for
// GraphStateNodeExistenceLookup. Declared locally so this family never imports
// the reducer root; the concrete graph reader cmd/reducer wires satisfies it
// structurally.
type GraphQueryRunner interface {
	Run(ctx context.Context, cypher string, params map[string]any) ([]map[string]any, error)
}

// GraphStateNodeExistenceLookup implements StateNodeExistenceLookup against
// the canonical graph using the exact :TerraformStateResource(uid) lookup
// matching AppliedAsEdgeWriter's source endpoint anchor.
type GraphStateNodeExistenceLookup struct {
	Graph GraphQueryRunner
}

// terraformStateResourceExistingUIDsCypher is a single-clause UNWIND read: the
// UNWIND-bound candidate value anchors a concrete MATCH on the unique uid
// constraint, and the RETURN alias uses a distinct name from the UNWIND binding
// variable to avoid the NornicDB variable-shadowing pitfall.
const terraformStateResourceExistingUIDsCypher = `UNWIND $candidate_uids AS candidate_uid
MATCH (node:TerraformStateResource {uid: candidate_uid})
RETURN node.uid AS existing_uid`

// ExistingTerraformStateResourceUIDs runs terraformStateResourceExistingUIDsCypher
// over the distinct candidate uids and returns the confirmed-existing subset.
func (l GraphStateNodeExistenceLookup) ExistingTerraformStateResourceUIDs(
	ctx context.Context,
	uids []string,
) (map[string]struct{}, error) {
	if len(uids) == 0 {
		return nil, nil
	}
	if l.Graph == nil {
		return nil, fmt.Errorf("graph terraform state resource existence lookup requires graph query runner")
	}

	seen := make(map[string]struct{}, len(uids))
	distinct := make([]string, 0, len(uids))
	for _, uid := range uids {
		trimmed := strings.TrimSpace(uid)
		if trimmed == "" {
			continue
		}
		if _, dup := seen[trimmed]; dup {
			continue
		}
		seen[trimmed] = struct{}{}
		distinct = append(distinct, trimmed)
	}
	if len(distinct) == 0 {
		return nil, nil
	}
	sort.Strings(distinct)

	candidates := make([]any, 0, len(distinct))
	for _, uid := range distinct {
		candidates = append(candidates, uid)
	}

	rows, err := l.Graph.Run(ctx, terraformStateResourceExistingUIDsCypher, map[string]any{
		"candidate_uids": candidates,
	})
	if err != nil {
		return nil, fmt.Errorf("read existing terraform state resource uids: %w", err)
	}

	existing := make(map[string]struct{}, len(rows))
	for _, row := range rows {
		if uid, ok := row["existing_uid"].(string); ok && uid != "" {
			existing[uid] = struct{}{}
		}
	}
	return existing, nil
}
