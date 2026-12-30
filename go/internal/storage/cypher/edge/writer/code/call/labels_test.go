// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package call_test

import (
	"context"
	"strings"
	"testing"

	edgewriter "github.com/eshu-hq/eshu/go/internal/storage/cypher/edge/writer"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/testkit"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	sharedintent "github.com/eshu-hq/eshu/go/internal/reducer/intents/shared/model"
)

func TestEdgeWriterWriteEdgesCodeCallsUsesExactEndpointLabels(t *testing.T) {
	t.Parallel()

	executor := &testkit.RecordingExecutor{}
	writer := edgewriter.NewEdgeWriter(executor, 0)

	rows := []sharedintent.Row{
		{
			IntentID:     "i1",
			RepositoryID: "repo-1",
			Payload: map[string]any{
				"caller_entity_id":   "content-entity:caller",
				"caller_entity_type": "Function",
				"callee_entity_id":   "content-entity:callee",
				"callee_entity_type": "Function",
			},
		},
	}

	if _, err := writer.WriteEdges(context.Background(), reducercontract.DomainCodeCalls, rows, "parser/code-calls"); err != nil {
		t.Fatalf("WriteEdges() error = %v", err)
	}
	if got, want := len(executor.Calls), 1; got != want {
		t.Fatalf("executor calls = %d, want %d", got, want)
	}
	cypher := executor.Calls[0].Cypher
	if !strings.Contains(cypher, "MATCH (source:Function {uid: row.caller_entity_id})") {
		t.Fatalf("cypher = %q, want Function source uid anchor", cypher)
	}
	if !strings.Contains(cypher, "MATCH (target:Function {uid: row.callee_entity_id})") {
		t.Fatalf("cypher = %q, want Function target uid anchor", cypher)
	}
	if strings.Contains(cypher, "Function|Class|File") {
		t.Fatalf("cypher = %q, want no multi-label fallback for typed endpoints", cypher)
	}
}

func TestEdgeWriterWriteEdgesCodeCallsUsesExactInterfaceEndpointLabels(t *testing.T) {
	t.Parallel()

	executor := &testkit.RecordingExecutor{}
	writer := edgewriter.NewEdgeWriter(executor, 0)

	rows := []sharedintent.Row{
		{
			IntentID:     "i1",
			RepositoryID: "repo-1",
			Payload: map[string]any{
				"caller_entity_id":   "content-entity:caller",
				"caller_entity_type": "Function",
				"callee_entity_id":   "content-entity:callee",
				"callee_entity_type": "Interface",
			},
		},
	}

	if _, err := writer.WriteEdges(context.Background(), reducercontract.DomainCodeCalls, rows, "parser/code-calls"); err != nil {
		t.Fatalf("WriteEdges() error = %v", err)
	}
	if got, want := len(executor.Calls), 1; got != want {
		t.Fatalf("executor calls = %d, want %d", got, want)
	}
	cypher := executor.Calls[0].Cypher
	if !strings.Contains(cypher, "MATCH (source:Function {uid: row.caller_entity_id})") {
		t.Fatalf("cypher = %q, want Function source uid anchor", cypher)
	}
	if !strings.Contains(cypher, "MATCH (target:Interface {uid: row.callee_entity_id})") {
		t.Fatalf("cypher = %q, want Interface target uid anchor", cypher)
	}
	if strings.Contains(cypher, "Function|Class|File") {
		t.Fatalf("cypher = %q, want no multi-label fallback for typed interface endpoints", cypher)
	}
}

