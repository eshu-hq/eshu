// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package factschema

import (
	"errors"
	"reflect"
	"sort"

	securityalertv1 "github.com/eshu-hq/eshu/sdk/go/factschema/securityalert/v1"
)

// DecodeSecurityAlertCodeScanningAlert decodes env.Payload into the latest
// securityalertv1.CodeScanningAlert struct for the
// "security_alert.code_scanning_alert" fact kind, dispatching on
// env.SchemaVersion major per Contract System v1 §3.2 and rejecting a blank or
// whitespace-only repository_id or rule_id. Callers receive either the decoded
// struct or a classified *DecodeError; they must never substitute a zero-value
// struct on error.
func DecodeSecurityAlertCodeScanningAlert(env Envelope) (securityalertv1.CodeScanningAlert, error) {
	alert, err := decodeLatestMajor[securityalertv1.CodeScanningAlert](FactKindSecurityAlertCodeScanningAlert, env)
	if err != nil {
		return securityalertv1.CodeScanningAlert{}, err
	}
	for _, req := range []struct{ field, value string }{
		{"repository_id", alert.RepositoryID},
		{"rule_id", alert.RuleID},
	} {
		if err := validateRequiredNonBlank(FactKindSecurityAlertCodeScanningAlert, req.field, req.value); err != nil {
			return securityalertv1.CodeScanningAlert{}, err
		}
	}
	return alert, nil
}

// EncodeSecurityAlertCodeScanningAlert marshals a
// securityalertv1.CodeScanningAlert into the map[string]any payload shape an
// Envelope carries. It is the inverse of DecodeSecurityAlertCodeScanningAlert
// for schema-version-1 payloads.
func EncodeSecurityAlertCodeScanningAlert(alert securityalertv1.CodeScanningAlert) (map[string]any, error) {
	return encodeDirectPayload(alert)
}

// DecodeSecurityAlertSecretScanningAlert decodes env.Payload into the latest
// securityalertv1.SecretScanningAlert struct for the
// "security_alert.secret_scanning_alert" fact kind.
//
// Unlike the open decode every other kind uses, this decode is closed-world:
// a payload key the struct does not declare (for example a raw "secret" or
// "snippet" a collector forwarded from the provider) is rejected as
// input_invalid before any field is decoded, so a raw secret value can never
// pass the seam. The rejection names the key, never its value. Decode also
// rejects a blank or whitespace-only repository_id or secret_type, and a
// validity or resolution outside its closed enum.
func DecodeSecurityAlertSecretScanningAlert(env Envelope) (securityalertv1.SecretScanningAlert, error) {
	const kind = FactKindSecurityAlertSecretScanningAlert
	if major(env.SchemaVersion) == "1" {
		if err := rejectUndeclaredPayloadKeys[securityalertv1.SecretScanningAlert](kind, env.Payload); err != nil {
			return securityalertv1.SecretScanningAlert{}, err
		}
	}
	alert, err := decodeLatestMajor[securityalertv1.SecretScanningAlert](kind, env)
	if err != nil {
		return securityalertv1.SecretScanningAlert{}, err
	}
	for _, req := range []struct{ field, value string }{
		{"repository_id", alert.RepositoryID},
		{"secret_type", alert.SecretType},
	} {
		if err := validateRequiredNonBlank(kind, req.field, req.value); err != nil {
			return securityalertv1.SecretScanningAlert{}, err
		}
	}
	if err := validateOptionalEnum(kind, "validity", alert.Validity, securityalertv1.KnownSecretValidities); err != nil {
		return securityalertv1.SecretScanningAlert{}, err
	}
	if err := validateOptionalEnum(kind, "resolution", alert.Resolution, securityalertv1.KnownSecretResolutions); err != nil {
		return securityalertv1.SecretScanningAlert{}, err
	}
	return alert, nil
}

// EncodeSecurityAlertSecretScanningAlert marshals a
// securityalertv1.SecretScanningAlert into the map[string]any payload shape an
// Envelope carries. It is the inverse of
// DecodeSecurityAlertSecretScanningAlert for schema-version-1 payloads; the
// struct declares no raw-secret field, so the encoded map cannot carry one.
func EncodeSecurityAlertSecretScanningAlert(alert securityalertv1.SecretScanningAlert) (map[string]any, error) {
	return encodeDirectPayload(alert)
}

