// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package factschema

import (
	"errors"
	"reflect"
	"strconv"
	"strings"
	"testing"

	securityalertv1 "github.com/eshu-hq/eshu/sdk/go/factschema/securityalert/v1"
)

// assertInvalidField checks a value-validation rejection: input_invalid,
// Field populated with the offending key, and the key quoted in the message
// without claiming it was a missing required field.
func assertInvalidField(t *testing.T, decodeErr *DecodeError, field string) {
	t.Helper()
	if decodeErr.Classification != ClassificationInputInvalid {
		t.Fatalf("Classification = %q, want %q", decodeErr.Classification, ClassificationInputInvalid)
	}
	if decodeErr.Field != field {
		t.Fatalf("Field = %q, want %q for a value rejection", decodeErr.Field, field)
	}
	if strings.Contains(decodeErr.Error(), "missing required field") {
		t.Fatalf("error %q must not report missing required field for a value rejection", decodeErr.Error())
	}
	if !strings.Contains(decodeErr.Error(), ": invalid field "+strconv.Quote(field)) {
		t.Fatalf("error %q does not name invalid field %q", decodeErr.Error(), field)
	}
}

func scanningStr(value string) *string { return &value }

func scanningInt64(value int64) *int64 { return &value }

func scanningBool(value bool) *bool { return &value }

// fullCodeScanningAlert populates every CodeScanningAlert field so the
// round-trip test proves each json tag survives encode and decode.
func fullCodeScanningAlert() securityalertv1.CodeScanningAlert {
	return securityalertv1.CodeScanningAlert{
		RepositoryID:                "repository:r_0123abcd",
		RuleID:                      "js/sql-injection",
		Provider:                    scanningStr("github_code_scanning"),
		ProviderRepositoryID:        scanningStr("github.com/eshu-hq/eshu"),
		RepositoryName:              scanningStr("eshu-hq/eshu"),
		ProviderAlertID:             scanningStr("https://api.github.com/repos/eshu-hq/eshu/code-scanning/alerts/42"),
		ProviderAlertNumber:         scanningInt64(42),
		ProviderState:               scanningStr("open"),
		RuleName:                    scanningStr("Database query built from user-controlled sources"),
		RuleSeverity:                scanningStr("error"),
		Severity:                    scanningStr("high"),
		CWEs:                        []string{"CWE-89"},
		ToolName:                    scanningStr("CodeQL"),
		ToolVersion:                 scanningStr("2.19.0"),
		FilePath:                    scanningStr("src/db/query.js"),
		StartLine:                   scanningInt64(10),
		EndLine:                     scanningInt64(12),
		StartColumn:                 scanningInt64(5),
		EndColumn:                   scanningInt64(40),
		Ref:                         scanningStr("refs/heads/main"),
		CommitSHA:                   scanningStr("0123456789abcdef0123456789abcdef01234567"),
		Category:                    scanningStr(".github/workflows/codeql.yml:analyze/language:javascript"),
		DismissedReason:             scanningStr("false positive"),
		SourceURL:                   scanningStr("https://github.com/eshu-hq/eshu/security/code-scanning/42"),
		CreatedAt:                   scanningStr("2026-12-01T10:00:00Z"),
		UpdatedAt:                   scanningStr("2026-12-02T10:00:00Z"),
		DismissedAt:                 scanningStr("2026-12-03T10:00:00Z"),
		FixedAt:                     scanningStr("2026-12-04T10:00:00Z"),
		SourceFreshness:             scanningStr("active"),
		CollectionCoverageState:     scanningStr("complete"),
		CollectionTruncated:         scanningBool(false),
		CollectionPagesFetched:      scanningInt64(2),
		CollectionStateFilter:       scanningStr("all"),
		CollectionIncompleteReasons: []string{"code_scanning_page_limit_reached"},
		CorrelationAnchors:          []string{"repository:r_0123abcd", "js/sql-injection"},
		CollectorInstanceID:         scanningStr("collector-security-alerts-1"),
	}
}

