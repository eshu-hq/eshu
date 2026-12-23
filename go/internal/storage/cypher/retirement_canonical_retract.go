// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cypher

import (
	"fmt"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/projector/canonical"
)

// BuildRetirementCanonicalNodeRetractStatements builds the G5 canonical
// node retract for one retired repository (Deliverable 2 step 2c, #10822
// S3): the exact full-refresh statements CanonicalNodeWriter emits for a
// file-less, directory-less, entity-less materialization whose generation
// id is the retirement sentinel. Every live File, Directory, and
// per-entity-label node carries a real generation id, so each statement's
// `generation_id <> $generation_id` predicate matches all of them and the
// empty positive lists keep nothing back. Reusing the writer's own
// builders (instead of restating the Cypher here) means a label added to
// node.RetractEntityLabels joins the retirement retract automatically.
//
// The statements stay replay-safe: each is one bounded DETACH DELETE the
// runner's durable cursor can re-execute after a crash. Both ids fail
// closed when blank: an empty repo id would widen every predicate, and an
// empty retirement id would stamp the bare `retired:` sentinel, which a
// real (if malformed) generation could collide with.
func BuildRetirementCanonicalNodeRetractStatements(repoID, retirementID string) ([]Statement, error) {
	if strings.TrimSpace(repoID) == "" {
		return nil, fmt.Errorf("retirement canonical node retract: empty repo id")
	}
	if strings.TrimSpace(retirementID) == "" {
		return nil, fmt.Errorf("retirement canonical node retract: empty retirement id")
	}
	mat := canonical.CanonicalMaterialization{
		RepoID:       repoID,
		GenerationID: RetirementSentinelGenerationID(retirementID),
	}
	writer := &CanonicalNodeWriter{}
	statements := writer.buildRetractStatements(mat)
	statements = append(statements, writer.buildEntityRetractStatements(mat)...)
	if len(statements) == 0 {
		return nil, fmt.Errorf("retirement canonical node retract: no statements built for repo %q", repoID)
	}
	return statements, nil
}
