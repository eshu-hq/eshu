// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

import (
	"fmt"

	"github.com/eshu-hq/eshu-sdk/factschema"
	awsv1 "github.com/eshu-hq/eshu-sdk/factschema/aws/v1"
	"github.com/eshu-hq/eshu/go/internal/facts"
	factenvelope "github.com/eshu-hq/eshu/go/internal/facts/envelope"
)

// decodeSecurityFindingAWSWarning decodes one aws_warning envelope into the
// typed awsv1.Warning struct through the contracts seam. It is named
// factschema_decode_aws.go so the payload-usage manifest gate sees the
// service_kind read, and it carries the family prefix because that gate
// requires every decode wrapper name to be unique. The sole caller,
// isFindingServiceWarningFact, drops a warning that does not decode: it is not
// a trigger. When another fact schedules the pass, the reducer quarantines it
// only if its service_kind names a finding service.
func decodeSecurityFindingAWSWarning(env facts.Envelope) (awsv1.Warning, error) {
	warning, err := factschema.DecodeAWSWarning(factenvelope.FactSchemaFromInternal(env))
	if err != nil {
		return awsv1.Warning{}, fmt.Errorf("decode %s payload: %w", factschema.FactKindAWSWarning, err)
	}
	return warning, nil
}

// decodeSecurityFindingAWSServiceAttempt decodes one aws_service_attempt
// envelope into the typed awsv1.ServiceAttempt struct through the contracts
// seam. The sole caller, isFindingServiceAttemptFact, drops an attempt that
// does not decode: an undecodable attempt must not schedule a pass.
func decodeSecurityFindingAWSServiceAttempt(env facts.Envelope) (awsv1.ServiceAttempt, error) {
	attempt, err := factschema.DecodeAWSServiceAttempt(factenvelope.FactSchemaFromInternal(env))
	if err != nil {
		return awsv1.ServiceAttempt{}, fmt.Errorf("decode %s payload: %w", factschema.FactKindAWSServiceAttempt, err)
	}
	return attempt, nil
}
