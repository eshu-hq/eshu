// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package awscarry

import (
	"sort"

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
		// Two warnings for one slice keep the lexically smallest class, then
		// the smallest code, so the marker never depends on fact order.
		if existing, seen := candidates[key]; !seen || failure.less(existing) {
			candidates[key] = failure
		}
	}
	if len(candidates) == 0 {
		return nil, rejected
	}
	owned := ownedServiceRegions(envelopes)
	for key, failure := range candidates {
		if _, ok := owned[key]; ok {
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
		if _, ok := owned[sliceKey{service: key.service, region: GlobalRegion}]; ok {
			continue
		}
		slices = append(slices, Slice{
			ServiceKind: key.service, Region: key.region, ErrorClass: failure.class, ErrorCode: failure.code,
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

// sliceFailure is the class and provider code of one slice's loader failure.
type sliceFailure struct {
	class string
	code  string
}

func (f sliceFailure) less(other sliceFailure) bool {
	if f.class != other.class {
		return f.class < other.class
	}
	return f.code < other.code
}

// transientLoaderFailure reports the slice, class, and provider error code of
// a decoded warning that marks a transient whole-service loader failure. The
// code is read from attributes.error_code the same way as attributes.effect.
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
	return sliceKey{service: *warning.ServiceKind, region: warning.Region},
		sliceFailure{class: *warning.ErrorClass, code: code}, true
}

// ownedServiceRegions indexes the (service, region) pairs the new generation
// holds own facts for, across the carried kinds. It reads the same two payload
// fields the source reader filters on, whose presence the kind pin test ties
// to each kind's schema.
func ownedServiceRegions(envelopes []facts.Envelope) map[sliceKey]struct{} {
	owned := make(map[sliceKey]struct{})
	for _, envelope := range envelopes {
		key, ok := serviceKeyFor(envelope.FactKind)
		if !ok {
			continue
		}
		service, _ := envelope.Payload[string(key)].(string)
		region, _ := envelope.Payload[regionField].(string)
		if service == "" {
			continue
		}
		owned[sliceKey{service: service, region: region}] = struct{}{}
	}
	return owned
}
