// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package generic

import (
	"context"
	"errors"
	"strings"
	"testing"

	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/infra/search"
)

func TestGenericNodePropertyWriterMatchSetAndPrefixedProvenance(t *testing.T) {
	t.Parallel()

	exec := &recordingGroupExecutor{}
	writer := NewGenericNodePropertyWriterWithDialect(exec, 500, search.On)
	spec := NodePropertyWriteSpec{
		Label:        "CloudResource",
		IdentityKeys: []string{"uid"},
		Properties: []string{
			"ec2_block_device_kms_state",
			"ec2_block_device_kms_reason",
			"ec2_block_device_volume_count",
		},
		PropertyRowKeys: map[string]string{
			"ec2_block_device_kms_state":    "state",
			"ec2_block_device_kms_reason":   "reason",
			"ec2_block_device_volume_count": "volume_count",
		},
		ProvenancePrefix: "ec2_block_device_kms_",
		Phase:            "ec2_block_device_kms_posture",
	}

	rows := []map[string]any{
		{
			"uid":          "aws:123:us-east-1:aws_ec2_instance:i-1",
			"state":        "encrypted_cmk",
			"volume_count": 2,
			"attributes":   map[string]any{"drop": true},
		},
	}
	prov := Provenance{
		ScopeID:         "aws:123:us-east-1:ec2",
		GenerationID:    "gen-1",
		EvidenceSource:  "reducer/ec2-block-device-kms-posture",
		TruthLevel:      TruthLevelDerived,
		SourceFactID:    "fact-ec2-1",
		RulePack:        "aws-ec2-block-device-kms-posture",
		RulePackVersion: "1.0.0",
	}

	if err := writer.WriteNodeProperties(context.Background(), spec, rows, prov); err != nil {
		t.Fatalf("WriteNodeProperties() error = %v", err)
	}
	if len(exec.groupCalls) != 1 || len(exec.groupCalls[0]) != 1 {
		t.Fatalf("groupCalls = %d, want 1 atomic group with 1 statement", len(exec.groupCalls))
	}

	stmt := exec.groupCalls[0][0]
	for _, want := range []string{
		"UNWIND $rows AS row",
		"MATCH (n:CloudResource {uid: row.uid})",
		"n.ec2_block_device_kms_state = row.state",
		"n.ec2_block_device_kms_reason = row.reason",
		"n.ec2_block_device_volume_count = row.volume_count",
		"n.ec2_block_device_kms_scope_id = row.scope_id",
		"n.ec2_block_device_kms_generation_id = row.generation_id",
		"n.ec2_block_device_kms_evidence_source = row.evidence_source",
		"n.ec2_block_device_kms_truth_level = row.truth_level",
		"n.ec2_block_device_kms_source_fact_id = row.source_fact_id",
		"n.ec2_block_device_kms_rule_pack = row.rule_pack",
		"n.ec2_block_device_kms_rule_pack_version = row.rule_pack_version",
	} {
		if !strings.Contains(stmt.Cypher, want) {
			t.Fatalf("property upsert cypher missing %q:\n%s", want, stmt.Cypher)
		}
	}
	// None of the written properties are infra search fields, so infra_search_key clause is skipped.
	if strings.Contains(stmt.Cypher, "infra_search_key") {
		t.Fatalf("non-searched posture properties must not append infra_search_key:\n%s", stmt.Cypher)
	}

	paramRows := stmt.Parameters["rows"].([]map[string]any)
	if val, present := paramRows[0]["reason"]; !present || val != nil {
		t.Fatalf("omitted reason = (%#v, %v), want explicit (nil, true)", val, present)
	}
}

func TestGenericNodePropertyWriterAppendsSearchKeyWhenSearchedFieldWritten(t *testing.T) {
	t.Parallel()

	exec := &recordingExecutor{}
	writer := NewGenericNodePropertyWriterWithDialect(exec, 500, search.On)
	spec := NodePropertyWriteSpec{
		Label:            "CloudResource",
		IdentityKeys:     []string{"uid"},
		Properties:       []string{"service_kind"},
		ProvenancePrefix: "posture_",
	}
	err := writer.WriteNodeProperties(
		context.Background(),
		spec,
		[]map[string]any{{"uid": "u1", "service_kind": "s3"}},
		Provenance{ScopeID: "s1", EvidenceSource: "reducer/test", TruthLevel: TruthLevelDerived},
	)
	if err != nil {
		t.Fatalf("WriteNodeProperties() error = %v", err)
	}
	if !strings.Contains(exec.calls[0].Cypher, search.Clause("n")) {
		t.Fatalf("writing searched infra field with search.On must append search.Clause:\n%s", exec.calls[0].Cypher)
	}
}

