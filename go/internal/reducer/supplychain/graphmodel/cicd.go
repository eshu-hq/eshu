// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package graphmodel

import (
	"sort"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
	"github.com/eshu-hq/eshu/go/internal/reducer/schemadecode"
)

// RunImage is one exact ci_cd_run_correlation decision: the run attempt
// produced the container image with this digest.
type RunImage struct {
	Provider   string
	RunID      string
	RunAttempt string
	Digest     string
}

// CICDInput is one scope generation's CI/CD evidence.
type CICDInput struct {
	ScopeID      string
	GenerationID string
	// Envelopes are the generation's own facts.
	Envelopes []facts.Envelope
	// PatchSnapshot is the rebuilt run snapshot of a run-less delta
	// generation. Its retained ci.run facts are re-projected under their own
	// fences so a delta's new image decisions reach the run node.
	PatchSnapshot []facts.Envelope
	// RunImages are the exact image decisions of this pass.
	RunImages []RunImage
}

// RunNodeID is the CIRun node identity: provider, run id, and attempt (a
// blank attempt reads as "1", the read-model rule).
func RunNodeID(provider, runID, attempt string) string {
	if attempt = strings.TrimSpace(attempt); attempt == "" {
		attempt = "1"
	}
	return "ci_run:" + strings.TrimSpace(provider) + ":" + strings.TrimSpace(runID) + ":" + attempt
}

// DeploymentNodeID is the CIDeployment node identity.
func DeploymentNodeID(provider, deploymentID string) string {
	return "ci_deployment:" + strings.TrimSpace(provider) + ":" + strings.TrimSpace(deploymentID)
}

type candidate struct {
	node      Node
	tombstone bool
	// conflicts names anchor kinds two equal-fence facts disagreed on.
	conflicts map[string]bool
	anchors   map[string]string
	// skips names, per anchor kind, why the fact carries no anchor
	// (RepositoryUnresolved or RepositoryAmbiguous). finish counts it once
	// for the winning candidate, so an outranked fact or a winning tombstone
	// counts nothing.
	skips map[string]string
}

// BuildCICDGraph builds CIRun and CIDeployment nodes. A run owns a
// RUNS_PIPELINE edge from its Repository and a PRODUCES_IMAGE edge to every
// exact image digest its decisions name; a deployment owns a RUNS_PIPELINE
// edge from its Repository and a DEPLOYED_TO_ENVIRONMENT edge to the
// Environment of its exact environment name.
//
// Fail closed: two facts for one node at the same fence that disagree on a
// repository or environment drop that edge; a blank or non-sha256 digest
// never anchors an image edge.
func BuildCICDGraph(in CICDInput) (Write, BuildStats) {
	write := Write{Family: FamilyCICD, ScopeID: in.ScopeID, GenerationID: in.GenerationID}
	var stats BuildStats
	nodes := map[string]*candidate{}

	runFacts := ownEnvelopes(in.Envelopes, in.ScopeID, in.GenerationID, facts.CICDRunFactKind)
	for _, env := range in.PatchSnapshot {
		if env.ScopeID == in.ScopeID && env.FactKind == facts.CICDRunFactKind && !env.IsTombstone {
			runFacts = append(runFacts, env)
		}
	}
	for _, env := range runFacts {
		run, err := schemadecode.DecodeCICDRun(env)
		if err != nil && env.IsTombstone {
			run.Provider = payloadcore.PayloadStr(env.Payload, "provider")
			run.RunID = payloadcore.PayloadStr(env.Payload, "run_id")
			attempt := payloadcore.PayloadStr(env.Payload, "run_attempt")
			run.RunAttempt, err = &attempt, nil
		}
		if err != nil || strings.TrimSpace(run.Provider) == "" || strings.TrimSpace(run.RunID) == "" {
			stats.UndecodableSkipped++
			continue
		}
		id := RunNodeID(run.Provider, run.RunID, trimmed(run.RunAttempt))
		merge(nodes, env, Node{Label: LabelCIRun, ID: id, Fence: FenceOf(env), Properties: map[string]any{
			"provider": nonBlank(run.Provider), "run_id": nonBlank(run.RunID),
			"run_attempt": nonBlank(defaultAttempt(trimmed(run.RunAttempt))), "run_number": optional(run.RunNumber),
			"repository_id": optional(run.RepositoryID), "workflow_name": optional(run.WorkflowName),
			"workflow_path": optional(run.WorkflowPath), "event": optional(run.Event), "status": optional(run.Status),
			"result": optional(run.Result), "branch": optional(run.Branch), "commit_sha": optional(run.CommitSHA),
			"url": optional(run.URL), "started_at": optional(run.StartedAt), "updated_at": optional(run.UpdatedAt),
		}}, map[string]string{AnchorRepository: trimmed(run.RepositoryID)}, nil)
	}
	for _, env := range ownEnvelopes(in.Envelopes, in.ScopeID, in.GenerationID, facts.CICDDeploymentEventFactKind) {
		event, err := schemadecode.DecodeCICDDeploymentEvent(env)
		provider := payloadcore.FirstNonBlank(event.Provider, payloadcore.PayloadStr(env.Payload, "provider"))
		deploymentID := payloadcore.FirstNonBlank(event.DeploymentID, payloadcore.PayloadStr(env.Payload, "deployment_id"))
		if (err != nil && !env.IsTombstone) || provider == "" || deploymentID == "" {
			stats.UndecodableSkipped++
			continue
		}
		merge(nodes, env, Node{Label: LabelCIDeployment, ID: DeploymentNodeID(provider, deploymentID), Fence: FenceOf(env), Properties: map[string]any{
			"provider": nonBlank(provider), "deployment_id": nonBlank(deploymentID),
			"repository_id": optional(event.RepositoryID), "environment": nonBlank(event.Environment),
			"original_environment": optional(event.OriginalEnvironment), "commit_sha": nonBlank(event.SHA),
			"ref": optional(event.Ref), "task": optional(event.Task), "state": optional(event.State),
			"status_id": optional(event.StatusID), "production_environment": optionalBool(event.ProductionEnvironment),
			"transient_environment": optionalBool(event.TransientEnvironment),
			"created_at":            optional(event.CreatedAt), "updated_at": optional(event.UpdatedAt),
		}}, map[string]string{AnchorRepository: trimmed(event.RepositoryID), AnchorEnvironment: strings.TrimSpace(event.Environment)}, nil)
	}

	images := map[string][]string{}
	for _, image := range in.RunImages {
		if ExactImageDigest(image.Digest) {
			id := RunNodeID(image.Provider, image.RunID, image.RunAttempt)
			images[id] = append(images[id], strings.TrimSpace(image.Digest))
		}
	}
	write.Nodes, write.Deletions = finish(nodes, &stats, func(c *candidate) []Edge {
		var edges []Edge
		if repo := c.anchors[AnchorRepository]; repo != "" && !c.conflicts[AnchorRepository] {
			edges = append(edges, Edge{Type: RelRunsPipeline, TargetLabel: AnchorRepository, TargetKey: repo})
		}
		if env := c.anchors[AnchorEnvironment]; env != "" && !c.conflicts[AnchorEnvironment] {
			edges = append(edges, Edge{Type: RelDeployedToEnvironment, TargetLabel: AnchorEnvironment, TargetKey: env})
		}
		if c.node.Label == LabelCIRun {
			for _, digest := range uniqueSorted(images[c.node.ID]) {
				edges = append(edges, Edge{Type: RelProducesImage, TargetLabel: AnchorContainerImage, TargetKey: digest})
			}
		}
		return edges
	})
	return write, stats
}

