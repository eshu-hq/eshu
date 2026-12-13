// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package factschema

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/sdk/go/factschema/fixturepack"
	securityalertv1 "github.com/eshu-hq/eshu/sdk/go/factschema/securityalert/v1"
)

// secretCanaryValue is a synthetic credential-shaped string. It is not a real
// secret; it only proves no raw value can ride through the contract.
const secretCanaryValue = "ghp_CANARY0000000000000000000000000000"

// rawSecretKeys lists payload keys that could carry a raw secret value or a
// snippet of the matched content. None may exist in the
// security_alert.secret_scanning_alert contract.
var rawSecretKeys = []string{
	"secret",
	"secret_value",
	"raw_secret",
	"secret_snippet",
	"match",
	"matched_secret",
	"snippet",
	"token",
	"value",
	"raw",
	"plaintext",
	"resolution_comment",
}

func TestSecretScanningAlertStructCannotCarryRawSecrets(t *testing.T) {
	t.Parallel()

	typ := reflect.TypeOf(securityalertv1.SecretScanningAlert{})
	forbidden := map[string]struct{}{}
	for _, key := range rawSecretKeys {
		forbidden[key] = struct{}{}
	}
	for i := 0; i < typ.NumField(); i++ {
		field := typ.Field(i)
		name, _, skip := parseJSONTag(field.Tag.Get("json"), field.Name)
		if skip {
			continue
		}
		if _, bad := forbidden[name]; bad {
			t.Fatalf("field %s serializes to raw-secret key %q", field.Name, name)
		}
		// An open map or interface field could smuggle any key, including a
		// raw secret, past the closed key set.
		switch field.Type.Kind() {
		case reflect.Map, reflect.Interface:
			t.Fatalf("field %s has open type %s; the secret contract must stay closed", field.Name, field.Type)
		case reflect.Slice:
			if field.Type.Elem().Kind() != reflect.String {
				t.Fatalf("field %s is a slice of %s; only []string is allowed", field.Name, field.Type.Elem())
			}
		}
	}
}