func TestGenericNodePropertyWriterExistenceGateNeverFabricatesMissingNodes(t *testing.T) {
	t.Parallel()

	exec := &recordingGroupExecutor{}
	reader := &echoingExistenceReader{existing: map[any]bool{"uid-existing": true}}
	writer := NewGenericNodePropertyWriterWithExistenceReader(exec, reader, 500, search.On)
	spec := NodePropertyWriteSpec{
		Label:            "CloudResource",
		IdentityKeys:     []string{"uid"},
		Properties:       []string{"ec2_block_device_kms_state"},
		ProvenancePrefix: "ec2_block_device_kms_",
	}
	rows := []map[string]any{
		{"uid": "uid-existing", "ec2_block_device_kms_state": "encrypted"},
		{"uid": "uid-missing", "ec2_block_device_kms_state": "unencrypted"},
	}
	prov := Provenance{ScopeID: "scope-1", EvidenceSource: "reducer/ec2-kms", TruthLevel: TruthLevelDerived}

	if err := writer.WriteNodeProperties(context.Background(), spec, rows, prov); err != nil {
		t.Fatalf("WriteNodeProperties() error = %v", err)
	}
	if len(reader.calls) != 1 {
		t.Fatalf("existence reader calls = %d, want 1", len(reader.calls))
	}
	if !strings.Contains(reader.calls[0].cypher, "UNWIND $candidate_ids AS candidate_id") ||
		!strings.Contains(reader.calls[0].cypher, "RETURN n.uid AS existing_id") {
		t.Fatalf("unexpected existence read cypher:\n%s", reader.calls[0].cypher)
	}
	if len(exec.groupCalls) != 1 || len(exec.groupCalls[0]) != 1 {
		t.Fatalf("groupCalls = %d, want 1", len(exec.groupCalls))
	}
	stmt := exec.groupCalls[0][0]
	if !strings.Contains(stmt.Cypher, "MERGE (n:CloudResource {uid: row.uid})") {
		t.Fatalf("existence-gated property writer should anchor on MERGE for confirmed-existing rows:\n%s", stmt.Cypher)
	}
	written := stmt.Parameters["rows"].([]map[string]any)
	if len(written) != 1 || written[0]["uid"] != "uid-existing" {
		t.Fatalf("written rows = %+v, want only uid-existing", written)
	}

	// All missing -> no write statement dispatched.
	execEmpty := &recordingGroupExecutor{}
	readerEmpty := &echoingExistenceReader{existing: map[any]bool{}}
	wEmpty := NewGenericNodePropertyWriterWithExistenceReader(execEmpty, readerEmpty, 500, search.On)
	if err := wEmpty.WriteNodeProperties(context.Background(), spec, rows, prov); err != nil {
		t.Fatalf("WriteNodeProperties(all missing) error = %v", err)
	}
	if len(execEmpty.groupCalls) != 0 || len(execEmpty.executeCalls) != 0 {
		t.Fatal("missing-only rows must not dispatch any write statement")
	}

	// Reader failure propagates error without writing.
	boom := errors.New("read failed")
	wErr := NewGenericNodePropertyWriterWithExistenceReader(execEmpty, &echoingExistenceReader{err: boom}, 500, search.On)
	if err := wErr.WriteNodeProperties(context.Background(), spec, rows, prov); !errors.Is(err, boom) {
		t.Fatalf("WriteNodeProperties(reader err) = %v, want %v", err, boom)
	}
}

