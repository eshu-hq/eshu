// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package iam

import (
	"errors"
	"fmt"
	"strings"

	"github.com/aws/smithy-go"

	"github.com/eshu-hq/eshu/go/internal/collector/awscloud"
	"github.com/eshu-hq/eshu/go/internal/collector/awscloud/catalog"
	"github.com/eshu-hq/eshu/go/internal/facts"
)

const (
	// warningKindAccountAliasAccessDenied marks a scan where ListAccountAliases
	// was denied and the aws_account display name was therefore skipped.
	warningKindAccountAliasAccessDenied = "iam_account_alias_access_denied"
	// errorClassAccessDenied is the aws_warning error_class for permission
	// denials.
	errorClassAccessDenied = "access_denied"
)

// isAccessDenied reports whether err unwraps to a smithy API error that AWS
// uses for a missing IAM permission.
func isAccessDenied(err error) bool {
	var apiErr smithy.APIError
	if !errors.As(err, &apiErr) {
		return false
	}
	switch apiErr.ErrorCode() {
	case "AccessDenied", "AccessDeniedException":
		return true
	default:
		return false
	}
}

// accountAliasWarning builds the soft-skip aws_warning emitted when the
// credentials may not call iam:ListAccountAliases. Every other IAM fact is
// still emitted; only the human-readable account name is missing.
func accountAliasWarning(boundary awscloud.Boundary) (facts.Envelope, error) {
	envelope, err := awscloud.NewWarningEnvelope(awscloud.WarningObservation{
		Boundary:       boundary,
		WarningKind:    warningKindAccountAliasAccessDenied,
		ErrorClass:     errorClassAccessDenied,
		Message:        "IAM ListAccountAliases skipped due to access denied",
		SourceRecordID: "iam:list-account-aliases",
	})
	if err != nil {
		return facts.Envelope{}, fmt.Errorf("build IAM account alias warning: %w", err)
	}
	return envelope, nil
}

// accountAliasEnvelope builds the aws_account resource carrying the account
// alias as its name. It returns ok=false when there is nothing to emit: no
// non-blank alias, or no boundary account ID to key the node on. The aws_account
// ARN is the account root ARN; its partition comes from an ARN observed in the
// same scan (so GovCloud and China match the real resource nodes even when the
// IAM boundary region is "global") and falls back to the boundary region.
func accountAliasEnvelope(
	boundary awscloud.Boundary,
	aliases []string,
	observedARNs []string,
) (envelope facts.Envelope, ok bool, err error) {
	alias := firstNonBlank(aliases)
	accountID := strings.TrimSpace(boundary.AccountID)
	if alias == "" || accountID == "" {
		return facts.Envelope{}, false, nil
	}
	partition := awscloud.PartitionForBoundary(boundary)
	for _, arn := range observedARNs {
		if strings.HasPrefix(strings.TrimSpace(arn), "arn:") {
			partition = awscloud.PartitionFromARN(arn)
			break
		}
	}
	accountARN := "arn:" + partition + ":iam::" + accountID + ":root"
	envelope, err = awscloud.NewResourceEnvelope(awscloud.ResourceObservation{
		Boundary:           boundary,
		ARN:                accountARN,
		ResourceID:         accountARN,
		ResourceType:       catalog.ResourceTypeAWSAccount,
		Name:               alias,
		Attributes:         map[string]any{"account_alias": alias},
		CorrelationAnchors: []string{accountARN, accountID, alias},
		SourceRecordID:     accountARN,
	})
	if err != nil {
		return facts.Envelope{}, false, fmt.Errorf("build IAM account alias resource: %w", err)
	}
	return envelope, true, nil
}

func firstNonBlank(values []string) string {
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

// observedARNs collects the principal and policy ARNs seen in one IAM scan, in
// a stable order, so accountAliasEnvelope can inherit their partition.
func observedARNs(
	roles []Role,
	users []User,
	policies []Policy,
	profiles []InstanceProfile,
	oidcProviders []OIDCProvider,
) []string {
	arns := make([]string, 0, len(roles)+len(users)+len(policies)+len(profiles)+len(oidcProviders))
	for _, role := range roles {
		arns = append(arns, role.ARN)
	}
	for _, user := range users {
		arns = append(arns, user.ARN)
	}
	for _, policy := range policies {
		arns = append(arns, policy.ARN)
	}
	for _, profile := range profiles {
		arns = append(arns, profile.ARN)
	}
	for _, provider := range oidcProviders {
		arns = append(arns, provider.ARN)
	}
	return arns
}
