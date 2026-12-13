// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package extensionconformance

import (
	"maps"
	"strings"
	"testing"

	sdkcollector "github.com/eshu-hq/eshu-sdk/collector"
	"github.com/eshu-hq/eshu-sdk/factschema/fixturepack"
)

const secretScanningAlertKind = "security_alert.secret_scanning_alert"

// TestSecretScanningAlertHostAdmission proves the collector SDK validator the
// host pins admits a metadata-only security_alert.secret_scanning_alert that
// names its secret_type, and rejects the same fact once a raw secret value is
// added to the payload (#12257). The read model downstream stores metadata
// only, so the admission boundary must be the first place a leaked value is
// refused.
func TestSecretScanningAlertHostAdmission(t *testing.T) {
	t.Parallel()

	payload, ok := fixturepack.ValidPayload(secretScanningAlertKind)
	if !ok {
		t.Fatalf("%s fixture pack payload missing", secretScanningAlertKind)
	}
	if secretType, _ := payload["secret_type"].(string); strings.TrimSpace(secretType) == "" {
		t.Fatalf("fixture payload secret_type = %#v, want a named secret type", payload["secret_type"])
	}
	if _, leaked := payload["secret"]; leaked {
		t.Fatal("fixture payload carries a raw secret key, want metadata only")
	}

	validator := sdkcollector.NewValidator(sdkcollector.Contract{
		ProtocolVersion: sdkcollector.ProtocolVersionV1Alpha1,
		Facts: []sdkcollector.FactDeclaration{{
			Kind:             secretScanningAlertKind,
			SchemaVersions:   []string{"1.0.0"},
			SourceConfidence: []sdkcollector.SourceConfidence{sdkcollector.SourceConfidenceReported},
		}},
	})

	resultWith := func(payload map[string]any) sdkcollector.Result {
		result := validConformanceResult()
		result.Facts[0].Kind = secretScanningAlertKind
		result.Facts[0].SchemaVersion = "1.0.0"
		result.Facts[0].SourceConfidence = sdkcollector.SourceConfidenceReported
		result.Facts[0].Payload = payload
		return result
	}

	if _, err := validator.ValidateResult(resultWith(maps.Clone(payload))); err != nil {
		t.Fatalf("ValidateResult(metadata-only secret scanning alert) error = %v, want nil", err)
	}

	leaked := maps.Clone(payload)
	leaked["secret"] = "synthetic-raw-secret-canary"
	_, err := validator.ValidateResult(resultWith(leaked))
	if err == nil {
		t.Fatal("ValidateResult(secret scanning alert with raw secret) error = nil, want rejection")
	}
	if !strings.Contains(err.Error(), `key "secret" is not declared`) {
		t.Fatalf("ValidateResult() error = %v, want it to name the rejected secret key", err)
	}
}
