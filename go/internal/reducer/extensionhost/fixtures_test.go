// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package extensionhost

import (
	"sync"
	"time"

	"github.com/eshu-hq/eshu-sdk/reducer"
	"github.com/eshu-hq/eshu-sdk/reducer/conformance"
	reducercontract "github.com/eshu-hq/eshu/go/internal/contract/reducer"
)

const (
	testProducer = "dev.acme.widgets"
	testVersion  = "1.2.3"
	testDomain   = "acme_widget_rollup"
	testScope    = "repository"
	testDigest   = "registry.example.test/acme/widgets@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
)

// testNow is real wall time: the plugin subprocess checks the claim deadline
// against its own clock, so a fixed date would expire under it.
var testNow = time.Now().UTC().Truncate(time.Second)

// testManifest builds a valid reducer manifest declaring the given surfaces.
func testManifest(id string, labels, edges, kinds []string) conformance.Manifest {
	return conformance.Manifest{
		APIVersion: "eshu.dev/v1alpha1",
		Kind:       "ComponentPackage",
		Metadata:   conformance.Metadata{ID: id, Name: "Widgets", Publisher: "acme", Version: testVersion},
		Spec: conformance.Spec{
			CompatibleCore: ">=1.0.0",
			ComponentType:  conformance.ComponentTypeReducer,
			Runtime:        conformance.RuntimeContract{SDKProtocol: reducer.ProtocolVersionV1Alpha1, Adapter: conformance.RuntimeAdapterOCI},
			Artifacts:      []conformance.Artifact{{Platform: "linux/amd64", Image: testDigest}},
			InputFacts:     []conformance.InputFact{{Kind: "acme.widget", SchemaVersions: []string{"1.0.0"}}},
			Graph:          conformance.GraphSurface{Labels: labels, EdgeTypes: edges, FindingKinds: kinds},
			Quotas:         conformance.ManifestQuotas{MaxFactsPerGeneration: 100, MaxIntentsPerClaim: 50, MaxBytesPerIntent: 65536},
		},
	}
}

// staticGrants is an in-memory GrantSource.
type staticGrants struct {
	grants []reducercontract.ReducerGrant
	err    error
}

func (s staticGrants) ReducerGrants() ([]reducercontract.ReducerGrant, error) { return s.grants, s.err }

// flippingGrants is a GrantSource a test changes while a plugin runs.
type flippingGrants struct {
	mu sync.Mutex
	staticGrants
}

func (f *flippingGrants) ReducerGrants() ([]reducercontract.ReducerGrant, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.staticGrants.ReducerGrants()
}

func (f *flippingGrants) set(s staticGrants) {
	f.mu.Lock()
	f.staticGrants = s
	f.mu.Unlock()
}

// liveGrant issues a live grant for the test producer.
func liveGrant(surface reducercontract.ReducerSurface, name string) reducercontract.ReducerGrant {
	return reducercontract.ReducerGrant{
		ProducerID: testProducer, Version: testVersion, Surface: surface, Name: name,
		Domain: testDomain, Scope: testScope, ExpiresAt: testNow.Add(24 * time.Hour),
	}
}
