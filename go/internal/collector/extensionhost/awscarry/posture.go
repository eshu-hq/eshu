// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package awscarry

import (
	"context"
	"errors"
	"sort"
	"strings"

	"github.com/eshu-hq/eshu-sdk/factschema"
	awsv1 "github.com/eshu-hq/eshu-sdk/factschema/aws/v1"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/facts/envelope"
	"github.com/eshu-hq/eshu/go/internal/reducer/aws/endpoint/join"
	secfinding "github.com/eshu-hq/eshu/go/internal/security/finding"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

// postureService is the one service whose read emits posture rows.
const postureService = "inspector2"

// A posture read cut short (eshu-hq/eshu#12540) keeps the rows it had read, so
// the generation holds fewer cloud_resource_vulnerability_posture rows than the
// service has. The reducer treats a generation's posture rows as complete and
// prunes the rest, so the host carries the prior rows the claim did not re-emit.
// Only posture rows carry, because the rest of the service answered. Each row
// has its own age bound, so a stale row drops without taking fresh rows with it.

// DecidePostureCuts returns the services and regions whose vulnerability
// posture read the new generation reports cut: an aws_warning with
// warning_kind loader_failed and attributes.effect "posture-truncated". The
// effect alone separates a cut from a whole-service failure, so every
// error_class counts and the class only labels the cut. A pair already in
// failed, the whole-service slices, is left out, because a slice carries every
// kind of that service and region, posture rows included. The result is sorted
// by service then region. Undecodable warnings are skipped; DecideSlices counts
// them. A warning the finding reducer would not count for scopeID, one for
// another account (it quarantines those) or for a service the scope's
// dedicated slice does not cover, is not a cut either: the reducer would not
// replace the posture set for it. An unparsed scope skips both checks, as it
// does in the reducer.
func DecidePostureCuts(scopeID string, own []facts.Envelope, failed []Slice) []Slice {
	scopeAccount, _, rawSlice, _ := join.ParseAWSScopeID(scopeID)
	scopeSlice := secfinding.DedicatedServiceSlice(rawSlice)
	candidates := make(map[sliceKey]sliceFailure)
	for _, envelope := range own {
		if envelope.FactKind != cloud.AWSWarningFactKind || envelope.IsTombstone {
			continue
		}
		warning, err := factschema.DecodeAWSWarning(factenvelope.FactSchemaFromInternal(envelope))
		if err != nil {
			continue
		}
		key, failure, ok := postureCut(warning)
		if !ok || !secfinding.WarningAccountMatches(warning.AccountID, scopeAccount) ||
			!secfinding.WarningCoversSlice(key.service, scopeSlice) {
			continue
		}
		if existing, seen := candidates[key]; !seen || failure.less(existing) {
			candidates[key] = failure
		}
	}
	for _, slice := range failed {
		if service, ok := secfinding.WarningCoverageService(slice.ServiceKind); ok && service == postureService {
			delete(candidates, sliceKey{service: postureService, region: slice.Region})
		}
	}
	var cuts []Slice
	for key, failure := range candidates {
		cuts = append(cuts, Slice{
			ServiceKind: key.service, Region: key.region, ErrorClass: failure.class, ErrorCode: failure.code,
		})
	}
	sort.Slice(cuts, func(i, j int) bool {
		if cuts[i].ServiceKind != cuts[j].ServiceKind {
			return cuts[i].ServiceKind < cuts[j].ServiceKind
		}
		return cuts[i].Region < cuts[j].Region
	})
	return cuts
}

// postureCut reports the service, region, class, and provider error code of a
// decoded warning that marks a cut posture read.
func postureCut(warning awsv1.Warning) (sliceKey, sliceFailure, bool) {
	if warning.WarningKind != awsv1.WarningKindLoaderFailed {
		return sliceKey{}, sliceFailure{}, false
	}
	if effect, _ := warning.Attributes["effect"].(string); effect != cloud.AWSWarningEffectPostureTruncated {
		return sliceKey{}, sliceFailure{}, false
	}
	if warning.ServiceKind == nil || warning.Region == "" {
		return sliceKey{}, sliceFailure{}, false
	}
	// Only Inspector2 emits posture rows. The source read matches source_service
	// exactly, so a cut names the canonical inspector2 the rows carry; a cut
	// naming another service would carry nothing.
	service, ok := secfinding.WarningCoverageService(*warning.ServiceKind)
	if !ok || service != postureService {
		return sliceKey{}, sliceFailure{}, false
	}
	var class string
	if warning.ErrorClass != nil {
		class = *warning.ErrorClass
	}
	code, _ := warning.Attributes["error_code"].(string)
	return sliceKey{service: service, region: warning.Region}, sliceFailure{class: class, code: code}, true
}

// postureSelectors reads only posture rows for a cut posture read.
func postureSelectors() []KindSelector {
	key, _ := serviceKeyFor(cloud.ResourceVulnerabilityPostureFactKind)
	return []KindSelector{{FactKind: cloud.ResourceVulnerabilityPostureFactKind, ServiceKeyField: string(key)}}
}

// postureIdentity is what the finding reducer keys a posture node and its store
// row on (finding.ComputePostureUID): provider, source_service, and region
// compare without case, and every field is trimmed. Two rows with one identity
// are one resource, whatever their stable keys.
type postureIdentity struct {
	provider, sourceService, accountID, region, resourceType, resourceID string
}

func postureIdentityOf(payload map[string]any) postureIdentity {
	field := func(name string) string {
		value, _ := payload[name].(string)
		return strings.TrimSpace(value)
	}
	return postureIdentity{
		provider:      strings.ToLower(field("provider")),
		sourceService: strings.ToLower(field("source_service")),
		accountID:     field("account_id"),
		region:        strings.ToLower(field("region")),
		resourceType:  field("resource_type"),
		resourceID:    field("resource_id"),
	}
}

// emittedPostures indexes the resources the claim emitted posture rows for.
func emittedPostures(own []facts.Envelope) map[postureIdentity]struct{} {
	emitted := make(map[postureIdentity]struct{})
	for _, envelope := range own {
		if envelope.FactKind == cloud.ResourceVulnerabilityPostureFactKind {
			emitted[postureIdentityOf(envelope.Payload)] = struct{}{}
		}
	}
	return emitted
}

// carryCuts returns the posture rows to carry for cuts, with one marker per cut
// that carried a row. A row the claim already holds is skipped, by stable key
// (taken, which it extends) or posture identity (emitted). Each row has its own
// age bound; see outlived.
func (c *Carrier) carryCuts(
	ctx context.Context, item workflow.WorkItem, source Source, cuts []Slice,
	taken map[string]struct{}, emitted map[postureIdentity]struct{}, admit Admit,
) ([]facts.Envelope, []Marker, error) {
	now := c.now()
	tallies := make([]rowTally, len(cuts))
	var carried []facts.Envelope
	denied := 0
	for _, stored := range source.Facts {
		if stored.SliceIndex < 0 || stored.SliceIndex >= len(cuts) {
			return nil, nil, &SourceReadError{Err: errors.New("source row names an unknown posture cut")}
		}
		tally := &tallies[stored.SliceIndex]
		identity := stored.FactKind + "\x00" + stored.StableFactKey
		_, keyTaken := taken[identity]
		_, resourceEmitted := emitted[postureIdentityOf(stored.Payload)]
		if keyTaken || resourceEmitted {
			tally.reemitted++
			continue
		}
		if admit != nil {
			allowed, err := admit(stored.FactKind, stored.SchemaVersion)
			if err != nil {
				return nil, nil, &GrantReadError{Err: err}
			}
			if !allowed {
				denied++
				tally.denied++
				continue
			}
		}
		taken[identity] = struct{}{}
		observed := stored.ObservedAt.UTC()
		stale := outlived(observed, now, c.maxAge)
		tally.add(observed, stale)
		if !stale {
			carried = append(carried, c.rebind(item, stored))
		}
	}
	c.warnDenied(ctx, item, source.GenerationID, denied)
	var markers []Marker
	for i, cut := range cuts {
		marker := Marker{
			ServiceKind: cut.ServiceKind, Region: cut.Region, ErrorClass: cut.ErrorClass,
			SourceGenerationID: source.GenerationID, CarriedFacts: tallies[i].carried,
			OldestObservedAt: tallies[i].oldestCarried, Effect: cloud.AWSWarningEffectPostureTruncated,
		}
		c.recordDecision(ctx, item, cut, marker, tallies[i], now)
		if marker.CarriedFacts > 0 {
			markers = append(markers, marker)
		}
	}
	return carried, markers, nil
}