func TestGenericNodePropertyWriterRetractScopeFencedRemoveSequential(t *testing.T) {
	t.Parallel()

	exec := &recordingGroupExecutor{}
	writer := NewGenericNodePropertyWriter(exec, 2)
	spec := NodePropertyRetractSpec{
		Label:            "CloudResource",
		IdentityKey:      "uid",
		Properties:       []string{"ec2_block_device_kms_state", "ec2_block_device_kms_reason"},
		ProvenancePrefix: "ec2_block_device_kms_",
		ScopeIDs:         []string{"scope-1"},
		EvidenceSource:   "reducer/ec2-kms",
		RulePack:         "aws-ec2-kms",
		GenerationID:     "gen-2",
	}

	if err := writer.RetractNodeProperties(context.Background(), spec); err != nil {
		t.Fatalf("RetractNodeProperties() error = %v", err)
	}
	if len(exec.groupCalls) != 0 || len(exec.executeCalls) != 1 {
		t.Fatalf("RetractNodeProperties execute=%d group=%d, want 1/0", len(exec.executeCalls), len(exec.groupCalls))
	}
	stmt := exec.executeCalls[0]
	if stmt.Operation != sourcecypher.OperationCanonicalRetract {
		t.Fatalf("Operation = %q, want %q", stmt.Operation, sourcecypher.OperationCanonicalRetract)
	}
	for _, want := range []string{
		"MATCH (n:CloudResource)",
		"WHERE n.ec2_block_device_kms_scope_id IN $scope_ids",
		"AND n.ec2_block_device_kms_evidence_source = $evidence_source",
		"coalesce(n.ec2_block_device_kms_rule_pack, $rule_pack) = $rule_pack",
		"REMOVE n.ec2_block_device_kms_state",
		"n.ec2_block_device_kms_reason",
		"n.ec2_block_device_kms_scope_id",
		"n.ec2_block_device_kms_generation_id",
		"n.ec2_block_device_kms_evidence_source",
		"n.ec2_block_device_kms_truth_level",
		"n.ec2_block_device_kms_source_fact_id",
		"n.ec2_block_device_kms_rule_pack",
		"n.ec2_block_device_kms_rule_pack_version",
	} {
		if !strings.Contains(stmt.Cypher, want) {
			t.Fatalf("property retract cypher missing %q:\n%s", want, stmt.Cypher)
		}
	}
	if strings.Contains(stmt.Cypher, "DELETE") {
		t.Fatalf("property retract must REMOVE properties only, never DELETE nodes:\n%s", stmt.Cypher)
	}

	// Anchored retract by IDs batches cleanly via sequential Execute.
	exec2 := &recordingGroupExecutor{}
	writer2 := NewGenericNodePropertyWriter(exec2, 2)
	if err := writer2.RetractNodePropertiesByIDs(context.Background(), spec, []string{"u1", "u2", "u3"}); err != nil {
		t.Fatalf("RetractNodePropertiesByIDs() error = %v", err)
	}
	if len(exec2.groupCalls) != 0 || len(exec2.executeCalls) != 2 {
		t.Fatalf("RetractNodePropertiesByIDs execute=%d group=%d, want 2/0", len(exec2.executeCalls), len(exec2.groupCalls))
	}
	if !strings.Contains(exec2.executeCalls[0].Cypher, "WHERE n.uid IN $node_ids") {
		t.Fatalf("anchored property retract missing identity anchor:\n%s", exec2.executeCalls[0].Cypher)
	}

	// Fail-closed validation checks.
	if err := writer2.RetractNodeProperties(context.Background(), NodePropertyRetractSpec{
		Label: "CloudResource", Properties: []string{"p"}, ProvenancePrefix: "posture_", ScopeIDs: []string{"s1"},
	}); err == nil {
		t.Fatal("RetractNodeProperties without evidence_source = nil, want error")
	}
	if err := writer2.RetractNodeProperties(context.Background(), NodePropertyRetractSpec{
		Label: "CloudResource", ProvenancePrefix: "posture_", ScopeIDs: []string{"s1"}, EvidenceSource: "reducer/x",
	}); err == nil {
		t.Fatal("RetractNodeProperties without properties = nil, want error")
	}
}

