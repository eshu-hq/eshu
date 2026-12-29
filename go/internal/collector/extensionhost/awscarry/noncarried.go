// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package awscarry

import (
	carrycontract "github.com/eshu-hq/eshu/go/internal/contract/aws/carry"
	"github.com/eshu-hq/eshu/go/internal/factenvelope"
	"github.com/eshu-hq/eshu/go/internal/facts"
)

// Non-carried AWS service names aliasing the Layer 0 carry contract.
const (
	ServiceSSMHostInventory = carrycontract.ServiceSSMHostInventory
	ServiceTrustedAdvisor   = carrycontract.ServiceTrustedAdvisor
)

// NonCarriedServiceSpec aliases the Layer 0 non-carried AWS service spec.
type NonCarriedServiceSpec = carrycontract.NonCarriedServiceSpec

// NonCarriedServices aliases the Layer 0 non-carried service catalog.
var NonCarriedServices = carrycontract.NonCarriedServices

// NonCarriedSlice aliases the Layer 0 non-carried failed slice record.
type NonCarriedSlice = carrycontract.NonCarriedSlice

// NonCarriedFailureObserver tracks transient whole-service loader failures for
// non-carried AWS services while a successor generation's fact stream lands.
type NonCarriedFailureObserver struct {
	inner carrycontract.NonCarriedFailureObserver
}

// NewNonCarriedFailureObserver returns an empty observer for one AWS stream.
func NewNonCarriedFailureObserver() *NonCarriedFailureObserver {
	return &NonCarriedFailureObserver{}
}

// Observe records one streamed internal fact envelope.
func (o *NonCarriedFailureObserver) Observe(envelope facts.Envelope) {
	if o == nil {
		return
	}
	o.inner.ObserveEnvelope(factenvelope.FactSchemaFromInternal(envelope))
}

// WarningCount reports how many aws_warning envelopes the stream contained.
func (o *NonCarriedFailureObserver) WarningCount() int {
	if o == nil {
		return 0
	}
	return o.inner.WarningCount()
}

// HasFailedSlices reports whether the stream recorded at least one transient
// loader failure for a non-carried service whose own rows were absent.
func (o *NonCarriedFailureObserver) HasFailedSlices() bool {
	if o == nil {
		return false
	}
	return o.inner.HasFailedSlices()
}

// FailedSlices returns the observed transiently failed non-carried slices with
// no own rows, sorted by service then region.
func (o *NonCarriedFailureObserver) FailedSlices() []NonCarriedSlice {
	if o == nil {
		return nil
	}
	return o.inner.FailedSlices()
}
