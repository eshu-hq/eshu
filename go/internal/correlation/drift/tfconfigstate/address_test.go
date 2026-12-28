// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfconfigstate

import (
	"slices"
	"testing"
)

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

func TestParseModuleChainAndResource(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name         string
		address      string
		wantModules  []string
		wantResource string
		wantOK       bool
	}{
		{name: "root resource", address: "aws_vpc.main", wantModules: nil, wantResource: "aws_vpc.main", wantOK: true},
		{name: "root resource with instance index", address: "aws_subnet.private[0]", wantModules: nil, wantResource: "aws_subnet.private", wantOK: true},
		{name: "root data source", address: "data.aws_ami.ubuntu", wantModules: nil, wantResource: "data.aws_ami.ubuntu", wantOK: true},
		{name: "single module", address: "module.vpc.aws_subnet.private", wantModules: []string{"vpc"}, wantResource: "aws_subnet.private", wantOK: true},
		{name: "nested modules outermost to innermost", address: "module.outer.module.inner.aws_s3_bucket.data", wantModules: []string{"outer", "inner"}, wantResource: "aws_s3_bucket.data", wantOK: true},
		{name: "indexed module call and indexed resource", address: `module.db["primary"].aws_rds_cluster_instance.this[0]`, wantModules: []string{"db"}, wantResource: "aws_rds_cluster_instance.this", wantOK: true},
		{name: "nested indexed modules with quoted dot key", address: `module.env["prod.us"].module.vpc[0].aws_subnet.private[index:1]`, wantModules: []string{"env", "vpc"}, wantResource: "aws_subnet.private", wantOK: true},
		{name: "module data source", address: "module.net.data.aws_ami.ubuntu[0]", wantModules: []string{"net"}, wantResource: "data.aws_ami.ubuntu", wantOK: true},
		{name: "surrounding whitespace trimmed", address: "  module.vpc.aws_vpc.main  ", wantModules: []string{"vpc"}, wantResource: "aws_vpc.main", wantOK: true},
		{name: "empty address fails closed", address: "", wantOK: false},
		{name: "whitespace only fails closed", address: "   ", wantOK: false},
		{name: "module only fails closed", address: "module.vpc", wantOK: false},
		{name: "single identifier fails closed", address: "aws_vpc", wantOK: false},
		{name: "empty module name fails closed", address: "module..aws_vpc.main", wantOK: false},
		{name: "index-only module name fails closed", address: "module.[0].aws_vpc.main", wantOK: false},
		{name: "incomplete data source fails closed", address: "module.x.data.aws_ami", wantOK: false},
		{name: "unterminated quote fails closed", address: `module.vpc["prod.aws_subnet.private`, wantOK: false},
		{name: "unterminated bracket fails closed", address: "module.vpc[0.aws_subnet.private", wantOK: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			modules, resource, ok := ParseModuleChainAndResource(tc.address)
			if ok != tc.wantOK {
				t.Fatalf("ParseModuleChainAndResource(%q) ok = %v, want %v (modules=%v resource=%q)", tc.address, ok, tc.wantOK, modules, resource)
			}
			if !tc.wantOK {
				if modules != nil || resource != "" {
					t.Fatalf("ParseModuleChainAndResource(%q) = (%v, %q), want (nil, %q) on failure", tc.address, modules, resource, "")
				}
				return
			}
			if !slices.Equal(modules, tc.wantModules) {
				t.Fatalf("ParseModuleChainAndResource(%q) modules = %v, want %v", tc.address, modules, tc.wantModules)
			}
			if resource != tc.wantResource {
				t.Fatalf("ParseModuleChainAndResource(%q) resource = %q, want %q", tc.address, resource, tc.wantResource)
			}
		})
	}
}
