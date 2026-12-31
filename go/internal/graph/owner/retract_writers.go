// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package owner

import (
	"context"
	"fmt"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	cloudevidence "github.com/eshu-hq/eshu/go/internal/storage/postgres/cloud/evidence"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// CloudResourceRetracter deletes globally-dead CloudResource node uids under
// the #5007 owner-ledger gate for the shared AWS/GCP/Azure/Cloudflare writer.
// Liveness is the admission-uid probe baked in: a uid dies only when no
// scope's current generation admits it. It satisfies both
// CloudResourceNodeRetracter and ScopedCloudResourceNodeRetracter.
type CloudResourceRetracter struct {
	gate        *Gate
	deleteNodes nodeDeleteFunc
	// requireDrained is the pre-lock admission-drain fence
	// (cloudevidence.RequireCloudAdmissionDrainedForScope in production; tests
	// inject a stand-in). It runs in its own short transaction before any
	// per-uid lock so a refusal costs one index probe, not a 500-lock
	// acquisition.
	requireDrained func(context.Context, db.ExecQueryer, cloudevidence.CloudAdmissionDrainFilter) error
	// liveCheck is the in-transaction fenced liveness probe
	// (cloudevidence.LiveAdmissionCloudUIDsForScope in production).
	liveCheck func(context.Context, db.ExecQueryer, cloudevidence.CloudAdmissionDrainFilter, []string) (map[string]struct{}, error)
}

// NewCloudResourceRetracter gates deleteNodes (the raw cypher writer's
// RetractCloudResourceNodes method) on the owner ledger via gate with the
// admission-uid liveness probe.
func NewCloudResourceRetracter(gate *Gate, deleteNodes nodeDeleteFunc) *CloudResourceRetracter {
	return &CloudResourceRetracter{
		gate:           gate,
		deleteNodes:    deleteNodes,
		requireDrained: cloudevidence.RequireCloudAdmissionDrainedForScope,
		liveCheck:      cloudevidence.LiveAdmissionCloudUIDsForScope,
	}
}

// RetractDeadCloudResourceNodes runs the provider-scoped admission-drain check
// derived from evidenceSource, resolves liveness inside each per-uid
// lock-holding transaction, releases dead uids from the ledger, and deletes
// them from the graph. Callers that also know the retracting scope ID should
// prefer RetractDeadCloudResourceNodesForScope so unrelated accounts in the
// same provider do not block each other either.
func (w *CloudResourceRetracter) RetractDeadCloudResourceNodes(
	ctx context.Context,
	uids []string,
	evidenceSource string,
) (int, error) {
	return w.RetractDeadCloudResourceNodesForScope(ctx, "", uids, evidenceSource)
}

// RetractDeadCloudResourceNodesForScope first refuses, before any lock, while
// an active-generation cloud_inventory_admission item matching the retracting
// provider (and canonical account/project scope prefix when available) is
// nonterminal (the error unwraps to reducercontract.ErrCloudAdmissionUndrained,
// which the handler classifies as a non-counting readiness miss). It then
// resolves liveness inside each per-uid lock-holding transaction — where the
// identical scoped fence is re-read in the same statement as the admission
// rows — releases the dead uids from the ledger, and deletes them from the
// graph. It returns the number of deleted nodes.
func (w *CloudResourceRetracter) RetractDeadCloudResourceNodesForScope(
	ctx context.Context,
	scopeID string,
	uids []string,
	evidenceSource string,
) (int, error) {
	provider, scopePrefix := reducercontract.CloudAdmissionFenceScope(evidenceSource, scopeID)
	filter := cloudevidence.CloudAdmissionDrainFilter{
		Provider:    provider,
		ScopePrefix: scopePrefix,
	}
	liveFn := w.liveCheck
	if liveFn == nil {
		liveFn = cloudevidence.LiveAdmissionCloudUIDsForScope
	}
	checkAlive := func(ctx context.Context, tx db.ExecQueryer, chunk []string) (map[string]struct{}, error) {
		return liveFn(ctx, tx, filter, chunk)
	}
	if len(uids) == 0 || w.gate == nil || w.gate.database == nil {
		// Same fail-closed skip as the gate itself: nothing to retract, or no
		// ledger to prove death against.
		return w.gate.RetractDeadUIDs(ctx, familyCloudResource, uids, evidenceSource,
			checkAlive, w.deleteNodes)
	}
	if err := w.checkDrained(ctx, filter); err != nil {
		return 0, err
	}
	return w.gate.RetractDeadUIDs(
		ctx, familyCloudResource, uids, evidenceSource,
		checkAlive, w.deleteNodes,
	)
}

// checkDrained runs the pre-lock fence in a short transaction that is always
// rolled back: it reads nothing the retract chunk will not re-read under
// lock, so it only exists to make a refusal cheap.
func (w *CloudResourceRetracter) checkDrained(ctx context.Context, filter cloudevidence.CloudAdmissionDrainFilter) error {
	tx, err := w.gate.database.Begin(ctx)
	if err != nil {
		return fmt.Errorf("graphowner: begin admission-drain check: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	requireDrained := w.requireDrained
	if requireDrained == nil {
		requireDrained = cloudevidence.RequireCloudAdmissionDrainedForScope
	}
	if err := requireDrained(ctx, tx, filter); err != nil {
		return fmt.Errorf("graphowner: admission-drain check for %s: %w", familyCloudResource, err)
	}
	return nil
}

// EC2InstanceRetracter deletes globally-dead EC2 instance CloudResource node
// uids under the owner-ledger gate. Liveness is the EC2-tuple probe baked
// in: a uid dies only when no scope's current generation carries its posture
// identity tuple. It satisfies the ec2instance EC2InstanceNodeRetracter
// consumer interface.
type EC2InstanceRetracter struct {
	gate        *Gate
	deleteNodes nodeDeleteFunc
}

// NewEC2InstanceRetracter gates deleteNodes (the raw cypher writer's
// RetractEC2InstanceNodes method) on the owner ledger via gate with the
// EC2-posture-tuple liveness probe.
func NewEC2InstanceRetracter(gate *Gate, deleteNodes nodeDeleteFunc) *EC2InstanceRetracter {
	return &EC2InstanceRetracter{gate: gate, deleteNodes: deleteNodes}
}

// RetractDeadEC2InstanceNodes resolves tuple liveness inside the per-uid
// lock-holding transaction, releases the dead uids from the ledger, and
// deletes them from the graph. The Gate chunks by uid; the liveness closure
// maps each chunk back to its posture tuples, so the probe always sees the
// exact chunk under lock. It returns the number of deleted nodes.
func (w *EC2InstanceRetracter) RetractDeadEC2InstanceNodes(
	ctx context.Context,
	candidates []reducercontract.EC2PostureCandidate,
	evidenceSource string,
) (int, error) {
	byUID := make(map[string]reducercontract.EC2PostureCandidate, len(candidates))
	uids := make([]string, 0, len(candidates))
	for _, c := range candidates {
		if c.UID == "" {
			continue
		}
		if _, seen := byUID[c.UID]; !seen {
			byUID[c.UID] = c
			uids = append(uids, c.UID)
		}
	}
	checkAlive := func(ctx context.Context, tx db.ExecQueryer, chunk []string) (map[string]struct{}, error) {
		chunkCandidates := make([]reducercontract.EC2PostureCandidate, 0, len(chunk))
		for _, uid := range chunk {
			if c, ok := byUID[uid]; ok {
				chunkCandidates = append(chunkCandidates, c)
			}
		}
		return cloudevidence.LiveEC2PostureUIDs(ctx, tx, chunkCandidates)
	}
	return w.gate.RetractDeadUIDs(
		ctx, familyEC2Instance, uids, evidenceSource,
		checkAlive, w.deleteNodes,
	)
}
