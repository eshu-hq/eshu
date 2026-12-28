// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package iam

import (
	"github.com/eshu-hq/eshu/go/internal/contract/truth"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

// DomainDefinition returns the gcp_iam_binding_read_model domain definition
// without a handler; the reducer defaults attach one when the fact loader and
// the gcp_iam_bindings_current store are both wired.
func DomainDefinition() reducercontract.DomainDefinition {
	return reducercontract.DomainDefinition{
		Domain:  reducercontract.DomainGCPIAMBindingReadModel,
		Summary: "project committed GCP IAM policy observations into the gcp_iam_bindings_current read model",
		Ownership: reducercontract.OwnershipShape{
			CrossSource:    true,
			CrossScope:     true,
			CanonicalWrite: true,
		},
		TruthContract: truth.Contract{
			CanonicalKind: "gcp_iam_binding_read_model",
			SourceLayers:  []truth.Layer{truth.LayerObservedResource},
		},
	}
}
