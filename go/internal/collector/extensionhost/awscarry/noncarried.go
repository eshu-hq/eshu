// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package awscarry

import (
	"slices"
	"sort"

	"github.com/eshu-hq/eshu-sdk/factschema"

	"github.com/eshu-hq/eshu/go/internal/factenvelope"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
)

// Non-carried AWS service names whose loader-failed warnings the successor
// guard accounts for when their fact kinds stay out of carry-forward (#12590).
const (
	// ServiceSSMHostInventory is the service_kind stamped on loader-failed
	// warnings when DescribeInstanceInformation fails (#12586).
	ServiceSSMHostInventory = "ssm_host_inventory"
	// ServiceTrustedAdvisor is the canonical service_kind for Trusted Advisor
	// (#12469 ruling K2).
	ServiceTrustedAdvisor = "trustedadvisor"
)

// NonCarriedServiceSpec describes an AWS service whose fact kinds awscarry
// intentionally excludes from carry-forward, so the destructive-successor
// guard can account for a transient whole-service loader failure without
// weakening the guard for carried services (#12590).
type NonCarriedServiceSpec struct {
	ServiceKind string
	FactKinds   []string
	// Regional reports whether the service's fact payloads carry the loader's
	// region in payload->>'region' (true for ssm_host_inventory) or span
	// account-global rows whose payload region is the flagged resource's
	// region or null (false for trustedadvisor).
	Regional bool
}

var nonCarriedServiceSpecs = []NonCarriedServiceSpec{
	{
		ServiceKind: ServiceSSMHostInventory,
		FactKinds: []string{
			cloud.SSMHostApplicationFactKind,
			cloud.SSMHostPlatformFactKind,
		},
		Regional: true,
	},
	{
		ServiceKind: ServiceTrustedAdvisor,
		FactKinds: []string{
			cloud.TrustedAdvisorCheckFactKind,
			cloud.TrustedAdvisorResourceFactKind,
		},
		Regional: false,
	},
}

var (
	nonCarriedByService = buildNonCarriedByService()
	nonCarriedByKind    = buildNonCarriedByKind()
)

func buildNonCarriedByService() map[string]NonCarriedServiceSpec {
	specs := NonCarriedServices()
	out := make(map[string]NonCarriedServiceSpec, len(specs))
	for _, spec := range specs {
		out[spec.ServiceKind] = spec
	}
	return out
}

func buildNonCarriedByKind() map[string]NonCarriedServiceSpec {
	out := make(map[string]NonCarriedServiceSpec)
	for _, spec := range nonCarriedServiceSpecs {
		for _, kind := range spec.FactKinds {
			out[kind] = spec
		}
	}
	return out
}

// NonCarriedServices returns the sorted list of non-carried AWS service specs.
func NonCarriedServices() []NonCarriedServiceSpec {
	out := make([]NonCarriedServiceSpec, len(nonCarriedServiceSpecs))
	for i, spec := range nonCarriedServiceSpecs {
		out[i] = NonCarriedServiceSpec{
			ServiceKind: spec.ServiceKind,
			FactKinds:   slices.Clone(spec.FactKinds),
			Regional:    spec.Regional,
		}
	}
	return out
}

// canonicalNonCarriedService folds known service-name spellings onto the
// canonical service key in nonCarriedByService.
func canonicalNonCarriedService(service string) string {
	return canonicalServiceKind(service)
}

// NonCarriedSlice is one transiently loader-failed non-carried AWS service
// observed in a successor generation whose own rows for that slice are absent.
type NonCarriedSlice struct {
	ServiceKind string
	// Region is the failed loader's region for regional services, or empty for
	// account-global services such as trustedadvisor.
	Region    string
	Regional  bool
	FactKinds []string
}

// NonCarriedFailureObserver tracks transient whole-service loader failures for
// non-carried AWS services while a successor generation's fact stream lands.
// It shares transientLoaderFailure with DecideSlices so the carry path and the
// successor guard agree on what counts as a transient loader failure.
type NonCarriedFailureObserver struct {
	warningCount int
	failed       map[sliceKey]struct{}
	owned        map[sliceKey]struct{}
}