func TestEdgeWriterWriteEdgesCodeCallsFallsBackWhenEndpointLabelsMissing(t *testing.T) {
	t.Parallel()

	executor := &testkit.RecordingExecutor{}
	writer := edgewriter.NewEdgeWriter(executor, 0)

	rows := []sharedintent.Row{
		{
			IntentID:     "i1",
			RepositoryID: "repo-1",
			Payload: map[string]any{
				"caller_entity_id": "content-entity:caller",
				"callee_entity_id": "content-entity:callee",
			},
		},
	}

	if _, err := writer.WriteEdges(context.Background(), reducercontract.DomainCodeCalls, rows, "parser/code-calls"); err != nil {
		t.Fatalf("WriteEdges() error = %v", err)
	}
	if got, want := len(executor.Calls), 1; got != want {
		t.Fatalf("executor calls = %d, want %d", got, want)
	}
	if cypher := executor.Calls[0].Cypher; !strings.Contains(cypher, "source:Function|Class|File") {
		t.Fatalf("cypher = %q, want multi-label fallback for legacy rows", cypher)
	}
}

func TestEdgeWriterWriteEdgesCodeReferencesUsesExactEndpointLabels(t *testing.T) {
	t.Parallel()

	executor := &testkit.RecordingExecutor{}
	writer := edgewriter.NewEdgeWriter(executor, 0)

	rows := []sharedintent.Row{
		{
			IntentID:     "i1",
			RepositoryID: "repo-1",
			Payload: map[string]any{
				"caller_entity_id":   "content-entity:caller",
				"caller_entity_type": "File",
				"callee_entity_id":   "content-entity:target",
				"callee_entity_type": "TypeAlias",
				"relationship_type":  "REFERENCES",
			},
		},
	}

	if _, err := writer.WriteEdges(context.Background(), reducercontract.DomainCodeCalls, rows, "parser/code-calls"); err != nil {
		t.Fatalf("WriteEdges() error = %v", err)
	}
	if got, want := len(executor.Calls), 1; got != want {
		t.Fatalf("executor calls = %d, want %d", got, want)
	}
	cypher := executor.Calls[0].Cypher
	if !strings.Contains(cypher, "MATCH (source:File {uid: row.caller_entity_id})") {
		t.Fatalf("cypher = %q, want File source uid anchor", cypher)
	}
	if !strings.Contains(cypher, "MATCH (target:TypeAlias {uid: row.callee_entity_id})") {
		t.Fatalf("cypher = %q, want TypeAlias target uid anchor", cypher)
	}
	if strings.Contains(cypher, "Function|Class|Struct|Interface|TypeAlias|File") {
		t.Fatalf("cypher = %q, want no multi-label fallback for typed reference endpoints", cypher)
	}
}

func TestEdgeWriterWriteEdgesInstantiatesUsesExactEndpointLabels(t *testing.T) {
	t.Parallel()

	executor := &testkit.RecordingExecutor{}
	writer := edgewriter.NewEdgeWriter(executor, 0)

	rows := []sharedintent.Row{
		{
			IntentID:     "i1",
			RepositoryID: "repo-1",
			Payload: map[string]any{
				"caller_entity_id":   "content-entity:caller",
				"caller_entity_type": "Function",
				"callee_entity_id":   "content-entity:target",
				"callee_entity_type": "Class",
				"relationship_type":  "INSTANTIATES",
			},
		},
	}

	if _, err := writer.WriteEdges(context.Background(), reducercontract.DomainCodeCalls, rows, "parser/code-calls"); err != nil {
		t.Fatalf("WriteEdges() error = %v", err)
	}
	if got, want := len(executor.Calls), 1; got != want {
		t.Fatalf("executor calls = %d, want %d", got, want)
	}
	cypher := executor.Calls[0].Cypher
	if !strings.Contains(cypher, "MATCH (source:Function {uid: row.caller_entity_id})") {
		t.Fatalf("cypher = %q, want Function source uid anchor", cypher)
	}
	if !strings.Contains(cypher, "MATCH (target:Class {uid: row.callee_entity_id})") {
		t.Fatalf("cypher = %q, want Class target uid anchor", cypher)
	}
	if strings.Contains(cypher, "Function|Class|File") || strings.Contains(cypher, "Class|Struct|Enum") {
		t.Fatalf("cypher = %q, want no multi-label fallback for typed INSTANTIATES endpoints", cypher)
	}
}