// fullSecretScanningAlert populates every SecretScanningAlert field.
func fullSecretScanningAlert() securityalertv1.SecretScanningAlert {
	return securityalertv1.SecretScanningAlert{
		RepositoryID:                "repository:r_0123abcd",
		SecretType:                  "github_personal_access_token",
		Provider:                    scanningStr("github_secret_scanning"),
		ProviderRepositoryID:        scanningStr("github.com/eshu-hq/eshu"),
		RepositoryName:              scanningStr("eshu-hq/eshu"),
		ProviderAlertID:             scanningStr("https://api.github.com/repos/eshu-hq/eshu/secret-scanning/alerts/7"),
		ProviderAlertNumber:         scanningInt64(7),
		ProviderState:               scanningStr("resolved"),
		SecretTypeDisplayName:       scanningStr("GitHub Personal Access Token"),
		Validity:                    scanningStr(securityalertv1.SecretValidityInactive),
		Resolution:                  scanningStr(securityalertv1.SecretResolutionRevoked),
		PushProtectionBypassed:      scanningBool(false),
		PubliclyLeaked:              scanningBool(false),
		MultiRepo:                   scanningBool(false),
		LocationType:                scanningStr("commit"),
		CommitSHA:                   scanningStr("0123456789abcdef0123456789abcdef01234567"),
		FilePath:                    scanningStr("config/settings.yaml"),
		StartLine:                   scanningInt64(3),
		EndLine:                     scanningInt64(3),
		StartColumn:                 scanningInt64(10),
		EndColumn:                   scanningInt64(50),
		SourceURL:                   scanningStr("https://github.com/eshu-hq/eshu/security/secret-scanning/7"),
		CreatedAt:                   scanningStr("2026-12-01T10:00:00Z"),
		UpdatedAt:                   scanningStr("2026-12-02T10:00:00Z"),
		ResolvedAt:                  scanningStr("2026-12-03T10:00:00Z"),
		SourceFreshness:             scanningStr("active"),
		CollectionCoverageState:     scanningStr("complete"),
		CollectionTruncated:         scanningBool(false),
		CollectionPagesFetched:      scanningInt64(1),
		CollectionStateFilter:       scanningStr("all"),
		CollectionIncompleteReasons: []string{"secret_scanning_page_limit_reached"},
		CorrelationAnchors:          []string{"repository:r_0123abcd", "github_personal_access_token"},
		CollectorInstanceID:         scanningStr("collector-security-alerts-1"),
	}
}

func TestCodeScanningAlertRoundTrip(t *testing.T) {
	t.Parallel()

	want := fullCodeScanningAlert()
	payload, err := EncodeSecurityAlertCodeScanningAlert(want)
	if err != nil {
		t.Fatalf("EncodeSecurityAlertCodeScanningAlert() error = %v", err)
	}
	got, err := DecodeSecurityAlertCodeScanningAlert(Envelope{SchemaVersion: "1.0.0", Payload: payload})
	if err != nil {
		t.Fatalf("DecodeSecurityAlertCodeScanningAlert() error = %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("round trip mismatch\n got: %#v\nwant: %#v", got, want)
	}
}

func TestSecretScanningAlertRoundTrip(t *testing.T) {
	t.Parallel()

	want := fullSecretScanningAlert()
	payload, err := EncodeSecurityAlertSecretScanningAlert(want)
	if err != nil {
		t.Fatalf("EncodeSecurityAlertSecretScanningAlert() error = %v", err)
	}
	got, err := DecodeSecurityAlertSecretScanningAlert(Envelope{SchemaVersion: "1.0.0", Payload: payload})
	if err != nil {
		t.Fatalf("DecodeSecurityAlertSecretScanningAlert() error = %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("round trip mismatch\n got: %#v\nwant: %#v", got, want)
	}
}

func TestScanningAlertsMinimalPayloadDecodes(t *testing.T) {
	t.Parallel()

	code, err := DecodeSecurityAlertCodeScanningAlert(Envelope{SchemaVersion: "1.0.0", Payload: map[string]any{
		"repository_id": "repository:r_1",
		"rule_id":       "go/path-injection",
	}})
	if err != nil {
		t.Fatalf("minimal code scanning alert error = %v", err)
	}
	if code.ProviderAlertNumber != nil || code.StartLine != nil {
		t.Fatalf("absent optionals decoded non-nil: %#v", code)
	}

	secret, err := DecodeSecurityAlertSecretScanningAlert(Envelope{SchemaVersion: "1.0.0", Payload: map[string]any{
		"repository_id": "repository:r_1",
		"secret_type":   "aws_access_key_id",
	}})
	if err != nil {
		t.Fatalf("minimal secret scanning alert error = %v", err)
	}
	if secret.Validity != nil || secret.Resolution != nil {
		t.Fatalf("absent optionals decoded non-nil: %#v", secret)
	}
}

func TestScanningAlertsRejectBlankRequiredIdentity(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		decode  func(Envelope) error
		payload map[string]any
		field   string
	}{
		{"code blank repository_id", decodeError(DecodeSecurityAlertCodeScanningAlert), map[string]any{"repository_id": " ", "rule_id": "r"}, "repository_id"},
		{"code blank rule_id", decodeError(DecodeSecurityAlertCodeScanningAlert), map[string]any{"repository_id": "repository:r_1", "rule_id": ""}, "rule_id"},
		{"secret blank repository_id", decodeError(DecodeSecurityAlertSecretScanningAlert), map[string]any{"repository_id": "", "secret_type": "t"}, "repository_id"},
		{"secret blank secret_type", decodeError(DecodeSecurityAlertSecretScanningAlert), map[string]any{"repository_id": "repository:r_1", "secret_type": "\t"}, "secret_type"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := tc.decode(Envelope{SchemaVersion: "1.0.0", Payload: tc.payload})
			var decodeErr *DecodeError
			if !errors.As(err, &decodeErr) {
				t.Fatalf("error = %v, want *DecodeError", err)
			}
			assertInvalidField(t, decodeErr, tc.field)
		})
	}
}