// NewNonCarriedFailureObserver returns an empty observer for one AWS stream.
func NewNonCarriedFailureObserver() *NonCarriedFailureObserver {
	return &NonCarriedFailureObserver{}
}

// Observe records one streamed envelope. Every aws_warning row is counted so
// WarningCount matches the successor's stored aws_warning row count; only
// live, typed transient loader-failed warnings for non-carried services record
// a failed slice, and any live own fact of a non-carried kind marks its slice
// owned so a warning cannot excuse a service that still emitted rows. For
// regional services, GlobalRegion ("aws-global") matches DecideSlices; a
// missing, empty, or non-string region is deliberately stricter and suppresses
// every regional exclusion for that service (fail closed).
func (o *NonCarriedFailureObserver) Observe(envelope facts.Envelope) {
	if o == nil {
		return
	}
	if envelope.FactKind == cloud.AWSWarningFactKind {
		o.warningCount++
		if envelope.IsTombstone {
			return
		}
		warning, err := factschema.DecodeAWSWarning(factenvelope.FactSchemaFromInternal(envelope))
		if err != nil {
			return
		}
		key, failure, ok := transientLoaderFailure(warning)
		if !ok {
			return
		}
		spec, ok := nonCarriedByService[canonicalNonCarriedService(key.service)]
		if !ok {
			return
		}
		// Services whose kinds carry under the sole-loader rule (such as
		// trustedadvisor, #12482) are carried services when sole-loader and
		// must not bypass the #7926 successor guard via the non-carried probe.
		if failure.soleLoader && isSoleLoaderCarriedService(spec.ServiceKind) {
			return
		}
		region := key.region
		if !spec.Regional {
			region = ""
		}
		if o.failed == nil {
			o.failed = make(map[sliceKey]struct{})
		}
		o.failed[sliceKey{service: spec.ServiceKind, region: region}] = struct{}{}
		return
	}
	if envelope.IsTombstone {
		return
	}
	spec, ok := nonCarriedByKind[envelope.FactKind]
	if !ok {
		return
	}
	region := ""
	if spec.Regional {
		region, _ = envelope.Payload[regionField].(string)
		// Missing, empty, non-string, or aws-global regions normalize to ""
		// so isOwned suppresses every regional slice for this service.
		if region == GlobalRegion {
			region = ""
		}
	}
	if o.owned == nil {
		o.owned = make(map[sliceKey]struct{})
	}
	o.owned[sliceKey{service: spec.ServiceKind, region: region}] = struct{}{}
}

func (o *NonCarriedFailureObserver) isOwned(key sliceKey) bool {
	if _, ok := o.owned[key]; ok {
		return true
	}
	_, allRegions := o.owned[sliceKey{service: key.service}]
	return allRegions
}

// WarningCount reports how many aws_warning envelopes the stream contained.
func (o *NonCarriedFailureObserver) WarningCount() int {
	if o == nil {
		return 0
	}
	return o.warningCount
}

// HasFailedSlices reports whether the stream recorded at least one transient
// loader failure for a non-carried service whose own rows were absent.
func (o *NonCarriedFailureObserver) HasFailedSlices() bool {
	if o == nil || len(o.failed) == 0 {
		return false
	}
	for key := range o.failed {
		if !o.isOwned(key) {
			return true
		}
	}
	return false
}

// FailedSlices returns the observed transiently failed non-carried slices with
// no own rows, sorted by service then region.
func (o *NonCarriedFailureObserver) FailedSlices() []NonCarriedSlice {
	if o == nil || len(o.failed) == 0 {
		return nil
	}
	var out []NonCarriedSlice
	for key := range o.failed {
		if o.isOwned(key) {
			continue
		}
		spec := nonCarriedByService[key.service]
		out = append(out, NonCarriedSlice{
			ServiceKind: spec.ServiceKind,
			Region:      key.region,
			Regional:    spec.Regional,
			FactKinds:   slices.Clone(spec.FactKinds),
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].ServiceKind != out[j].ServiceKind {
			return out[i].ServiceKind < out[j].ServiceKind
		}
		return out[i].Region < out[j].Region
	})
	return out
}
