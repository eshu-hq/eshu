// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package awssdk

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"testing"

	awsiam "github.com/aws/aws-sdk-go-v2/service/iam"
	"github.com/aws/smithy-go"
)

// fakeAliasAPI serves canned ListAccountAliases pages in order.
type fakeAliasAPI struct {
	pages []*awsiam.ListAccountAliasesOutput
	err   error
	calls int
}

func (f *fakeAliasAPI) ListAccountAliases(
	_ context.Context,
	_ *awsiam.ListAccountAliasesInput,
	_ ...func(*awsiam.Options),
) (*awsiam.ListAccountAliasesOutput, error) {
	if f.err != nil {
		return nil, f.err
	}
	page := f.pages[f.calls]
	f.calls++
	return page, nil
}

func TestClientListAccountAliasesReadsAllPages(t *testing.T) {
	api := &fakeAliasAPI{pages: []*awsiam.ListAccountAliasesOutput{
		{AccountAliases: []string{"acme-prod"}, IsTruncated: true, Marker: strPtr("page-2")},
		{AccountAliases: []string{"acme-dr"}},
	}}
	got, err := (&Client{aliasAPI: api}).ListAccountAliases(context.Background())
	if err != nil {
		t.Fatalf("ListAccountAliases() error = %v", err)
	}
	if want := []string{"acme-prod", "acme-dr"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("aliases = %#v, want %#v", got, want)
	}
	if api.calls != 2 {
		t.Fatalf("API calls = %d, want 2", api.calls)
	}
}

func TestClientListAccountAliasesEmpty(t *testing.T) {
	api := &fakeAliasAPI{pages: []*awsiam.ListAccountAliasesOutput{{}}}
	got, err := (&Client{aliasAPI: api}).ListAccountAliases(context.Background())
	if err != nil {
		t.Fatalf("ListAccountAliases() error = %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("aliases = %#v, want none", got)
	}
}

func TestClientListAccountAliasesKeepsTypedAccessDenied(t *testing.T) {
	denied := fmt.Errorf("operation error IAM: ListAccountAliases: %w", &smithy.GenericAPIError{
		Code:    "AccessDenied",
		Message: "not authorized",
	})
	_, err := (&Client{aliasAPI: &fakeAliasAPI{err: denied}}).ListAccountAliases(context.Background())
	if err == nil {
		t.Fatal("ListAccountAliases() error = nil, want access denied")
	}
	var apiErr smithy.APIError
	if !errors.As(err, &apiErr) || apiErr.ErrorCode() != "AccessDenied" {
		t.Fatalf("error %v must keep smithy.APIError AccessDenied for the scanner soft-skip", err)
	}
}

func strPtr(value string) *string { return &value }