func TestGenericNodePropertyWriterRequiresNonEmptyProvenancePrefix(t *testing.T) {
	t.Parallel()

	prov := Provenance{
		ScopeID:        "scope-1",
		GenerationID:   "gen-1",
		EvidenceSource: "reducer/posture",
		TruthLevel:     TruthLevelDerived,
	}

	invalidPrefixes := []struct {
		name   string
		prefix string
	}{
		{name: "empty", prefix: ""},
		{name: "whitespace", prefix: "   "},
		{name: "leading whitespace", prefix: " posture_"},
		{name: "invalid identifier chars", prefix: "bad-prefix_"},
	}

	for _, tc := range invalidPrefixes {
		t.Run("write/"+tc.name, func(t *testing.T) {
			t.Parallel()
			exec := &recordingGroupExecutor{}
			w := NewGenericNodePropertyWriter(exec, 100)
			err := w.WriteNodeProperties(context.Background(), NodePropertyWriteSpec{
				Label:            "CloudResource",
				IdentityKeys:     []string{"uid"},
				Properties:       []string{"posture_state"},
				ProvenancePrefix: tc.prefix,
			}, []map[string]any{{"uid": "u1", "posture_state": "ok"}}, prov)
			if err == nil {
				t.Fatalf("WriteNodeProperties(ProvenancePrefix=%q) = nil, want error", tc.prefix)
			}
			if len(exec.executeCalls) != 0 || len(exec.groupCalls) != 0 {
				t.Fatalf("WriteNodeProperties(ProvenancePrefix=%q) executed %d/%d calls on validation failure, want 0/0",
					tc.prefix, len(exec.executeCalls), len(exec.groupCalls))
			}
		})

		t.Run("retract/"+tc.name, func(t *testing.T) {
			t.Parallel()
			exec := &recordingGroupExecutor{}
			w := NewGenericNodePropertyWriter(exec, 100)
			err := w.RetractNodeProperties(context.Background(), NodePropertyRetractSpec{
				Label:            "CloudResource",
				Properties:       []string{"posture_state"},
				ProvenancePrefix: tc.prefix,
				ScopeIDs:         []string{"scope-1"},
				EvidenceSource:   "reducer/posture",
			})
			if err == nil {
				t.Fatalf("RetractNodeProperties(ProvenancePrefix=%q) = nil, want error", tc.prefix)
			}
			if len(exec.executeCalls) != 0 || len(exec.groupCalls) != 0 {
				t.Fatalf("RetractNodeProperties(ProvenancePrefix=%q) executed %d/%d calls on validation failure, want 0/0",
					tc.prefix, len(exec.executeCalls), len(exec.groupCalls))
			}
		})

		t.Run("retract_by_ids/"+tc.name, func(t *testing.T) {
			t.Parallel()
			exec := &recordingGroupExecutor{}
			w := NewGenericNodePropertyWriter(exec, 100)
			err := w.RetractNodePropertiesByIDs(context.Background(), NodePropertyRetractSpec{
				Label:            "CloudResource",
				IdentityKey:      "uid",
				Properties:       []string{"posture_state"},
				ProvenancePrefix: tc.prefix,
				ScopeIDs:         []string{"scope-1"},
				EvidenceSource:   "reducer/posture",
			}, []string{"u1"})
			if err == nil {
				t.Fatalf("RetractNodePropertiesByIDs(ProvenancePrefix=%q) = nil, want error", tc.prefix)
			}
			if len(exec.executeCalls) != 0 || len(exec.groupCalls) != 0 {
				t.Fatalf("RetractNodePropertiesByIDs(ProvenancePrefix=%q) executed %d/%d calls on validation failure, want 0/0",
					tc.prefix, len(exec.executeCalls), len(exec.groupCalls))
			}
		})
	}

	// Primary unprefixed provenance keys cannot be targeted via Properties either.
	t.Run("reject primary provenance property in write and retract", func(t *testing.T) {
		t.Parallel()
		exec := &recordingGroupExecutor{}
		w := NewGenericNodePropertyWriter(exec, 100)
		if err := w.WriteNodeProperties(context.Background(), NodePropertyWriteSpec{
			Label:            "CloudResource",
			IdentityKeys:     []string{"uid"},
			Properties:       []string{PropScopeID},
			ProvenancePrefix: "posture_",
		}, []map[string]any{{"uid": "u1", PropScopeID: "s1"}}, prov); err == nil {
			t.Fatal("WriteNodeProperties(Properties=[scope_id]) = nil, want error")
		}
		if err := w.RetractNodeProperties(context.Background(), NodePropertyRetractSpec{
			Label:            "CloudResource",
			Properties:       []string{PropEvidenceSource},
			ProvenancePrefix: "posture_",
			ScopeIDs:         []string{"scope-1"},
			EvidenceSource:   "reducer/posture",
		}); err == nil {
			t.Fatal("RetractNodeProperties(Properties=[evidence_source]) = nil, want error")
		}
		if len(exec.executeCalls) != 0 || len(exec.groupCalls) != 0 {
			t.Fatalf("executed %d/%d calls on primary-provenance rejection, want 0/0", len(exec.executeCalls), len(exec.groupCalls))
		}
	})
}

