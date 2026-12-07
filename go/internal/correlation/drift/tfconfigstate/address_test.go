// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfconfigstate

import "testing"

func TestResourceAddressKey(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		address string
		want    string
		wantOK  bool
	}{
		{name: "root resource", address: "aws_vpc.main", want: "aws_vpc.main", wantOK: true},
		{name: "root count index", address: "aws_subnet.private[index:0]", want: "aws_subnet.private", wantOK: true},
		{name: "root foreach key hash", address: "aws_subnet.private[key:abc123]", want: "aws_subnet.private", wantOK: true},
		{name: "root foreach quoted key with dot", address: `aws_route53_record.this["api.example.com"]`, want: "aws_route53_record.this", wantOK: true},
		{name: "single module", address: "module.vpc.aws_subnet.private", want: "aws_subnet.private", wantOK: true},
		{name: "nested modules with quoted dot index", address: `module.env["prod.us"].module.vpc[0].aws_subnet.private[index:1]`, want: "aws_subnet.private", wantOK: true},
		{name: "data prefix preserved", address: "module.net.data.aws_ami.ubuntu[0]", want: "data.aws_ami.ubuntu", wantOK: true},
		{name: "empty address fails closed", address: "", want: "", wantOK: false},
		{name: "module only fails closed", address: "module.vpc", want: "", wantOK: false},
		{name: "single identifier fails closed", address: "aws_vpc", want: "", wantOK: false},
		{name: "unterminated quote fails closed", address: `module.vpc["prod.aws_subnet.private`, want: "", wantOK: false},
		{name: "unterminated bracket fails closed", address: "aws_subnet.private[index:0", want: "", wantOK: false},
		{name: "empty module name fails closed", address: "module..aws_vpc.main", want: "", wantOK: false},
		{name: "unbalanced closing bracket in module name fails closed", address: "module.a]b[.aws_vpc.main", want: "", wantOK: false},
		{name: "unbalanced closing bracket in resource type fails closed", address: "aws_vpc]b[.main", want: "", wantOK: false},
		{name: "incomplete data source address fails closed", address: "data.aws_ami", want: "", wantOK: false},
		{name: "module incomplete data source address fails closed", address: "module.x.data.aws_ami", want: "", wantOK: false},
		{name: "data source missing type fails closed", address: "data..ubuntu", want: "", wantOK: false},
		{name: "data source missing name fails closed", address: "data.aws_ami.", want: "", wantOK: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, ok := ResourceAddressKey(tc.address)
			if ok != tc.wantOK {
				t.Fatalf("ResourceAddressKey(%q) ok = %v, want %v (got=%q)", tc.address, ok, tc.wantOK, got)
			}
			if got != tc.want {
				t.Fatalf("ResourceAddressKey(%q) = %q, want %q", tc.address, got, tc.want)
			}
		})
	}
}

func TestStripTrailingIndexSuffix(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		address string
		want    string
		wantOK  bool
	}{
		{name: "preserves module prefix", address: `module.vpc["a.b"].aws_subnet.private[index:2]`, want: `module.vpc["a.b"].aws_subnet.private`, wantOK: true},
		{name: "preserves bracket inside quoted key", address: `aws_iam_policy.this["read[only]"]`, want: "aws_iam_policy.this", wantOK: true},
		{name: "unindexed unchanged", address: "aws_vpc.main", want: "aws_vpc.main", wantOK: true},
		{name: "non-trailing bracket unchanged", address: "module.vpc[0].aws_subnet.private", want: "module.vpc[0].aws_subnet.private", wantOK: true},
		{name: "unmatched close bracket fails closed", address: "aws_vpc.main]", want: "", wantOK: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, ok := StripTrailingIndexSuffix(tc.address)
			if ok != tc.wantOK {
				t.Fatalf("StripTrailingIndexSuffix(%q) ok = %v, want %v (got=%q)", tc.address, ok, tc.wantOK, got)
			}
			if got != tc.want {
				t.Fatalf("StripTrailingIndexSuffix(%q) = %q, want %q", tc.address, got, tc.want)
			}
		})
	}
}