func TestSecretScanningAlertRejectsUnknownEnumValues(t *testing.T) {
	t.Parallel()

	for _, field := range []string{"validity", "resolution"} {
		t.Run(field, func(t *testing.T) {
			t.Parallel()
			payload := map[string]any{
				"repository_id": "repository:r_1",
				"secret_type":   "aws_access_key_id",
				field:           "not-a-member",
			}
			_, err := DecodeSecurityAlertSecretScanningAlert(Envelope{SchemaVersion: "1.0.0", Payload: payload})
			var decodeErr *DecodeError
			if !errors.As(err, &decodeErr) {
				t.Fatalf("error = %v, want *DecodeError", err)
			}
			assertInvalidField(t, decodeErr, field)
		})
	}
}

func TestSecretScanningAlertAcceptsEveryEnumMember(t *testing.T) {
	t.Parallel()

	for _, validity := range securityalertv1.KnownSecretValidities {
		payload := map[string]any{"repository_id": "repository:r_1", "secret_type": "t", "validity": validity}
		if _, err := DecodeSecurityAlertSecretScanningAlert(Envelope{SchemaVersion: "1.0.0", Payload: payload}); err != nil {
			t.Fatalf("validity %q error = %v", validity, err)
		}
	}
	for _, resolution := range securityalertv1.KnownSecretResolutions {
		payload := map[string]any{"repository_id": "repository:r_1", "secret_type": "t", "resolution": resolution}
		if _, err := DecodeSecurityAlertSecretScanningAlert(Envelope{SchemaVersion: "1.0.0", Payload: payload}); err != nil {
			t.Fatalf("resolution %q error = %v", resolution, err)
		}
	}
}

func TestScanningAlertsRejectUnsupportedMajor(t *testing.T) {
	t.Parallel()

	for name, decode := range map[string]func(Envelope) error{
		"code":   decodeError(DecodeSecurityAlertCodeScanningAlert),
		"secret": decodeError(DecodeSecurityAlertSecretScanningAlert),
	} {
		err := decode(Envelope{SchemaVersion: "2.0.0", Payload: map[string]any{
			"repository_id": "repository:r_1", "rule_id": "r", "secret_type": "t",
		}})
		if !errors.Is(err, ErrUnsupportedSchemaMajor) {
			t.Fatalf("%s: error = %v, want ErrUnsupportedSchemaMajor", name, err)
		}
	}
}

// decodeError adapts a typed public decoder to an error-only probe so table
// tests can drive several decoders with one envelope shape.
func decodeError[T any](decode func(Envelope) (T, error)) func(Envelope) error {
	return func(env Envelope) error {
		_, err := decode(env)
		return err
	}
}
