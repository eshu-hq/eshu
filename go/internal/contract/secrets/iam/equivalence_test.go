// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package iam

import "testing"

func TestSecretsIAMEndpointNotReadyFailureClass(t *testing.T) {
	t.Parallel()

	if SecretsIAMEndpointNotReadyFailureClass != "secrets_iam_endpoint_not_ready" {
		t.Fatalf("unexpected failure class %q", SecretsIAMEndpointNotReadyFailureClass)
	}
}
