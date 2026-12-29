// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package secretsiam

import (
	"reflect"
	"testing"

	secretsiamcontract "github.com/eshu-hq/eshu/go/internal/contract/secrets/iam"
	"github.com/eshu-hq/eshu/go/internal/facts"
)

func TestSecretsIAMContractAliases(t *testing.T) {
	t.Parallel()

	if SecretsIAMEndpointNotReadyFailureClass != secretsiamcontract.SecretsIAMEndpointNotReadyFailureClass {
		t.Fatal("SecretsIAMEndpointNotReadyFailureClass diverged from contract/secrets/iam")
	}
	if reflect.TypeOf(SecretsIAMTrustChainLoadStats{}) != reflect.TypeOf(secretsiamcontract.SecretsIAMTrustChainLoadStats{}) {
		t.Fatal("SecretsIAMTrustChainLoadStats must alias contract/secrets/iam")
	}
	if GCPServiceAccountEmailDigest("a@b.com") != facts.GCPServiceAccountEmailDigest("a@b.com") {
		t.Fatal("GCPServiceAccountEmailDigest diverged from facts")
	}
}