func TestSecretScanningAlertSchemaDeclaresNoRawSecretProperty(t *testing.T) {
	t.Parallel()

	raw, err := os.ReadFile(filepath.Join("schema", "security_alert.secret_scanning_alert.v1.schema.json"))
	if err != nil {
		t.Fatalf("read schema: %v", err)
	}
	var schema struct {
		Properties map[string]struct {
			Type any `json:"type"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(raw, &schema); err != nil {
		t.Fatalf("unmarshal schema: %v", err)
	}
	for _, key := range rawSecretKeys {
		if _, ok := schema.Properties[key]; ok {
			t.Fatalf("schema declares raw-secret property %q", key)
		}
	}
	for name, prop := range schema.Properties {
		if strings.Contains(typeString(prop.Type), "object") {
			t.Fatalf("schema property %q is an object; the secret contract must stay flat", name)
		}
	}
}

// typeString renders a JSON Schema "type" value (string or array) for a
// substring check.
func typeString(value any) string {
	switch typed := value.(type) {
	case string:
		return typed
	case []any:
		parts := make([]string, 0, len(typed))
		for _, part := range typed {
			if s, ok := part.(string); ok {
				parts = append(parts, s)
			}
		}
		return strings.Join(parts, ",")
	}
	return ""
}

func TestSecretScanningAlertDecodeRejectsRawSecretKeys(t *testing.T) {
	t.Parallel()

	for _, key := range rawSecretKeys {
		t.Run(key, func(t *testing.T) {
			t.Parallel()
			payload, err := EncodeSecurityAlertSecretScanningAlert(fullSecretScanningAlert())
			if err != nil {
				t.Fatalf("encode: %v", err)
			}
			payload[key] = secretCanaryValue
			got, err := DecodeSecurityAlertSecretScanningAlert(Envelope{SchemaVersion: "1.0.0", Payload: payload})
			var decodeErr *DecodeError
			if !errors.As(err, &decodeErr) {
				t.Fatalf("error = %v, want *DecodeError", err)
			}
			assertInvalidField(t, decodeErr, key)
			if !reflect.DeepEqual(got, securityalertv1.SecretScanningAlert{}) {
				t.Fatalf("rejected decode returned a populated struct: %#v", got)
			}
			if strings.Contains(err.Error(), secretCanaryValue) {
				t.Fatalf("decode error leaked the canary value: %v", err)
			}
		})
	}
}

func TestSecretScanningAlertDecodeRejectsAnyUndeclaredKey(t *testing.T) {
	t.Parallel()

	payload := map[string]any{
		"repository_id":  "repository:r_1",
		"secret_type":    "aws_access_key_id",
		"location_extra": map[string]any{"snippet": secretCanaryValue},
	}
	_, err := DecodeSecurityAlertSecretScanningAlert(Envelope{SchemaVersion: "1.0.0", Payload: payload})
	var decodeErr *DecodeError
	if !errors.As(err, &decodeErr) {
		t.Fatalf("error = %v, want *DecodeError", err)
	}
	assertInvalidField(t, decodeErr, "location_extra")
	if strings.Contains(err.Error(), secretCanaryValue) {
		t.Fatalf("decode error leaked the canary value: %v", err)
	}
}

func TestSecretScanningAlertEncodeEmitsOnlyDeclaredKeys(t *testing.T) {
	t.Parallel()

	payload, err := EncodeSecurityAlertSecretScanningAlert(fullSecretScanningAlert())
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	known := map[string]struct{}{}
	for _, key := range payloadKeySetOf(reflect.TypeOf(securityalertv1.SecretScanningAlert{})).Known {
		known[key] = struct{}{}
	}
	for key := range payload {
		if _, ok := known[key]; !ok {
			t.Fatalf("encoded payload carries undeclared key %q", key)
		}
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if strings.Contains(string(raw), "ghp_") {
		t.Fatalf("encoded payload carries a credential-shaped value: %s", raw)
	}
}

func TestSecretScanningAlertFixturesCarryNoRawSecrets(t *testing.T) {
	t.Parallel()

	for _, load := range []func(string) (map[string]any, bool){fixturepack.ValidPayload, fixturepack.InvalidPayload} {
		payload, ok := load(FactKindSecurityAlertSecretScanningAlert)
		if !ok {
			t.Fatalf("fixturepack ships no payload for %s", FactKindSecurityAlertSecretScanningAlert)
		}
		for _, key := range rawSecretKeys {
			if _, bad := payload[key]; bad {
				t.Fatalf("fixture carries raw-secret key %q", key)
			}
		}
	}
}

func TestSecretScanningAlertEnumRejectionDoesNotEchoValue(t *testing.T) {
	t.Parallel()

	for _, field := range []string{"validity", "resolution"} {
		payload := map[string]any{
			"repository_id": "repository:r_1",
			"secret_type":   "aws_access_key_id",
			field:           secretCanaryValue,
		}
		_, err := DecodeSecurityAlertSecretScanningAlert(Envelope{SchemaVersion: "1.0.0", Payload: payload})
		if err == nil {
			t.Fatalf("%s: canary value decoded, want rejection", field)
		}
		if strings.Contains(err.Error(), secretCanaryValue) {
			t.Fatalf("%s: decode error leaked the canary value: %v", field, err)
		}
	}
}

func TestSecretScanningAlertTypeMismatchDoesNotEchoValue(t *testing.T) {
	t.Parallel()

	for _, field := range []string{"start_line", "push_protection_bypassed", "correlation_anchors"} {
		payload := map[string]any{
			"repository_id": "repository:r_1",
			"secret_type":   "aws_access_key_id",
			field:           secretCanaryValue,
		}
		_, err := DecodeSecurityAlertSecretScanningAlert(Envelope{SchemaVersion: "1.0.0", Payload: payload})
		if err == nil {
			t.Fatalf("%s: canary string decoded into a non-string field, want rejection", field)
		}
		if strings.Contains(err.Error(), secretCanaryValue) {
			t.Fatalf("%s: decode error leaked the canary value: %v", field, err)
		}
	}
}
