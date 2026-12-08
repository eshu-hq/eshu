// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package schemadecode

import (
	"github.com/eshu-hq/eshu-sdk/factschema"
	securityfindingv1 "github.com/eshu-hq/eshu-sdk/factschema/securityfinding/v1"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
)

// DecodeCloudSecurityFinding decodes one cloud_security_finding envelope into
// the typed securityfindingv1.CloudSecurityFinding struct through the
// contracts seam, returning a self-classifying *factDecodeError when required
// strings, closed enums, numeric bounds, or RFC3339 timestamps fail validation.
func DecodeCloudSecurityFinding(env facts.Envelope) (securityfindingv1.CloudSecurityFinding, error) {
	finding, err := factschema.DecodeCloudSecurityFinding(FactschemaEnvelope(env))
	if err != nil {
		return securityfindingv1.CloudSecurityFinding{}, factdecode.NewFactDecodeError(factschema.FactKindCloudSecurityFinding, err)
	}
	return finding, nil
}