func TestGenericNodePropertyWriterIdentityKeyGroupValidation(t *testing.T) {
	t.Parallel()

	prov := Provenance{ScopeID: "scope-1", EvidenceSource: "reducer/test", TruthLevel: TruthLevelDerived}

	// Reject partial composite key (Function{name}) and cross-group mix (Repository{id, path}).
	rejectCases := []struct {
		name string
		spec NodePropertyWriteSpec
		row  map[string]any
	}{
		{
			name: "Function partial key name only",
			spec: NodePropertyWriteSpec{Label: "Function", IdentityKeys: []string{"name"}, Properties: []string{"tag"}, ProvenancePrefix: "posture_"},
			row:  map[string]any{"name": "fn", "tag": "v"},
		},
		{
			name: "Repository cross-group mix id and path",
			spec: NodePropertyWriteSpec{Label: "Repository", IdentityKeys: []string{"id", "path"}, Properties: []string{"tag"}, ProvenancePrefix: "posture_"},
			row:  map[string]any{"id": "r1", "path": "/r1", "tag": "v"},
		},
	}
	for _, tc := range rejectCases {
		t.Run("reject/"+tc.name, func(t *testing.T) {
			t.Parallel()
			exec := &recordingExecutor{}
			w := NewGenericNodePropertyWriter(exec, 100)
			if err := w.WriteNodeProperties(context.Background(), tc.spec, []map[string]any{tc.row}, prov); err == nil {
				t.Fatalf("WriteNodeProperties(%s) = nil, want uniqueness-group rejection", tc.name)
			}
			if len(exec.calls) != 0 {
				t.Fatalf("executed %d calls on validation failure, want 0", len(exec.calls))
			}
		})
	}

	// Accept complete uniqueness groups for Function and Repository.
	acceptCases := []struct {
		name string
		spec NodePropertyWriteSpec
		row  map[string]any
	}{
		{
			name: "Function uid",
			spec: NodePropertyWriteSpec{Label: "Function", IdentityKeys: []string{"uid"}, Properties: []string{"tag"}, ProvenancePrefix: "posture_"},
			row:  map[string]any{"uid": "fn-1", "tag": "v"},
		},
		{
			name: "Function composite key",
			spec: NodePropertyWriteSpec{Label: "Function", IdentityKeys: []string{"name", "path", "line_number"}, Properties: []string{"tag"}, ProvenancePrefix: "posture_"},
			row:  map[string]any{"name": "fn", "path": "a.go", "line_number": 12, "tag": "v"},
		},
		{
			name: "Repository id",
			spec: NodePropertyWriteSpec{Label: "Repository", IdentityKeys: []string{"id"}, Properties: []string{"tag"}, ProvenancePrefix: "posture_"},
			row:  map[string]any{"id": "r1", "tag": "v"},
		},
		{
			name: "Repository path",
			spec: NodePropertyWriteSpec{Label: "Repository", IdentityKeys: []string{"path"}, Properties: []string{"tag"}, ProvenancePrefix: "posture_"},
			row:  map[string]any{"path": "/r1", "tag": "v"},
		},
	}
	for _, tc := range acceptCases {
		t.Run("accept/"+tc.name, func(t *testing.T) {
			t.Parallel()
			exec := &recordingExecutor{}
			w := NewGenericNodePropertyWriter(exec, 100)
			if err := w.WriteNodeProperties(context.Background(), tc.spec, []map[string]any{tc.row}, prov); err != nil {
				t.Fatalf("WriteNodeProperties(%s) error = %v", tc.name, err)
			}
			if len(exec.calls) != 1 {
				t.Fatalf("len(calls) = %d, want 1", len(exec.calls))
			}
		})
	}

	// RetractNodePropertiesByIDs rejects partial composite key Function{name} and accepts Function{uid}.
	exec := &recordingExecutor{}
	w := NewGenericNodePropertyWriter(exec, 100)
	if err := w.RetractNodePropertiesByIDs(context.Background(), NodePropertyRetractSpec{
		Label: "Function", IdentityKey: "name", Properties: []string{"tag"}, ProvenancePrefix: "posture_",
		ScopeIDs: []string{"s1"}, EvidenceSource: "reducer/test",
	}, []string{"fn"}); err == nil {
		t.Fatal("RetractNodePropertiesByIDs(Function{name}) = nil, want uniqueness-group error")
	}
	if err := w.RetractNodePropertiesByIDs(context.Background(), NodePropertyRetractSpec{
		Label: "Function", IdentityKey: "uid", Properties: []string{"tag"}, ProvenancePrefix: "posture_",
		ScopeIDs: []string{"s1"}, EvidenceSource: "reducer/test",
	}, []string{"fn-1"}); err != nil {
		t.Fatalf("RetractNodePropertiesByIDs(Function{uid}) error = %v", err)
	}
}
