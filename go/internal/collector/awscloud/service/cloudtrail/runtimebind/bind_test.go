// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package runtimebind_test

import (
	"context"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"

	"github.com/eshu-hq/eshu/go/internal/collector/awscloud"
	"github.com/eshu-hq/eshu/go/internal/collector/awscloud/awsruntime"
	"github.com/eshu-hq/eshu/go/internal/collector/awscloud/catalog"
	svc "github.com/eshu-hq/eshu/go/internal/collector/awscloud/service/cloudtrail"
	_ "github.com/eshu-hq/eshu/go/internal/collector/awscloud/service/cloudtrail/runtimebind"
)

type nonConfigLease struct{}

func (nonConfigLease) Release() error { return nil }

// TestCloudTrailRuntimeBindRegisters confirms importing the binding
// installs both the metadata CloudTrail scanner builder and the dual-opt-in
// bounded CloudTrail activity enricher builder.
func TestCloudTrailRuntimeBindRegisters(t *testing.T) {
	t.Parallel()

	build, ok := awsruntime.LookupBuilder(catalog.ServiceCloudTrail)
	if !ok {
		t.Fatalf("LookupBuilder(%q) ok = false, want true", catalog.ServiceCloudTrail)
	}
	scanner, err := build(awsruntime.ScannerDeps{
		AWSConfig: aws.Config{Region: "us-east-1"},
		Boundary:  awscloud.Boundary{AccountID: "123456789012", Region: "us-east-1", ServiceKind: catalog.ServiceCloudTrail},
	})
	if err != nil {
		t.Fatalf("build() error = %v", err)
	}
	if scanner == nil {
		t.Fatalf("build() returned nil scanner")
	}

	enrichBuilder, ok := awsruntime.LookupCloudTrailActivityEnricherBuilder()
	if !ok || enrichBuilder == nil {
		t.Fatal("LookupCloudTrailActivityEnricherBuilder() ok = false, want true")
	}

	// Dual opt-in remains strictly OFF when either flag is false.
	enricherOff := enrichBuilder(awsruntime.CloudTrailEnricherDeps{EnvEnabled: false})
	boundary := awscloud.Boundary{AccountID: "123456789012", Region: "us-east-1", ServiceKind: catalog.ServiceGuardDuty}
	envs, err := enricherOff.EnrichClaim(context.Background(), awsruntime.Target{
		CloudTrailLookup: awsruntime.CloudTrailLookupConfig{Enabled: true},
	}, boundary, nonConfigLease{}, nil)
	if err != nil || len(envs) != 0 {
		t.Fatalf("disabled enricher = (%d, %v), want (0, nil)", len(envs), err)
	}

	// When both flags are true, non-AWSConfigLease fails closed.
	enricherOn := enrichBuilder(awsruntime.CloudTrailEnricherDeps{EnvEnabled: true})
	if _, err := enricherOn.EnrichClaim(context.Background(), awsruntime.Target{
		CloudTrailLookup: awsruntime.CloudTrailLookupConfig{Enabled: true},
	}, boundary, nonConfigLease{}, nil); err == nil {
		t.Fatal("expected error for non-AWSConfigLease when dual opt-in is enabled")
	}
}

func TestApplyCloudTrailLookupEnvUsesRegisteredParser(t *testing.T) {
	t.Parallel()

	var cfg awsruntime.Config
	if err := awsruntime.ApplyCloudTrailLookupEnv(&cfg, func(string) string { return "" }); err != nil {
		t.Fatalf("unset env error = %v", err)
	}
	if cfg.CloudTrailLookupEnabled {
		t.Fatal("unset env must keep CloudTrailLookupEnabled=false")
	}

	if err := awsruntime.ApplyCloudTrailLookupEnv(&cfg, func(k string) string {
		if k == svc.EnvAWSCloudTrailLookupEnabled {
			return "true"
		}
		return ""
	}); err != nil {
		t.Fatalf("true env error = %v", err)
	}
	if !cfg.CloudTrailLookupEnabled {
		t.Fatal("true env must set CloudTrailLookupEnabled=true")
	}

	if err := awsruntime.ApplyCloudTrailLookupEnv(&cfg, func(k string) string {
		if k == svc.EnvAWSCloudTrailLookupEnabled {
			return "not-a-bool"
		}
		return ""
	}); err == nil || !strings.Contains(err.Error(), svc.EnvAWSCloudTrailLookupEnabled) {
		t.Fatalf("invalid env error = %v, want error naming %s", err, svc.EnvAWSCloudTrailLookupEnabled)
	}
}