// DecodeSecurityAlertScanningCoverage decodes env.Payload into the latest
// securityalertv1.ScanningCoverage struct for the
// "security_alert.scanning_coverage" fact kind (eshu-hq/eshu#13065).
//
// On schema major 1, decode enforces a closed root key set (any undeclared key
// dead-letters as input_invalid), requires non-blank alert_kind (closed enum),
// provider, and collection_coverage_state (closed enum), and rejects a
// negative alert_count when present.
func DecodeSecurityAlertScanningCoverage(env Envelope) (securityalertv1.ScanningCoverage, error) {
	const kind = FactKindSecurityAlertScanningCoverage
	if major(env.SchemaVersion) == "1" {
		if err := rejectUndeclaredPayloadKeys[securityalertv1.ScanningCoverage](kind, env.Payload); err != nil {
			return securityalertv1.ScanningCoverage{}, err
		}
	}
	coverage, err := decodeLatestMajor[securityalertv1.ScanningCoverage](kind, env)
	if err != nil {
		return securityalertv1.ScanningCoverage{}, err
	}
	for _, req := range []struct{ field, value string }{
		{"alert_kind", coverage.AlertKind},
		{"provider", coverage.Provider},
		{"collection_coverage_state", coverage.CollectionCoverageState},
	} {
		if err := validateRequiredNonBlank(kind, req.field, req.value); err != nil {
			return securityalertv1.ScanningCoverage{}, err
		}
	}
	if err := validateRequiredEnum(kind, "alert_kind", coverage.AlertKind, securityalertv1.KnownScanningAlertKinds); err != nil {
		return securityalertv1.ScanningCoverage{}, err
	}
	if err := validateRequiredEnum(kind, "collection_coverage_state", coverage.CollectionCoverageState, securityalertv1.KnownScanningCoverageStates); err != nil {
		return securityalertv1.ScanningCoverage{}, err
	}
	if coverage.AlertCount != nil && *coverage.AlertCount < 0 {
		return securityalertv1.ScanningCoverage{}, invalidFieldDecodeError(kind, "alert_count", errors.New("must be non-negative"))
	}
	return coverage, nil
}

// EncodeSecurityAlertScanningCoverage marshals a
// securityalertv1.ScanningCoverage into the map[string]any payload shape an
// Envelope carries. It is the inverse of DecodeSecurityAlertScanningCoverage
// for schema-version-1 payloads.
func EncodeSecurityAlertScanningCoverage(coverage securityalertv1.ScanningCoverage) (map[string]any, error) {
	return encodeDirectPayload(coverage)
}

func validateRequiredEnum(factKind, field, value string, members []string) error {
	for _, member := range members {
		if value == member {
			return nil
		}
	}
	return invalidFieldDecodeError(factKind, field, errors.New("value outside the closed enum"))
}

// rejectUndeclaredPayloadKeys returns a classified input_invalid *DecodeError
// for the first payload key (in sorted order, so the error is deterministic)
// that payload struct T does not declare. The error names the key and never
// echoes its value.
func rejectUndeclaredPayloadKeys[T any](factKind string, payload map[string]any) error {
	known := map[string]struct{}{}
	for _, key := range payloadKeySetOf(reflect.TypeFor[T]()).Known {
		known[key] = struct{}{}
	}
	var undeclared []string
	for key := range payload {
		if _, ok := known[key]; !ok {
			undeclared = append(undeclared, key)
		}
	}
	if len(undeclared) == 0 {
		return nil
	}
	sort.Strings(undeclared)
	return invalidFieldDecodeError(factKind, undeclared[0], errors.New("undeclared key; this kind has a closed key set"))
}

// validateOptionalEnum rejects a present value outside members. A nil value is
// an absent optional and passes. The error never echoes the rejected value:
// on the secret scanning kind a misrouted value could be a credential.
func validateOptionalEnum(factKind, field string, value *string, members []string) error {
	if value == nil {
		return nil
	}
	for _, member := range members {
		if *value == member {
			return nil
		}
	}
	return invalidFieldDecodeError(factKind, field, errors.New("value outside the closed enum"))
}