func defaultAttempt(attempt string) string {
	if attempt == "" {
		return "1"
	}
	return attempt
}

// merge keeps the newest fact per node id. Two facts at the same fence that
// disagree on an anchor, or on why it is withheld, mark that anchor
// conflicted; a tombstone at the same fence wins, because it is positive
// evidence of deletion. skips carries each withheld anchor's outcome.
func merge(nodes map[string]*candidate, env facts.Envelope, node Node, anchors, skips map[string]string) {
	existing, seen := nodes[node.ID]
	next := &candidate{node: node, tombstone: env.IsTombstone, anchors: anchors, skips: skips, conflicts: map[string]bool{}}
	switch {
	case !seen || node.Fence.After(existing.node.Fence):
		nodes[node.ID] = next
	case existing.node.Fence.Equal(node.Fence):
		if next.tombstone {
			nodes[node.ID] = next
			return
		}
		for kind, value := range anchors {
			if existing.anchors[kind] != value || existing.skips[kind] != skips[kind] {
				existing.conflicts[kind] = true
			}
		}
	}
}

func finish(nodes map[string]*candidate, stats *BuildStats, edges func(*candidate) []Edge) ([]Node, []Deletion) {
	ids := make([]string, 0, len(nodes))
	for id := range nodes {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	var outNodes []Node
	var deletions []Deletion
	for _, id := range ids {
		c := nodes[id]
		if c.tombstone {
			deletions = append(deletions, Deletion{Label: c.node.Label, ID: id, Fence: c.node.Fence})
			continue
		}
		stats.AmbiguousSkipped += len(c.conflicts)
		countSkips(c, stats)
		c.node.Edges = edges(c)
		stats.Edges += len(c.node.Edges)
		outNodes = append(outNodes, c.node)
	}
	return outNodes, deletions
}

// countSkips records each withheld anchor of a winning candidate once. A
// conflicted anchor is already counted as ambiguous, so its skip is not.
func countSkips(c *candidate, stats *BuildStats) {
	for kind, outcome := range c.skips {
		if c.conflicts[kind] {
			continue
		}
		switch outcome {
		case RepositoryAmbiguous:
			stats.AmbiguousSkipped++
		case RepositoryUnresolved:
			stats.UnresolvedSkipped++
		}
	}
}

func uniqueSorted(values []string) []string {
	seen := map[string]struct{}{}
	out := make([]string, 0, len(values))
	for _, v := range values {
		if v = strings.TrimSpace(v); v == "" {
			continue
		}
		if _, dup := seen[v]; !dup {
			seen[v] = struct{}{}
			out = append(out, v)
		}
	}
	sort.Strings(out)
	return out
}
