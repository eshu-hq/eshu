// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package awscarry

import (
	"sort"

	"github.com/eshu-hq/eshu-sdk/factschema"
	awsv1 "github.com/eshu-hq/eshu-sdk/factschema/aws/v1"

	carrycontract "github.com/eshu-hq/eshu/go/internal/contract/aws/carry"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/facts/envelope"
)

// GlobalRegion is the region the AWS collector stamps on account-global rows.
// A failed regional service carries its global rows too.
const GlobalRegion = carrycontract.GlobalRegion

const loaderFailedEffect = "loader-failed"

// Slice aliases the Layer 0 transiently loader-failed slice record.
type Slice = carrycontract.Slice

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

func canonicalServiceKind(service string) string {
	return carrycontract.CanonicalServiceKind(service)
}

func transientLoaderFailure(warning awsv1.Warning) (sliceKey, sliceFailure, bool) {
	failure, ok := carrycontract.TransientLoaderFailure(warning)
	if !ok {
		return sliceKey{}, sliceFailure{}, false
	}
	return sliceKey{service: failure.Service, region: failure.Region},
		sliceFailure{
			class:      failure.Class,
			code:       failure.Code,
			soleLoader: failure.SoleLoader,
		}, true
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
