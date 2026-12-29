// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package servicecatalog

import (
	"reflect"
	"testing"

	servicecatalogcontract "github.com/eshu-hq/eshu/go/internal/contract/service/catalog"
)

func TestServiceCatalogContractAliases(t *testing.T) {
	t.Parallel()

	if ServiceCatalogCorrelationResolutionNotReadyFailureClass != servicecatalogcontract.ServiceCatalogCorrelationResolutionNotReadyFailureClass {
		t.Fatal("resolution failure class diverged from contract/service/catalog")
	}
	if RuntimeNotReadyFailureClass != servicecatalogcontract.RuntimeNotReadyFailureClass {
		t.Fatal("runtime failure class diverged from contract/service/catalog")
	}
	if reflect.TypeOf(ServiceDocumentationRecord{}) != reflect.TypeOf(servicecatalogcontract.ServiceDocumentationRecord{}) {
		t.Fatal("ServiceDocumentationRecord must alias contract/service/catalog")
	}
}
