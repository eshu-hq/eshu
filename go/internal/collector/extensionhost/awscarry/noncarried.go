// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package awscarry

import carrycontract "github.com/eshu-hq/eshu/go/internal/contract/aws/carry"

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

// NonCarriedFailureObserver aliases the Layer 0 non-carried failure observer.
type NonCarriedFailureObserver = carrycontract.NonCarriedFailureObserver

// NewNonCarriedFailureObserver aliases the Layer 0 non-carried failure observer
// constructor.
var NewNonCarriedFailureObserver = carrycontract.NewNonCarriedFailureObserver
