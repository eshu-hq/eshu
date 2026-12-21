// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package factschema

import (
	"fmt"

	awsv1 "github.com/eshu-hq/eshu/sdk/go/factschema/aws/v1"
)

// DecodeAWSServiceAttempt decodes env.Payload into the latest
// awsv1.ServiceAttempt struct for the "aws_service_attempt" fact kind,
// dispatching on env.SchemaVersion major per Contract System v1 §3.2 and
// rejecting a blank or whitespace-only account_id, region, or service_kind,
// and an outcome outside the closed enum. Callers receive either the decoded
// struct or a classified *DecodeError; they must never substitute a zero-value
// struct on error.
func DecodeAWSServiceAttempt(env Envelope) (awsv1.ServiceAttempt, error) {
	attempt, err := decodeLatestMajor[awsv1.ServiceAttempt](FactKindAWSServiceAttempt, env)
	if err != nil {
		return awsv1.ServiceAttempt{}, err
	}
	for _, req := range []struct{ field, value string }{
		{"account_id", attempt.AccountID},
		{"region", attempt.Region},
		{"service_kind", attempt.ServiceKind},
	} {
		if err := validateRequiredNonBlank(FactKindAWSServiceAttempt, req.field, req.value); err != nil {
			return awsv1.ServiceAttempt{}, err
		}
	}
	switch attempt.Outcome {
	case awsv1.AttemptOutcomeSucceeded, awsv1.AttemptOutcomeDegraded, awsv1.AttemptOutcomeFailed:
		return attempt, nil
	default:
		return awsv1.ServiceAttempt{}, &DecodeError{
			FactKind:       FactKindAWSServiceAttempt,
			Classification: ClassificationInputInvalid,
			Field:          "outcome",
			Err:            fmt.Errorf("field %q: invalid value %q", "outcome", attempt.Outcome),
		}
	}
}

// EncodeAWSServiceAttempt marshals an awsv1.ServiceAttempt into the
// map[string]any payload shape an Envelope carries. It is the inverse of
// DecodeAWSServiceAttempt for schema-version-1 payloads.
func EncodeAWSServiceAttempt(attempt awsv1.ServiceAttempt) (map[string]any, error) {
	return encodeDirectPayload(attempt)
}
