// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package topology

import (
	"context"
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

// crossplaneOnlySnapshot builds a snapshot whose only bridge input is one
// dynamic Crossplane resource carrying rdsARN as a correlation anchor: no
// Nodes, PVCs, load balancers, or ExternalSecrets contribute any exact key
// or load balancer host.
func crossplaneOnlySnapshot(t *testing.T, rdsARN string) Snapshot {
	t.Helper()
	snap, err := Build([]facts.Envelope{
		platformFact(t, "f-cr-only", map[string]any{
			"object_id": "cr:only", "cluster_id": "c1", "name": "orders-db",
			"group_version_resource": "rds.aws.upbound.io/v1beta1/instances",
			"family":                 "crossplane", "kind": "Instance",
			"correlation_anchors": []string{rdsARN},
		}),
	})
	if err != nil {
		t.Fatalf("Build() error = %v", err)
	}
	if keys := awsLookupKeys(snap); len(keys) != 0 {
		t.Fatalf("awsLookupKeys(crossplane-only) = %v, want none", keys)
	}
	if hosts := lbLookupHosts(snap); len(hosts) != 0 {
		t.Fatalf("lbLookupHosts(crossplane-only) = %v, want none", hosts)
	}
	if arns := crossplaneAWSARNs(snap); !slices.Equal(arns, []string{rdsARN}) {
		t.Fatalf("crossplaneAWSARNs(crossplane-only) = %v, want [%s]", arns, rdsARN)
	}
	return snap
}

// TestResolveAWSBridgesCrossplaneOnlySnapshotStillRunsARNLookup proves the
// Crossplane ARN bridge resolves when a Crossplane resource is the snapshot's
// ONLY AWS bridge input. Without the third clause of the resolveAWSBridges
// early return, this snapshot short-circuits before LookupAWSResourcesByARN
// ever runs (issue #13461 mutation gate).
func TestResolveAWSBridgesCrossplaneOnlySnapshotStillRunsARNLookup(t *testing.T) {
	t.Parallel()

	rdsARN := "arn:aws:rds:us-east-1:111111111111:db:orders-db"
	snap := crossplaneOnlySnapshot(t, rdsARN)
	lookup := &fakeLookup{aws: []facts.Envelope{
		awsResource(testAccount, testRegion, "aws_rds_db_instance", "orders-db", rdsARN, rdsARN),
	}}

	got := resolve(t, lookup, snap)
	if !slices.Equal(lookup.awsARNs, []string{rdsARN}) {
		t.Fatalf("LookupAWSResourcesByARN asked for %v, want [%s]", lookup.awsARNs, rdsARN)
	}
	if len(got.Rows) != 1 {
		t.Fatalf("bridges = %v, want exactly one BACKED_BY row", got.Rows)
	}
	row := got.Rows[0]
	if rowString(row, "relationship_type") != relBackedBy ||
		rowString(row, "source_label") != crossplaneResourceLabel ||
		rowString(row, "source_uid") != "cr:only" ||
		rowString(row, "target_label") != cloudResourceLabel ||
		rowString(row, "target_key") != uidOf(testAccount, testRegion, "aws_rds_db_instance", "orders-db") ||
		rowString(row, "resolution_method") != resolutionCrossplaneCorrelationAnchorARN ||
		rowString(row, "match_key") != rdsARN {
		t.Fatalf("unexpected crossplane-only bridge row: %#v", row)
	}
}

// arnOverrideLookup returns fixed envelopes from LookupAWSResourcesByARN,
// bypassing fakeLookup's payload-arn filter so the bridge sees candidates
// whose own ARN is empty or whose fact does not decode at all.
type arnOverrideLookup struct {
	*fakeLookup
	byARN     []facts.Envelope
	askedARNs []string
}

func (l *arnOverrideLookup) LookupAWSResourcesByARN(_ context.Context, arns []string) ([]facts.Envelope, error) {
	l.askedARNs = arns
	return l.byARN, nil
}

// TestResolveAWSBridgesEmptyARNLookupResultEmitsNoBogusEdge proves an AWS
// candidate that decodes with an empty ARN, or a fact that fails to decode as
// an AWS candidate at all, is never indexed as an ARN match: the Crossplane
// anchor stays unresolved instead of emitting a fabricated BACKED_BY edge
// (issue #13461 mutation gate).
func TestResolveAWSBridgesEmptyARNLookupResultEmitsNoBogusEdge(t *testing.T) {
	t.Parallel()

	rdsARN := "arn:aws:rds:us-east-1:111111111111:db:orders-db"
	snap := crossplaneOnlySnapshot(t, rdsARN)
	lookup := &arnOverrideLookup{
		fakeLookup: &fakeLookup{},
		byARN: []facts.Envelope{
			// Decodes (resource_id present) but the fact carries no ARN of
			// its own; the requested ARN appears only as an anchor.
			awsResource(testAccount, testRegion, "aws_rds_db_instance", "orders-db", "", rdsARN),
			// Fails decodeAWSCandidate: no resource_type.
			awsResource(testAccount, testRegion, "", "untyped", rdsARN, rdsARN),
		},
	}

	got := resolve(t, lookup, snap)
	if !slices.Equal(lookup.askedARNs, []string{rdsARN}) {
		t.Fatalf("LookupAWSResourcesByARN asked for %v, want [%s]", lookup.askedARNs, rdsARN)
	}
	if len(got.Rows) != 0 {
		t.Fatalf("bridges = %v, want no rows from empty-ARN or undecodable candidates", got.Rows)
	}
	if got.Skipped[skipUnresolved] != 1 {
		t.Fatalf("Skipped[unresolved] = %d, want 1 for the single unmatched anchor", got.Skipped[skipUnresolved])
	}
}
