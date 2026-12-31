// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package rulepack

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/correlation/pack"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/engine/admission/decision"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/generic"
)

const pilotPath = "../../correlation/pack/testdata/aws/s3_logs_to.yaml"

func pilotPack(t *testing.T) (pack.Pack, []byte) {
	t.Helper()
	data, err := os.ReadFile(filepath.FromSlash(pilotPath))
	if err != nil {
		t.Fatal(err)
	}
	p, err := pack.Decode(data)
	if err != nil {
		t.Fatal(err)
	}
	return p, data
}

func pilotEntry() Entry {
	return Entry{
		File: "s3_logs_to.yaml", Domain: "rp_s3_logs_to", WorkerLane: "reducer-cloud-infra",
		ReadinessKeyspace: "cloud_resource_uid", ReadinessPhase: "canonical_nodes_committed",
		Grants: Grants{Labels: []string{"CloudResource"}, EdgeTypes: []string{"LOGS_TO"}},
		Edges: map[string]EdgeBinding{"LOGS_TO": {
			SourceLabel: "CloudResource", SourceKey: "uid", TargetLabel: "CloudResource", TargetKey: "uid",
		}},
	}
}

func pilotCompiled(t *testing.T) CompiledPack {
	t.Helper()
	p, _ := pilotPack(t)
	cp, err := Compile(p, pilotEntry(), SourceEmbedded)
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}
	return cp
}

func bucket(id, name, arn, target string) facts.Envelope {
	payload := map[string]any{"name": name, "arn": arn}
	if target != "" {
		payload["logging_target_bucket"] = target
	}
	return facts.Envelope{
		FactID: id, ScopeID: "scope-1", GenerationID: "gen-2", FactKind: "aws_s3_bucket", Payload: payload,
		SourceConfidence: facts.SourceConfidenceObserved,
	}
}

type fakeReader struct {
	envs []facts.Envelope
	err  error
}

func (f *fakeReader) WithSnapshot(_ context.Context, read func(FactReader) error) error {
	return read(f)
}

func (f *fakeReader) ListFactsByKind(context.Context, string, string, []string) ([]facts.Envelope, error) {
	return f.envs, f.err
}

func (f *fakeReader) ListActiveFactsByKinds(context.Context, []string) ([]facts.Envelope, error) {
	return f.envs, f.err
}

type fakeWriters struct {
	edgeRows     [][]map[string]any
	edgeSpecs    []generic.EdgeWriteSpec
	retracts     []generic.EdgeRetractSpec
	provs        []generic.Provenance
	admitted     []decision.AdmissionDecisionWrite
	writeEdgeErr error
}

func (w *fakeWriters) WriteEdges(_ context.Context, s generic.EdgeWriteSpec, rows []map[string]any, p generic.Provenance) error {
	w.edgeSpecs, w.edgeRows, w.provs = append(w.edgeSpecs, s), append(w.edgeRows, rows), append(w.provs, p)
	return w.writeEdgeErr
}

func (w *fakeWriters) RetractEdges(_ context.Context, s generic.EdgeRetractSpec) error {
	w.retracts = append(w.retracts, s)
	return nil
}

func (w *fakeWriters) WriteAdmissionDecisions(_ context.Context, d []decision.AdmissionDecisionWrite) error {
	w.admitted = append(w.admitted, d...)
	return nil
}
