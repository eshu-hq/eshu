// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package carry

import (
	"slices"
	"sort"
	"strings"

	"github.com/eshu-hq/eshu-sdk/factschema"
	awsv1 "github.com/eshu-hq/eshu-sdk/factschema/aws/v1"
)

// Non-carried AWS service names whose loader-failed warnings the successor
// guard accounts for when their fact kinds stay out of carry-forward.
const (
	// ServiceSSMHostInventory is the service_kind stamped on loader-failed
	// warnings when DescribeInstanceInformation fails.
	ServiceSSMHostInventory = "ssm_host_inventory"
	// ServiceTrustedAdvisor is the canonical service_kind for Trusted Advisor.
	ServiceTrustedAdvisor = "trustedadvisor"
)

const (
	awsWarningFactKind             = "aws_warning"
	ssmHostApplicationFactKind     = "aws_ssm_host_application"
	ssmHostPlatformFactKind        = "aws_ssm_host_platform"
	trustedAdvisorCheckFactKind    = "cloud_trusted_advisor_check"
	trustedAdvisorResourceFactKind = "cloud_trusted_advisor_resource"
	loaderFailedEffect             = "loader-failed"
	claimRegionsAttr               = "claim_regions"
	regionField                    = "region"
)

// NonCarriedServiceSpec describes an AWS service whose fact kinds awscarry
// intentionally excludes from carry-forward.
type NonCarriedServiceSpec struct {
	ServiceKind string
	FactKinds   []string
	Regional    bool
}

var nonCarriedServiceSpecs = []NonCarriedServiceSpec{
	{
		ServiceKind: ServiceSSMHostInventory,
		FactKinds: []string{
			ssmHostApplicationFactKind,
			ssmHostPlatformFactKind,
		},
		Regional: true,
	},
	{
		ServiceKind: ServiceTrustedAdvisor,
		FactKinds: []string{
			trustedAdvisorCheckFactKind,
			trustedAdvisorResourceFactKind,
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

// NonCarriedSlice is one transiently loader-failed non-carried AWS service
// observed in a successor generation whose own rows for that slice are absent.
type NonCarriedSlice struct {
	ServiceKind string
	Region      string
	Regional    bool
	FactKinds   []string
}

// NonCarriedObserver exposes observed non-carried loader failure counts and
// slices to the destructive-successor guard probe.
type NonCarriedObserver interface {
	WarningCount() int
	HasFailedSlices() bool
	FailedSlices() []NonCarriedSlice
}

// LoaderFailure describes one transient whole-service loader failure decoded
// from an aws_warning fact.
type LoaderFailure struct {
	Service    string
	Region     string
	Class      string
	Code       string
	SoleLoader bool
}

var transientErrorClasses = map[string]struct{}{
	awsv1.ErrorClassThrottled:      {},
	awsv1.ErrorClassNetworkTimeout: {},
}

// CanonicalServiceKind folds known AWS service-name spellings onto the
// canonical carry service key.
func CanonicalServiceKind(service string) string {
	if service == "trusted_advisor" {
		return ServiceTrustedAdvisor
	}
	return service
}

// TransientLoaderFailure reports the slice, class, provider error code, and
// sole-loader status of a decoded warning that marks a transient whole-service
// loader failure.
func TransientLoaderFailure(warning awsv1.Warning) (LoaderFailure, bool) {
	if warning.WarningKind != awsv1.WarningKindLoaderFailed {
		return LoaderFailure{}, false
	}
	if effect, _ := warning.Attributes["effect"].(string); effect != loaderFailedEffect {
		return LoaderFailure{}, false
	}
	if warning.ServiceKind == nil || *warning.ServiceKind == "" || warning.Region == "" {
		return LoaderFailure{}, false
	}
	if warning.ErrorClass == nil {
		return LoaderFailure{}, false
	}
	if _, ok := transientErrorClasses[*warning.ErrorClass]; !ok {
		return LoaderFailure{}, false
	}
	code, _ := warning.Attributes["error_code"].(string)
	service := CanonicalServiceKind(*warning.ServiceKind)
	return LoaderFailure{
		Service:    service,
		Region:     warning.Region,
		Class:      *warning.ErrorClass,
		Code:       code,
		SoleLoader: isSoleLoaderWarning(warning),
	}, true
}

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

type sliceKey struct {
	service string
	region  string
}

// NonCarriedFailureObserver tracks transient whole-service loader failures for
// non-carried AWS services while a successor generation's fact stream lands.
type NonCarriedFailureObserver struct {
	warningCount int
	failed       map[sliceKey]struct{}
	owned        map[sliceKey]struct{}
}

// NewNonCarriedFailureObserver returns an empty observer for one AWS stream.
func NewNonCarriedFailureObserver() *NonCarriedFailureObserver {
	return &NonCarriedFailureObserver{}
}

// ObserveEnvelope records one streamed SDK fact envelope.
func (o *NonCarriedFailureObserver) ObserveEnvelope(envelope factschema.Envelope) {
	if o == nil {
		return
	}
	if envelope.FactKind == awsWarningFactKind {
		o.warningCount++
		if envelope.IsTombstone {
			return
		}
		warning, err := factschema.DecodeAWSWarning(envelope)
		if err != nil {
			return
		}
		failure, ok := TransientLoaderFailure(warning)
		if !ok {
			return
		}
		spec, ok := nonCarriedByService[CanonicalServiceKind(failure.Service)]
		if !ok {
			return
		}
		// Services whose kinds carry under the sole-loader rule (trustedadvisor)
		// are carried services when sole-loader and must not bypass the
		// successor guard via the non-carried probe.
		if failure.SoleLoader && spec.ServiceKind == ServiceTrustedAdvisor {
			return
		}
		region := failure.Region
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
