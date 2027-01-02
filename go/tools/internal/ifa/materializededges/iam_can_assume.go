// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package materializededges

import (
	"fmt"
	"path/filepath"
	"reflect"

	"github.com/eshu-hq/eshu/go/internal/correlation/pack/evaluator"
	"github.com/eshu-hq/eshu/go/internal/facts"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

const iamCanAssumeFamily = "iam_can_assume"

const iamCanAssumeRelationshipType = "CAN_ASSUME"

const iamCanAssumeExpectedEdgesRelPath = "go/tools/internal/ifa/testdata/iamcanassume/ifa-iam-can-assume-family-expected-edges.json"

func iamCanAssumeExpectedEdgesPath(repoRoot string) string {
	return filepath.Join(repoRoot, iamCanAssumeExpectedEdgesRelPath)
}

func resolveIAMCanAssumeMaterializedEdges(fixture any, expectedEdgesPath string) (bool, string) {
	name, envelopes, problem := iamCanAssumeFixtureFacts(fixture)
	if problem != "" {
		return false, problem
	}
	expected, registry, problem := loadDirectFamilyExpectedEdges(
		expectedEdgesPath, iamCanAssumeFamily, name,
	)
	if problem != "" {
		return false, problem
	}
	if len(envelopes) == 0 {
		return false, fmt.Sprintf("fixture %q: carries no facts", name)
	}
	_, intents, err := evaluateBundledRulePackEdges(reducercontract.DomainIAMCanAssumeMaterialization, envelopes)
	if err != nil {
		return false, fmt.Sprintf("fixture %q: %v", name, err)
	}
	if len(intents) == 0 {
		return false, fmt.Sprintf("fixture %q: bundled iam_can_assume pack produced zero CAN_ASSUME edges", name)
	}
	for index, in := range intents {
		if in.Label != iamCanAssumeRelationshipType {
			return false, fmt.Sprintf("fixture %q: edge %d carries type %q, want %q", name, index, in.Label, iamCanAssumeRelationshipType)
		}
	}
	actual := iamCanAssumeIntentsToExpectedEdges(intents)
	if mismatch := compareDirectFamilyExpectedEdges(name, iamCanAssumeFamily, expected, actual); mismatch != "" {
		return false, mismatch
	}
	return true, fmt.Sprintf(
		"fixture %q: bundled iam_can_assume pack reproduces the expected %d-edge CAN_ASSUME set exactly across all %d registry type(s) and %d fact envelope(s)",
		name, len(expected), len(registry), len(envelopes),
	)
}

func iamCanAssumeFixtureFacts(fixture any) (string, []facts.Envelope, string) {
	value := reflect.ValueOf(fixture)
	if !value.IsValid() {
		return "", nil, "iam_can_assume fixture is missing"
	}
	if value.Kind() == reflect.Pointer {
		if value.IsNil() {
			return "", nil, "iam_can_assume fixture is missing"
		}
		value = value.Elem()
	}
	if value.Kind() != reflect.Struct {
		return "", nil, "iam_can_assume fixture is not a scenario envelope"
	}
	nameField := value.FieldByName("Name")
	factsField := value.FieldByName("Facts")
	if !nameField.IsValid() || nameField.Kind() != reflect.String || !factsField.IsValid() {
		return "", nil, "iam_can_assume fixture is missing Name or Facts"
	}
	envelopes, ok := factsField.Interface().([]facts.Envelope)
	if !ok {
		return "", nil, "iam_can_assume fixture Facts are not fact envelopes"
	}
	return nameField.String(), envelopes, ""
}

func iamCanAssumeIntentsToExpectedEdges(intents []evaluator.Intent) []ExpectedEdge {
	edges := make([]ExpectedEdge, 0, len(intents))
	for _, in := range intents {
		edges = append(edges, ExpectedEdge{
			RelationshipType: in.Label,
			SourceEntityID:   in.From,
			TargetEntityID:   in.To,
			// The pack keys its CAN_ASSUME MERGE on writer_key, so the
			// relationship identity is whatever writer_key the pack emits.
			Identity: map[string]string{"writer_key": in.Properties["writer_key"]},
			Properties: map[string]string{
				"principal_kind":  in.Properties["principal_kind"],
				"resolution_mode": in.Properties["resolution_mode"],
			},
		})
	}
	return edges
}
