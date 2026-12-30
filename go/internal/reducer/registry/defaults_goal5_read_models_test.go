// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package registry

import (
	"context"
	"testing"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"

	"github.com/eshu-hq/eshu/go/internal/reducer/facts/decode"
	gcpiam "github.com/eshu-hq/eshu/go/internal/reducer/gcp/iam"
	"github.com/eshu-hq/eshu/go/internal/reducer/security/secret/access"
	"github.com/eshu-hq/eshu/go/internal/reducer/workitem"
	pggcpiam "github.com/eshu-hq/eshu/go/internal/storage/postgres/gcp/iam/readmodel"
	pgworkitem "github.com/eshu-hq/eshu/go/internal/storage/postgres/workitem/readmodel"
)

type nopWorkItemWriter struct{}

func (nopWorkItemWriter) Upsert(context.Context, pgworkitem.Write) (pgworkitem.Result, error) {
	return pgworkitem.Result{}, nil
}

type nopGCPIAMBindingWriter struct{}

func (nopGCPIAMBindingWriter) Replace(context.Context, pggcpiam.Write) (pggcpiam.Result, error) {
	return pggcpiam.Result{}, nil
}

type nopVaultInventoryProjector struct{}

func (nopVaultInventoryProjector) ProjectVaultInventory(context.Context, string, string) ([]decode.QuarantinedFact, error) {
	return nil, nil
}

// TestDefaultDomainsRegisterWorkItemReadModel proves work_item_read_model
// registers only with both the fact loader and the store (#12262), and that
// the handler carries them.
func TestDefaultDomainsRegisterWorkItemReadModel(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		handlers DefaultHandlers
		want     bool
	}{
		{"wired", DefaultHandlers{FactLoader: &stubFactLoader{}, WorkItemReadModelWriter: nopWorkItemWriter{}}, true},
		{"no writer", DefaultHandlers{FactLoader: &stubFactLoader{}}, false},
		{"no loader", DefaultHandlers{WorkItemReadModelWriter: nopWorkItemWriter{}}, false},
	} {
		var found *workitem.Handler
		for _, def := range implementedDefaultDomainDefinitions(tc.handlers) {
			if def.Domain != reducercontract.DomainWorkItemReadModel {
				continue
			}
			h, ok := def.Handler.(workitem.Handler)
			if !ok {
				t.Fatalf("%s: handler = %T", tc.name, def.Handler)
			}
			found = &h
		}
		if (found != nil) != tc.want {
			t.Fatalf("%s: registered = %v, want %v", tc.name, found != nil, tc.want)
		}
		if found != nil && (found.FactLoader == nil || found.Writer == nil) {
			t.Fatalf("%s: handler dropped its dependencies: %+v", tc.name, found)
		}
	}
}

// TestDefaultDomainsWireVaultInventoryProjector proves the trust-chain
// handler carries the #12262 Vault inventory hook only when it is wired.
func TestDefaultDomainsWireVaultInventoryProjector(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		projector access.VaultInventoryProjector
	}{{"wired", nopVaultInventoryProjector{}}, {"nil", nil}} {
		defs := appendSecretsAndDriftAdditiveDomains(nil, DefaultHandlers{
			VaultInventoryProjector: tc.projector,
			SupplyChainSecurityHandlers: SupplyChainSecurityHandlers{
				SecretsIAMTrustChainEvidenceLoader: secretsIAMWiringTrustChainLoader{},
				SecretsIAMTrustChainWriter:         secretsIAMWiringTrustChainWriter{},
			},
		})
		def, ok := secretsIAMWiringDomain(defs, reducercontract.DomainSecretsIAMTrustChain)
		if !ok {
			t.Fatalf("%s: secrets_iam_trust_chain not registered", tc.name)
		}
		handler := def.Handler.(access.SecretsIAMTrustChainHandler)
		if (handler.VaultInventory != nil) != (tc.projector != nil) {
			t.Fatalf("%s: VaultInventory = %#v", tc.name, handler.VaultInventory)
		}
	}
}

// TestDefaultDomainsRegisterGCPIAMBindingReadModel proves
// gcp_iam_binding_read_model registers only with both the fact loader and the
// store (#12262), and that the handler carries them.
func TestDefaultDomainsRegisterGCPIAMBindingReadModel(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		handlers DefaultHandlers
		want     bool
	}{
		{"wired", DefaultHandlers{FactLoader: &stubFactLoader{}, GCPIAMBindingReadModelWriter: nopGCPIAMBindingWriter{}}, true},
		{"no writer", DefaultHandlers{FactLoader: &stubFactLoader{}}, false},
		{"no loader", DefaultHandlers{GCPIAMBindingReadModelWriter: nopGCPIAMBindingWriter{}}, false},
	} {
		var found *gcpiam.Handler
		for _, def := range implementedDefaultDomainDefinitions(tc.handlers) {
			if def.Domain != reducercontract.DomainGCPIAMBindingReadModel {
				continue
			}
			h, ok := def.Handler.(gcpiam.Handler)
			if !ok {
				t.Fatalf("%s: handler = %T", tc.name, def.Handler)
			}
			found = &h
		}
		if (found != nil) != tc.want {
			t.Fatalf("%s: registered = %v, want %v", tc.name, found != nil, tc.want)
		}
		if found != nil && (found.FactLoader == nil || found.Writer == nil) {
			t.Fatalf("%s: handler dropped its dependencies: %+v", tc.name, found)
		}
	}
}
