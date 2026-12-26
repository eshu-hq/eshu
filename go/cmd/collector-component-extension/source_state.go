// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"fmt"
	"log/slog"
	"time"

	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/collector/extensionhost"
	"github.com/eshu-hq/eshu/go/internal/collector/extensionhost/awscarry"
	scannerimagehost "github.com/eshu-hq/eshu/go/internal/collector/extensionhost/scannerimage"
	"github.com/eshu-hq/eshu/go/internal/collector/extensionhost/vulnerability"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/carry"
	pgscanner "github.com/eshu-hq/eshu/go/internal/storage/postgres/scannerimage"
	vulnerabilitystore "github.com/eshu-hq/eshu/go/internal/storage/postgres/vulnerability"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

// sourceStateRecorder returns the host-owned source-state writer for a
// collector kind, or nil when the kind has none. Only
// vulnerability_intelligence has one (#9420): the retired in-tree collector
// wrote vulnerability_source_states, and the extracted collector has no
// storage handle by design, so the host writes the rows from claim outcomes
// through the same store the in-tree command used. pollInterval is
// ClaimedService's minimum retry delay, so next_retry_at matches the delay
// the claim actually gets.
func sourceStateRecorder(
	kind scope.CollectorKind,
	database db.ExecQueryer,
	instanceID string,
	pollInterval time.Duration,
	instruments *telemetry.Instruments,
	logger *slog.Logger,
) (extensionhost.ClaimOutcomeRecorder, error) {
	if kind != scope.CollectorVulnerabilityIntelligence {
		return nil, nil
	}
	recorder, err := vulnerability.NewRecorder(vulnerability.Config{
		Store:               vulnerabilitystore.NewVulnerabilitySourceStateStore(database),
		CollectorInstanceID: instanceID,
		RetryDelay:          pollInterval,
		MaxAttempts:         workflow.DefaultClaimMaxAttempts(),
		Instruments:         instruments,
		Logger:              logger,
	})
	if err != nil {
		return nil, err
	}
	return recorder, nil
}

// claimCommitPolicy returns the host commit policy for a collector kind,
// or nil when the kind has none. Only vulnerability_intelligence has one:
// the GHSA window policy arms the per-stream cursor compare-and-advance
// and write-once from the snapshot's stated covered_through (#10037),
// and the NVD baseline policy arms the per-run checkpoint
// compare-and-advance from the snapshot's stamped chunk verdict (#10728),
// because the extracted collector holds no storage handle by design. Each
// policy handles only its own scope family; every other claim keeps its
// existing commit behavior.
func claimCommitPolicy(
	kind scope.CollectorKind,
	instanceID string,
	instruments *telemetry.Instruments,
	logger *slog.Logger,
) (extensionhost.ClaimCommitPolicy, error) {
	if kind != scope.CollectorVulnerabilityIntelligence {
		return nil, nil
	}
	ghsa, err := extensionhost.NewGHSAWindowCommitPolicy(instanceID, instruments, logger)
	if err != nil {
		return nil, err
	}
	baseline, err := extensionhost.NewNVDBaselineCommitPolicy(instanceID, instruments, logger)
	if err != nil {
		return nil, err
	}
	return extensionhost.CombineClaimCommitPolicies(ghsa, baseline), nil
}

// awsCarryForward returns the AWS transient carry-forward decision for the
// aws collector kind, or nil for every other kind (#12471). It reads the
// predecessor from the same database the ingestion committer writes to, so
// the read and the in-transaction verification see one fact store.
// componentID seeds carried fact ids exactly as the host seeds its own. The
// carry bound comes from ESHU_AWS_CARRY_FORWARD_MAX_AGE, read for the aws
// kind only, so a malformed value fails only the host it applies to.
func awsCarryForward(
	kind scope.CollectorKind,
	getenv func(string) string,
	database db.ExecQueryer,
	componentID string,
	instruments *telemetry.Instruments,
	logger *slog.Logger,
	tracer trace.Tracer,
) (*awscarry.Carrier, error) {
	if kind != scope.CollectorAWS {
		return nil, nil
	}
	maxAge, err := awsCarryMaxAge(getenv)
	if err != nil {
		return nil, err
	}
	store, err := carry.NewStore(database)
	if err != nil {
		return nil, err
	}
	store.Instruments = instruments
	store.Logger = logger
	return awscarry.NewCarrier(awscarry.CarrierConfig{
		Store: store, ComponentID: componentID, Instruments: instruments, Logger: logger, Tracer: tracer,
		MaxAge: maxAge, Now: time.Now,
	})
}

// scannerImageHostSeams wires the ADR-0001 split claim-plane derived image
// target resolver and scan-result receipt recorder for scanner_worker hosts
// (#13319). Every other collector kind gets nil seams. Non-image://derived/
// scanner_worker scopes (such as go-reachability://) pass through untouched.
func scannerImageHostSeams(
	kind scope.CollectorKind,
	database db.ExecQueryer,
	extensionConfig map[string]any,
	logger *slog.Logger,
) (extensionhost.DerivedTargetResolver, extensionhost.ClaimOutcomeRecorder, error) {
	if kind != scope.CollectorScannerWorker {
		return nil, nil, nil
	}
	registryDomainsJSON, err := scannerimagehost.ExtractRegistryDomainsJSON(extensionConfig)
	if err != nil {
		return nil, nil, fmt.Errorf("scanner image host seams: %w", err)
	}
	store := pgscanner.NewStore(database, nil)
	resolver := scannerimagehost.DerivedImageTargetResolver(store, registryDomainsJSON)
	recorder, err := scannerimagehost.NewOutcomeRecorder(store, registryDomainsJSON, logger)
	if err != nil {
		return nil, nil, fmt.Errorf("scanner image host seams: %w", err)
	}
	return resolver, recorder, nil
}
