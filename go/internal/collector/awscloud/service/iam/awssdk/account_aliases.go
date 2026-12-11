// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package awssdk

import (
	"context"

	awsiam "github.com/aws/aws-sdk-go-v2/service/iam"
)

// ListAccountAliases returns the IAM account aliases for the configured AWS
// account. AWS allows one alias per account; the list shape mirrors the API.
//
// Errors are returned unchanged, including AccessDenied. recordAPICall has
// already counted the failure as result="error", and iam.Scanner decides
// whether a denial is a soft skip so every Client implementation behaves the
// same way.
func (c *Client) ListAccountAliases(ctx context.Context) ([]string, error) {
	paginator := awsiam.NewListAccountAliasesPaginator(c.aliasAPI, &awsiam.ListAccountAliasesInput{})
	var aliases []string
	for paginator.HasMorePages() {
		var page *awsiam.ListAccountAliasesOutput
		err := c.recordAPICall(ctx, "ListAccountAliases", func(callCtx context.Context) error {
			var err error
			page, err = paginator.NextPage(callCtx)
			return err
		})
		if err != nil {
			return nil, err
		}
		aliases = append(aliases, page.AccountAliases...)
	}
	return aliases, nil
}
