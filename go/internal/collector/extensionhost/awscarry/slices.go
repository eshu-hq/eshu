// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package awscarry

import (
	"sort"
	"strings"

	"github.com/eshu-hq/eshu-sdk/factschema"
	awsv1 "github.com/eshu-hq/eshu-sdk/factschema/aws/v1"

	"github.com/eshu-hq/eshu/go/internal/factenvelope"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
)

// GlobalRegion is the region the AWS collector stamps on account-global rows.
// A failed regional service carries its global rows too.
const GlobalRegion = "aws-global"

// loaderFailedEffect is the attributes.effect the AWS collector stamps on a
// whole-service loader failure, as opposed to pagination truncation or a
// token cycle that share the loader_failed warning kind.
const loaderFailedEffect = "loader-failed"

// claimRegionsAttr is the warning attribute naming every AWS region configured
// on the claim, stamped by the collector on loader_failed warnings
// (eshu-hq/eshu#12482).
const claimRegionsAttr = "claim_regions"

// Slice is one service and region whose loader failed transiently in the new
// generation while the generation holds no facts of its own for it.
type Slice struct {
	ServiceKind string
	Region      string
	ErrorClass  string
	// ErrorCode is the provider error code the collector stamped in the
	// warning's attributes.error_code, kept for the slice log only. It never
	// decides carry and never labels a metric.
	ErrorCode string
	// SoleLoader reports that attributes.claim_regions equals [Region],
	// proving this failing loader was the only loader for ServiceKind in the
	// claim (eshu-hq/eshu#12482). A sole-loader slice checks ownership across
	// every region and carries every predecessor row of ServiceKind regardless
	// of payload region, including cross-region Security Hub findings and
	// Trusted Advisor checks/resources.
	SoleLoader bool
}

// transientErrorClasses are the loader error classes that get carried.
// access_denied, permission_denied, not_found, and loader_error describe a
// source truth or a defect, so their slices retract as before.
var transientErrorClasses = map[string]struct{}{
	awsv1.ErrorClassThrottled:      {},
	awsv1.ErrorClassNetworkTimeout: {},
}

type sliceKey struct {
	service string
	region  string
}

// DecideSlices returns the slices the new generation should carry forward,
// sorted by service then region. A slice qualifies when an aws_warning
// decodes through factschema.DecodeAWSWarning with warning_kind
// loader_failed, attributes.effect "loader-failed", a non-empty service_kind,
// and a transient error class, and when no own fact of a carried kind has
// that service and a region in {warning region, GlobalRegion}. rejected
// counts aws_warning facts that failed the typed decode; they never carry.
func DecideSlices(envelopes []facts.Envelope) (slices []Slice, rejected int) {
	candidates := make(map[sliceKey]sliceFailure)
	nonSoleFixedService := make(map[string]struct{})
	for _, envelope := range envelopes {
		if envelope.FactKind != cloud.AWSWarningFactKind || envelope.IsTombstone {
			continue
		}
		warning, err := factschema.DecodeAWSWarning(factenvelope.FactSchemaFromInternal(envelope))
		if err != nil {
			rejected++
			continue
		}
		key, failure, ok := transientLoaderFailure(warning)
		if !ok {
			continue
		}
		if !failure.soleLoader && isSoleLoaderCarriedService(key.service) {
			nonSoleFixedService[key.service] = struct{}{}
		}
		// Two warnings for one slice keep the lexically smallest class, then
		// the smallest code, so the marker never depends on fact order, and
		// intersect SoleLoader so a non-sole-loader warning fails closed.
		if existing, seen := candidates[key]; !seen {
			candidates[key] = failure
		} else {
			sole := existing.soleLoader && failure.soleLoader
			if failure.less(existing) {
				failure.soleLoader = sole
				candidates[key] = failure
			} else {
				existing.soleLoader = sole
				candidates[key] = existing
			}
		}
	}
	if len(candidates) == 0 {
		return nil, rejected
	}
	// Fixed-service kinds (such as trustedadvisor) are account-global and
	// NonCarriedFailureObserver collapses their region to "". Intersect
	// SoleLoader service-wide across regions so any non-sole warning forces
	// SoleLoader=false on every slice of that service and both paths agree.
	for key, failure := range candidates {
		if _, nonSole := nonSoleFixedService[key.service]; nonSole {
			failure.soleLoader = false
			candidates[key] = failure
		}
	}
	owned := ownedServiceFacts(envelopes)
	for key, failure := range candidates {
		if failure.soleLoader {
			if _, ok := owned.byService[key.service]; ok {
				continue
			}
		} else {
			if _, ok := owned.byRegion[key]; ok {
				continue
			}
			// An own aws-global row for the service also blocks a regional slice.
			// This assumes a service's aws-global rows come from one account-wide
			// pass, so an own aws-global row means the service answered in this
			// generation. In collector-aws-cloud at d391ca3 only the IAM loaders
			// stamp aws-global literally; other loaders take the claim region. A
			// service that emitted both regional and aws-global rows from
			// per-region loaders would under-carry: one region's success would
			// block another region's carry and that region's rows would retract.
			// TestDecideSlicesOwnGlobalRowBlocksRegionalSlice pins this.
			if _, ok := owned.byRegion[sliceKey{service: key.service, region: GlobalRegion}]; ok {
				continue
			}
		}
		slices = append(slices, Slice{
			ServiceKind: key.service, Region: key.region, ErrorClass: failure.class,
			ErrorCode: failure.code, SoleLoader: failure.soleLoader,
		})
	}
	sort.Slice(slices, func(i, j int) bool {
		if slices[i].ServiceKind != slices[j].ServiceKind {
			return slices[i].ServiceKind < slices[j].ServiceKind
		}
		return slices[i].Region < slices[j].Region
	})
	return slices, rejected
}

