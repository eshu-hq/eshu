// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package graph

import (
	"reflect"
	"testing"

	graphowner "github.com/eshu-hq/eshu/go/internal/graph/owner"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/infra/search"
)

// retiredWave0BWriterFields are the bespoke CanonicalWriters ports Wave 0B
// removed after those domains moved onto GenericNode / GenericEdge /
// GenericNodeProperty. Reintroducing any of them would restore a second write
// path beside the rule-pack handler.
var retiredWave0BWriterFields = []string{
	"SecurityGroupEndpointNode",
	"IAMCanAssumeEdge",
	"RDSPostureNode",
	"S3InternetExposureNode",
	"EC2InstanceIdentityNode",
}

// TestCanonicalWritersDropWave0BBespokeWriters proves NewCanonicalWritersWithGates
// no longer constructs the five retired Wave 0B writers, while the generic
// rule-pack writers and the remaining EC2 internet-exposure writer stay wired.
func TestCanonicalWritersDropWave0BBespokeWriters(t *testing.T) {
	t.Parallel()

	typ := reflect.TypeOf(CanonicalWriters{})
	for _, name := range retiredWave0BWriterFields {
		if _, ok := typ.FieldByName(name); ok {
			t.Errorf("CanonicalWriters still declares retired Wave 0B field %s", name)
		}
	}

	writers := NewCanonicalWritersWithGates(nil, nil, 0, (*graphowner.Gate)(nil), (*graphowner.LockOnlyGate)(nil), search.On)
	if writers.GenericNode == nil || writers.GenericEdge == nil || writers.GenericNodeProperty == nil {
		t.Fatalf("generic rule-pack writers = (%v, %v, %v), want all non-nil", writers.GenericNode, writers.GenericEdge, writers.GenericNodeProperty)
	}
	if writers.EC2InternetExposureNode == nil {
		t.Fatal("EC2InternetExposureNode = nil, want the remaining posture writer still wired")
	}
	if writers.SecurityGroupReachability == nil {
		t.Fatal("SecurityGroupReachability = nil, want the remaining security-group edge writer still wired")
	}
}
