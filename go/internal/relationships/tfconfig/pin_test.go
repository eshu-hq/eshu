// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfconfig

import "testing"

func TestPinForPrecedence(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		file File
		res  Resource
		want Pin
	}{
		{
			name: "unpinned resource uses implied local name and union major",
			res:  Resource{Type: "aws_s3_bucket"},
			want: Pin{Source: "aws", Major: 0, MajorFrom: MajorFromNone},
		},
		{
			name: "single-major constraint pins the major",
			file: File{RequiredProviders: map[string]ProviderRequirement{
				"aws": {Source: "hashicorp/aws", Version: "~> 5.0"},
			}},
			res:  Resource{Type: "aws_s3_bucket"},
			want: Pin{Source: "hashicorp/aws", Major: 5, MajorFrom: MajorFromConstraint},
		},
		{
			name: "lock version beats the constraint",
			file: File{
				RequiredProviders: map[string]ProviderRequirement{
					"aws": {Source: "hashicorp/aws", Version: ">= 5.0"},
				},
				LockVersions: map[string]string{"hashicorp/aws": "6.75.0"},
			},
			res:  Resource{Type: "aws_s3_bucket"},
			want: Pin{Source: "hashicorp/aws", Major: 6, MajorFrom: MajorFromLock},
		},
		{
			name: "lock key with registry host matches the canonical source",
			file: File{
				RequiredProviders: map[string]ProviderRequirement{"aws": {Source: "registry.opentofu.org/hashicorp/aws"}},
				LockVersions:      map[string]string{"registry.terraform.io/hashicorp/aws": "5.100.0"},
			},
			res:  Resource{Type: "aws_s3_bucket"},
			want: Pin{Source: "registry.opentofu.org/hashicorp/aws", Major: 5, MajorFrom: MajorFromLock},
		},
		{
			name: "cross-major constraint falls back to union",
			file: File{RequiredProviders: map[string]ProviderRequirement{
				"aws": {Source: "hashicorp/aws", Version: ">= 5.0, < 7.0"},
			}},
			res:  Resource{Type: "aws_s3_bucket"},
			want: Pin{Source: "hashicorp/aws", Major: 0, MajorFrom: MajorFromNone},
		},
		{
			name: "provider meta-argument selects the local name",
			file: File{RequiredProviders: map[string]ProviderRequirement{
				"google-beta": {Source: "hashicorp/google-beta", Version: "8.1.0"},
			}},
			res:  Resource{Type: "google_compute_instance", ProviderLocalName: "google-beta"},
			want: Pin{Source: "hashicorp/google-beta", Major: 8, MajorFrom: MajorFromConstraint},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := tc.file.PinFor(tc.res); got != tc.want {
				t.Fatalf("PinFor() = %#v, want %#v", got, tc.want)
			}
		})
	}
}
