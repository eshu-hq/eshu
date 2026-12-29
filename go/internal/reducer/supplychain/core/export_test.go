// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package core

import (
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evaluate"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evidence"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/writer"

	reducerderivedv1 "github.com/eshu-hq/eshu-sdk/factschema/reducerderived/v1"
)

// OSPackageAdvisoryFactLoaderForTest exposes the unexported reader interface the
// handler reaches through a runtime type assertion, so core_test can assert at
// compile time that the production reader still satisfies it.
type OSPackageAdvisoryFactLoaderForTest = evaluate.OsPackageAdvisoryFactLoader

// SSMHostFactLoaderForTest exposes the unexported cross-scope SSM host reader
// interface the handler reaches through a runtime type assertion, so
// core_test can assert at compile time that the production reader still
// satisfies it.
type SSMHostFactLoaderForTest = evidence.SsmHostFactLoader

// SSMHostApplicationFactLoaderForTest exposes the unexported cross-scope SSM
// application reader interface for compile-time verification against FactStore.
type SSMHostApplicationFactLoaderForTest = evidence.SsmHostApplicationFactLoader

// BuildTypedSupplyChainImpactFindingForTest exposes the typed payload encoder
// input builder for schema/decode round-trip verification tests.
func BuildTypedSupplyChainImpactFindingForTest(finding SupplyChainImpactFinding) reducerderivedv1.SupplyChainImpactFinding {
	return writer.SupplyChainImpactTypedPayload(SupplyChainImpactWrite{}, finding)
}
