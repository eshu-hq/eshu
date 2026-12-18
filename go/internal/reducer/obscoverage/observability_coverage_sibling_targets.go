// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package obscoverage

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/reducer/cloudjoin"
	"github.com/eshu-hq/eshu/go/internal/reducer/schemadecode"
)

// loadCrossScopeTargetResources loads sibling-service aws_resource facts for
// the alarm dimension keys in a cloudwatch-slice generation (#12977). AWS
// collector scopes are partitioned per service
// (aws:<account>:<region>:<service_kind>), so a cloudwatch scope holds the
// aws_cloudwatch_alarm objects and their cloudwatch_alarm_observes_metric
// relationships but zero aws_lambda_function (or other monitored-service)
// facts; without this join, index.targets.resolve always misses and no
// AWS_COVERS_alarm edge ever materializes in production.
//
// It mirrors AWSRelationshipMaterializationHandler.loadSiblingTargetResources
// (#12221): the loader reads only active, node-committed sibling scopes
// sharing the intent's exact (account_id, region), and the handler re-fences
// every replayed envelope to that same pair before merging, so a misbehaving
// loader can never cross-link coverage across accounts or regions. Non-AWS
// scopes, a nil loader, and generations without alarm dimension keys all
// short-circuit to no extra facts without calling the loader.
//
// A loader storage failure is returned (the intent fails retryable) rather
// than classifying against a partial target set, which would understate
// coverage or flip exact decisions to gaps.
func loadCrossScopeTargetResources(
	ctx context.Context,
	loader cloudjoin.SiblingTargetLoader,
	intentScopeID string,
	envelopes []facts.Envelope,
) ([]facts.Envelope, error) {
	if loader == nil {
		return nil, nil
	}
	accountID, region, _, ok := cloudjoin.ParseAWSScopeID(intentScopeID)
	if !ok {
		return nil, nil
	}
	keys := collectAlarmDimensionKeys(envelopes)
	if len(keys) == 0 {
		return nil, nil
	}
	snapshot, err := loader.LoadSiblingTargets(ctx, cloudjoin.SiblingTargetRequest{
		AccountID:      accountID,
		Region:         region,
		ExcludeScopeID: intentScopeID,
		TargetKeys:     keys,
	})
	if err != nil {
		return nil, fmt.Errorf("load sibling observability coverage targets: %w", err)
	}
	return fenceSiblingTargetEnvelopes(snapshot, accountID, region), nil
}

// collectAlarmDimensionKeys extracts the sorted, deduplicated monitored-target
// identities every cloudwatch_alarm_observes_metric relationship in the
// generation names — the same alarmDimensionTargetKeys the coverage index
// resolves. Relationships that fail to decode (or whose dimension attributes
// are malformed) contribute no keys here; the classifier quarantines them
// downstream with input_invalid visibility, so key collection stays silent.
func collectAlarmDimensionKeys(envelopes []facts.Envelope) []string {
	keySet := make(map[string]struct{})
	for _, env := range envelopes {
		if env.FactKind != cloud.AWSRelationshipFactKind {
			continue
		}
		relationship, err := schemadecode.DecodeAWSRelationship(env)
		if err != nil || relationship.RelationshipType != relAlarmObservesMetric {
			continue
		}
		keys, err := alarmDimensionTargetKeys(relationship)
		if err != nil {
			continue
		}
		for _, key := range keys {
			if trimmed := strings.TrimSpace(key); trimmed != "" {
				keySet[trimmed] = struct{}{}
			}
		}
	}
	if len(keySet) == 0 {
		return nil
	}
	keys := make([]string, 0, len(keySet))
	for key := range keySet {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// fenceSiblingTargetEnvelopes keeps only the replayed aws_resource envelopes
// that decode to the intent's exact (accountID, region), in deterministic
// scope order. The production loader's SQL already isolates to that pair;
// this fence is defense in depth so cross-account or cross-region facts can
// never become coverage targets. An envelope that fails to decode is dropped:
// its own scope already quarantined it as input_invalid, and undecodable bytes
// carry no proven (account_id, region), so keeping them would let evidence
// bypass the fence into a foreign scope's quarantine signal. Tombstoned
// siblings pass through because the classifier treats tombstoned-only matches
// as stale drift signal.
func fenceSiblingTargetEnvelopes(snapshot cloudjoin.SiblingTargetSnapshot, accountID, region string) []facts.Envelope {
	if len(snapshot.Resources) == 0 {
		return nil
	}
	scopeIDs := make([]string, 0, len(snapshot.Resources))
	for scopeID := range snapshot.Resources {
		scopeIDs = append(scopeIDs, scopeID)
	}
	sort.Strings(scopeIDs)
	var fenced []facts.Envelope
	for _, scopeID := range scopeIDs {
		for _, env := range snapshot.Resources[scopeID] {
			if env.FactKind != cloud.AWSResourceFactKind {
				continue
			}
			resource, err := schemadecode.DecodeAWSResource(env)
			if err != nil {
				continue
			}
			if resource.AccountID != accountID || resource.Region != region {
				continue
			}
			fenced = append(fenced, env)
		}
	}
	return fenced
}
