// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package runtimebind binds the CloudTrail service scanner and the opt-in
// bounded finding-anchored CloudTrail activity enricher into the awsruntime
// registry. Importing this package for its init side effect adds both
// production builders to the registry without modifying any shared file.
package runtimebind

import (
	"context"
	"fmt"
	"sync"

	"github.com/eshu-hq/eshu/go/internal/collector/awscloud"
	"github.com/eshu-hq/eshu/go/internal/collector/awscloud/awsruntime"
	"github.com/eshu-hq/eshu/go/internal/collector/awscloud/catalog"
	svc "github.com/eshu-hq/eshu/go/internal/collector/awscloud/service/cloudtrail"
	sdkadapter "github.com/eshu-hq/eshu/go/internal/collector/awscloud/service/cloudtrail/awssdk"
	"github.com/eshu-hq/eshu/go/internal/facts"
)

var (
	lookupLimitersMu sync.Mutex
	lookupLimiters   = map[string]*svc.PacedLookupLimiter{}
)

func init() {
	awsruntime.Register(awsruntime.ScannerRegistration{
		ServiceKind: catalog.ServiceCloudTrail,
		Build: func(d awsruntime.ScannerDeps) (awsruntime.ServiceScanner, error) {
			return svc.Scanner{
				Client: sdkadapter.NewClient(d.AWSConfig, d.Boundary, d.Tracer, d.Instruments),
			}, nil
		},
	})
	awsruntime.RegisterCloudTrailLookupEnvParser(svc.ParseLookupEnvEnabled)
	awsruntime.RegisterCloudTrailActivityEnricher(newCloudTrailActivityEnricher)
}

type runtimeCloudTrailEnricher struct {
	deps awsruntime.CloudTrailEnricherDeps
}

func newCloudTrailActivityEnricher(deps awsruntime.CloudTrailEnricherDeps) awsruntime.CloudTrailActivityEnricher {
	return runtimeCloudTrailEnricher{deps: deps}
}

func (e runtimeCloudTrailEnricher) EnrichClaim(
	ctx context.Context,
	target awsruntime.Target,
	boundary awscloud.Boundary,
	lease awsruntime.CredentialLease,
	scanEnvelopes []facts.Envelope,
) ([]facts.Envelope, error) {
	targetCfg := svc.LookupConfig{Enabled: target.CloudTrailLookup.Enabled}
	if !svc.IsLookupEnabled(targetCfg, e.deps.EnvEnabled) {
		return nil, nil
	}
	configLease, ok := lease.(awsruntime.AWSConfigLease)
	if !ok {
		return nil, fmt.Errorf("unsupported AWS credential lease %T for cloudtrail lookup", lease)
	}
	limiter := limiterForAccountRegion(boundary.AccountID, boundary.Region)
	client := sdkadapter.NewLookupClient(
		configLease.AWSConfig(),
		boundary,
		limiter,
		e.deps.Tracer,
		e.deps.Instruments,
	)
	enricher := &svc.ActivityEnricher{
		Client:       client,
		TargetConfig: targetCfg,
		EnvEnabled:   e.deps.EnvEnabled,
		Tracer:       e.deps.Tracer,
		Logger:       e.deps.Logger,
	}
	envelopes, err := enricher.EnrichFromEnvelopes(ctx, boundary, scanEnvelopes)
	if err != nil {
		return nil, fmt.Errorf("enrich cloudtrail activity from envelopes: %w", err)
	}
	return envelopes, nil
}

func limiterForAccountRegion(accountID, region string) *svc.PacedLookupLimiter {
	key := accountID + ":" + region
	lookupLimitersMu.Lock()
	defer lookupLimitersMu.Unlock()
	if limiter, exists := lookupLimiters[key]; exists {
		return limiter
	}
	limiter := svc.NewPacedLookupLimiter(0, nil, nil)
	lookupLimiters[key] = limiter
	return limiter
}
