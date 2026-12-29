// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ec2instance

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/reducer/cloudjoin"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/factload"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
	"github.com/eshu-hq/eshu/go/internal/reducer/schemadecode"
)

// EC2InstanceNodeRetracter deletes globally-dead EC2 instance node uids
// under the owner-ledger gate (graphowner.EC2InstanceRetracter in
// production). Like the shared cloud retracter it MUST be idempotent and
// MUST only delete uids the global posture-tuple live-check proved dead in
// every scope. A nil retracter is a no-op so the domain stays safe to
// register before the retract slice is wired.
type EC2InstanceNodeRetracter interface {
	RetractDeadEC2InstanceNodes(
		ctx context.Context,
		candidates []reducercontract.EC2PostureCandidate,
		evidenceSource string,
	) (retracted int, err error)
}

// retractDeadEC2InstanceNodes runs one EC2 generation-diff retract: it
// resolves the scope's predecessor generation, extracts that generation's
// posture rows, and hands the predecessor-only rows to the globally-gated
// retracter as posture candidates in sorted uid order. The semantics mirror
// the shared cloud helper: nil seams skip, no predecessor or an empty diff
// issues no call, and any other failure returns an error so the durable
// queue retries the whole intent.
func retractDeadEC2InstanceNodes(
	ctx context.Context,
	loader factload.FactLoader,
	priorGeneration reducercontract.PriorGenerationID,
	retracter EC2InstanceNodeRetracter,
	scopeID string,
	generationID string,
	currentRows []map[string]any,
	evidenceSource string,
) (int, error) {
	if retracter == nil || priorGeneration == nil {
		return 0, nil
	}
	prior, found, err := priorGeneration(ctx, scopeID, generationID)
	if err != nil {
		return 0, fmt.Errorf("resolve prior generation for ec2 instance retract: %w", err)
	}
	if !found {
		return 0, nil
	}
	priorEnvelopes, err := factload.LoadFactsForKinds(
		ctx, loader, scopeID, prior, []string{cloud.EC2InstancePostureFactKind},
	)
	if err != nil {
		return 0, fmt.Errorf("load prior generation posture facts for ec2 instance retract: %w", err)
	}
	priorRows, _, _, err := ExtractEC2InstanceNodeRowsWithSkips(priorEnvelopes)
	if err != nil {
		return 0, fmt.Errorf("extract prior generation uids for ec2 instance retract: %w", err)
	}
	current := make(map[string]struct{}, len(currentRows))
	for _, row := range currentRows {
		if uid, _ := row["uid"].(string); uid != "" {
			current[uid] = struct{}{}
		}
	}
	rawRegions := ec2RawPostureRegionsByUID(priorEnvelopes)
	candidates := make([]reducercontract.EC2PostureCandidate, 0, len(priorRows))
	for _, row := range priorRows {
		uid, _ := row["uid"].(string)
		if uid == "" {
			continue
		}
		if _, ok := current[uid]; ok {
			continue
		}
		candidates = append(candidates, ec2PostureCandidateFromRow(uid, row, rawRegions[uid]))
	}
	if len(candidates) == 0 {
		return 0, nil
	}
	sort.Slice(candidates, func(i, j int) bool { return candidates[i].UID < candidates[j].UID })
	retracted, err := retracter.RetractDeadEC2InstanceNodes(ctx, candidates, evidenceSource)
	if err != nil {
		return 0, fmt.Errorf("retract dead ec2 instance nodes: %w", err)
	}
	return retracted, nil
}

// ec2RawPostureRegionsByUID preserves each prior posture fact's raw trimmed
// region keyed by canonical uid. Persisted EC2Instance rows lowercase region
// for facet aggregation (#13513), while the Postgres global liveness probe
// compares exact raw payload->>'region' casing; passing the raw posture region
// keeps liveness matching exact across scopes.
func ec2RawPostureRegionsByUID(envelopes []facts.Envelope) map[string]string {
	winning := make(map[string]map[string]any, len(envelopes))
	for _, env := range envelopes {
		if env.FactKind != cloud.EC2InstancePostureFactKind || env.IsTombstone {
			continue
		}
		posture, err := schemadecode.DecodeEC2InstancePosture(env)
		if err != nil {
			continue
		}
		resourceID := payloadcore.DerefString(posture.InstanceID)
		if resourceID == "" {
			resourceID = payloadcore.DerefString(posture.ARN)
		}
		if resourceID == "" {
			continue
		}
		resourceType := payloadcore.DerefString(posture.ResourceType)
		if resourceType == "" {
			resourceType = "aws_ec2_instance"
		}
		uid := cloudjoin.CloudResourceUID(posture.AccountID, posture.Region, resourceType, resourceID)
		candidate := map[string]any{
			"region":                        strings.TrimSpace(posture.Region),
			payloadcore.SourceOrderKeyField: payloadcore.SourceOrderKey(env),
		}
		if payloadcore.PreferMaxSourceOrderKey(winning[uid], candidate) {
			winning[uid] = candidate
		}
	}
	out := make(map[string]string, len(winning))
	for uid, row := range winning {
		out[uid] = payloadcore.AnyToString(row["region"])
	}
	return out
}

// ec2PostureCandidateFromRow projects one extracted node row back into the
// posture identity tuple the liveness probe matches. InstanceID carries the
// row's merged resource_id and ARN the row's arn: the probe resolves the
// reference as instance-or-arn with the reader's COALESCE semantics, which is
// exact for all three row shapes (instance+arn, arn-only with
// resource_id=arn, instance-only with blank arn).
func ec2PostureCandidateFromRow(uid string, row map[string]any, rawRegion string) reducercontract.EC2PostureCandidate {
	region := rawRegion
	if region == "" {
		region = payloadcore.AnyToString(row["region"])
	}
	return reducercontract.EC2PostureCandidate{
		UID:          uid,
		AccountID:    payloadcore.AnyToString(row["account_id"]),
		Region:       region,
		ResourceType: payloadcore.AnyToString(row["resource_type"]),
		InstanceID:   payloadcore.AnyToString(row["resource_id"]),
		ARN:          payloadcore.AnyToString(row["arn"]),
	}
}