// sliceFailure is the class, provider code, and sole-loader status of one
// slice's loader failure.
type sliceFailure struct {
	class      string
	code       string
	soleLoader bool
}

func (f sliceFailure) less(other sliceFailure) bool {
	if f.class != other.class {
		return f.class < other.class
	}
	return f.code < other.code
}

// canonicalServiceKind folds known service-name spellings onto the canonical
// service key.
func canonicalServiceKind(service string) string {
	if service == "trusted_advisor" {
		return ServiceTrustedAdvisor
	}
	return service
}

// transientLoaderFailure reports the slice, class, provider error code, and
// sole-loader status of a decoded warning that marks a transient whole-service
// loader failure. The code and claim_regions are read from attributes the same
// way as attributes.effect.
func transientLoaderFailure(warning awsv1.Warning) (sliceKey, sliceFailure, bool) {
	if warning.WarningKind != awsv1.WarningKindLoaderFailed {
		return sliceKey{}, sliceFailure{}, false
	}
	if effect, _ := warning.Attributes["effect"].(string); effect != loaderFailedEffect {
		return sliceKey{}, sliceFailure{}, false
	}
	if warning.ServiceKind == nil || *warning.ServiceKind == "" || warning.Region == "" {
		return sliceKey{}, sliceFailure{}, false
	}
	if warning.ErrorClass == nil {
		return sliceKey{}, sliceFailure{}, false
	}
	if _, ok := transientErrorClasses[*warning.ErrorClass]; !ok {
		return sliceKey{}, sliceFailure{}, false
	}
	code, _ := warning.Attributes["error_code"].(string)
	service := canonicalServiceKind(*warning.ServiceKind)
	return sliceKey{service: service, region: warning.Region},
		sliceFailure{
			class:      *warning.ErrorClass,
			code:       code,
			soleLoader: isSoleLoaderWarning(warning),
		}, true
}

// isSoleLoaderWarning reports whether warning.Attributes["claim_regions"] is a
// non-empty JSON string array whose canonicalized (trimmed, lowercased)
// distinct regions equal exactly [warning.Region]. Any missing, empty,
// non-array, non-string, blank, multi-region, or mismatched value fails closed
// to false.
func isSoleLoaderWarning(warning awsv1.Warning) bool {
	target := strings.ToLower(strings.TrimSpace(warning.Region))
	if target == "" || warning.Attributes == nil {
		return false
	}
	raw, ok := warning.Attributes[claimRegionsAttr]
	if !ok || raw == nil {
		return false
	}
	switch regions := raw.(type) {
	case []any:
		if len(regions) == 0 {
			return false
		}
		for _, item := range regions {
			str, ok := item.(string)
			if !ok {
				return false
			}
			norm := strings.ToLower(strings.TrimSpace(str))
			if norm == "" || norm != target {
				return false
			}
		}
		return true
	case []string:
		if len(regions) == 0 {
			return false
		}
		for _, str := range regions {
			norm := strings.ToLower(strings.TrimSpace(str))
			if norm == "" || norm != target {
				return false
			}
		}
		return true
	default:
		return false
	}
}

type ownedFacts struct {
	byRegion  map[sliceKey]struct{}
	byService map[string]struct{}
}

// ownedServiceFacts indexes the (service, region) pairs and services the new
// generation holds own facts for, across both standard carried kinds and
// sole-loader-only fixed-service kinds.
func ownedServiceFacts(envelopes []facts.Envelope) ownedFacts {
	owned := ownedFacts{
		byRegion:  make(map[sliceKey]struct{}),
		byService: make(map[string]struct{}),
	}
	for _, envelope := range envelopes {
		rule, ok := kindRules[envelope.FactKind]
		if !ok {
			continue
		}
		if rule.soleLoaderService != "" {
			service := rule.soleLoaderService
			owned.byService[service] = struct{}{}
			owned.byRegion[sliceKey{service: service, region: GlobalRegion}] = struct{}{}
			continue
		}
		if rule.key == "" {
			continue
		}
		service, _ := envelope.Payload[string(rule.key)].(string)
		service = canonicalServiceKind(service)
		if service == "" {
			continue
		}
		region, _ := envelope.Payload[regionField].(string)
		owned.byRegion[sliceKey{service: service, region: region}] = struct{}{}
		owned.byService[service] = struct{}{}
	}
	return owned
}
