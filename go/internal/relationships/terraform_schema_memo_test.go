// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationships

import (
	"reflect"
	"sync"
	"testing"

	"github.com/eshu-hq/eshu-sdk/terraformschema"
)

// TestTerraformSchemaMemoMatchesRegistryResolve pins the memoized lookup to
// the registry's own answer for every resolution mode, on the first call and
// on repeat calls (including concurrent ones) that may be served from memory.
func TestTerraformSchemaMemoMatchesRegistryResolve(t *testing.T) {
	resetTerraformSchemaRegistryForTest(t)
	load, err := terraformSchemaRegistry()
	if err != nil {
		t.Fatalf("terraformSchemaRegistry() error = %v", err)
	}

	cases := []struct {
		name, source string
		major        int
		resourceType string
		wantMode     terraformschema.ResolutionMode
	}{
		{"exact v5", "hashicorp/aws", 5, "aws_opsworks_application", terraformschema.ResolutionExact},
		{"absent in v6", "hashicorp/aws", 6, "aws_opsworks_application", terraformschema.ResolutionNotFound},
		{"union", "hashicorp/aws", 0, "aws_opsworks_application", terraformschema.ResolutionUnionFallback},
		{"v6 only", "hashicorp/aws", 6, "aws_appsync_api", terraformschema.ResolutionExact},
		{"bare source", "aws", 0, "aws_sqs_queue", terraformschema.ResolutionUnionFallback},
		{"unknown type", "hashicorp/aws", 5, "aws_not_a_resource", terraformschema.ResolutionNotFound},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			want, wantErr := load.registry.Resolve(tc.source, tc.major, tc.resourceType)
			if want.Mode != tc.wantMode {
				t.Fatalf("registry mode = %q, want %q (fixture drifted)", want.Mode, tc.wantMode)
			}
			var wg sync.WaitGroup
			for range 4 {
				wg.Add(1)
				go func() {
					defer wg.Done()
					for range 3 {
						got, gotErr := load.resolve(tc.source, tc.major, tc.resourceType)
						if !reflect.DeepEqual(got, want) || (gotErr == nil) != (wantErr == nil) {
							t.Errorf("resolve() = (%+v, %v), want (%+v, %v)", got, gotErr, want, wantErr)
						}
					}
				}()
			}
			wg.Wait()
		})
	}
}
