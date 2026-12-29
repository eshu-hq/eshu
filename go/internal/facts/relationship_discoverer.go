// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package facts

import (
	"errors"
	"sync/atomic"

	relcontract "github.com/eshu-hq/eshu/go/internal/contract/relationship"
)

// ErrRelationshipDiscovererUnregistered is returned when a storage path invokes
// relationship evidence discovery without either an explicit Discoverer or a
// registered default implementation.
var ErrRelationshipDiscovererUnregistered = errors.New("relationship evidence discoverer is not registered")

var defaultRelationshipDiscoverer atomic.Pointer[relcontract.EvidenceDiscoverer[Envelope]]

// RegisterRelationshipDiscoverer installs the process-wide default
// EvidenceDiscoverer (registered by go/internal/relationships during init).
func RegisterRelationshipDiscoverer(d relcontract.EvidenceDiscoverer[Envelope]) {
	if d == nil {
		defaultRelationshipDiscoverer.Store(nil)
		return
	}
	defaultRelationshipDiscoverer.Store(&d)
}

// RelationshipDiscoverer returns the registered default EvidenceDiscoverer, or
// ErrRelationshipDiscovererUnregistered when none has been registered.
func RelationshipDiscoverer() (relcontract.EvidenceDiscoverer[Envelope], error) {
	ptr := defaultRelationshipDiscoverer.Load()
	if ptr == nil || *ptr == nil {
		return nil, ErrRelationshipDiscovererUnregistered
	}
	return *ptr, nil
}

// MustRelationshipDiscoverer returns the registered default EvidenceDiscoverer
// or panics when no implementation has been registered.
func MustRelationshipDiscoverer() relcontract.EvidenceDiscoverer[Envelope] {
	d, err := RelationshipDiscoverer()
	if err != nil {
		panic(err)
	}
	return d
}
