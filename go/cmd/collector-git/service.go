// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"log/slog"
	"time"

	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/collector"
	"github.com/eshu-hq/eshu/go/internal/collector/githost"
	"github.com/eshu-hq/eshu/go/internal/collector/githost/preparse"
	"github.com/eshu-hq/eshu/go/internal/collector/githost/rest"
	"github.com/eshu-hq/eshu/go/internal/collector/gitsatellite"
	"github.com/eshu-hq/eshu/go/internal/repomembership"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	membershipstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/membership"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/webhook"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

const defaultCollectorPollInterval = time.Second

func buildCollectorService(
	database postgres.SQLDB,
	getenv func(string) string,
	tracer trace.Tracer,
	instruments *telemetry.Instruments,
	logger *slog.Logger,
) (collector.Service, error) {
	config, err := githost.LoadRepoSyncConfig("collector-git", getenv)
	if err != nil {
		return collector.Service{}, err
	}
	discoveryOptions, err := githost.LoadDiscoveryOptionsFromEnv(getenv)
	if err != nil {
		return collector.Service{}, err
	}

	committer := postgres.NewIngestionStore(database)
	committer.Logger = logger
	committer.Instruments = instruments

	snapshotOptions := githost.SatelliteOptions{
		BinaryPath:       gitsatellite.ResolveBinaryPath(getenv),
		ReposDir:         config.ReposDir,
		SCIP:             githost.LoadSnapshotSCIPConfig(getenv),
		GoTypesEnabled:   githost.LoadGoTypesEnabledFromEnv(getenv),
		ParseWorkers:     config.ParseWorkers,
		DiscoveryOptions: discoveryOptions,
		EmitDataflow:     githost.LoadEmitDataflowGate(getenv),
		GitlabHost:       config.GitlabHost,
	}
	// One configuration source for the pre-parse identity the selectors
	// compare and stamp (#7978 follow-up): built from the same satellite
	// options GitSource forwards, so the identity cannot drift from what the
	// satellite parses with.
	preparseSource := func() preparse.Config { return githost.PreparseConfigFor(snapshotOptions, config, nil, nil) }

	// committer doubles as the delta-baseline resolver so git delta syncs
	// baseline on the last projected commit per scope rather than local HEAD
	// (epic #2340).
	// One GitHub discovery failure counter per process, shared by both
	// selectors so a retryable mint failure on the webhook sync path is capped
	// the same way as a listing failure (#8084).
	discoveryFailures := &rest.Failures{}
	nativeSelector := &githost.NativeRepositorySelector{
		DiscoveryFailures: discoveryFailures,
		Config:            config,
		Logger:            logger,
		BaselineResolver:  committer,
		Instruments:       instruments,
		Preparse:          preparseSource,
		// Only the native selector sees a full githubOrg listing, so only it
		// records repository selection observations (#7625).
		SelectionObserver: repomembership.Observer{
			Store:       membershipstore.NewObservationStore(database),
			Instruments: instruments,
			Logger:      logger,
		},
	}
	// #10882 schedule leg, shared with the ingester: while the git
	// source is slowed, repo selection stretches its per-repo minimum
	// resync interval. Unset leaves every-cycle selection untouched.
	selectionStore := postgres.NewWorkflowControlStore(database)
	selectionStore.Instruments = instruments
	if err := nativeSelector.WireSelectionBackpressure(selectionStore, getenv); err != nil {
		return collector.Service{}, err
	}
	selector := githost.RepositorySelector(nativeSelector)
	handoffConfig := githost.LoadWebhookTriggerHandoffConfig("collector-git", getenv)
	if handoffConfig.Enabled {
		triggerStore := webhookstore.NewWebhookTriggerStore(database)
		// The scheduled sweep yields to a queued trigger at a
		// repository boundary (#8123): the same store answers the
		// read-only probe, and the trigger is claimed next cycle
		// instead of after the sweep tail.
		nativeSelector.SweepYieldProbe = triggerStore
		nativeSelector.SweepYieldMaxPerSweep = handoffConfig.SweepMaxYields
		nativeSelector.SweepYieldCheckEvery = handoffConfig.SweepYieldCheckEvery
		selector = githost.PriorityRepositorySelector{Selectors: []githost.RepositorySelector{
			githost.WebhookTriggerRepositorySelector{
				DiscoveryFailures: discoveryFailures,
				Config:            config,
				Store:             triggerStore,
				Owner:             handoffConfig.Owner,
				ClaimLimit:        handoffConfig.ClaimLimit,
				ClaimLeaseWindow:  handoffConfig.ClaimLeaseWindow,
				MaxClaimAttempts:  handoffConfig.MaxClaimAttempts,
				Logger:            logger,
				BaselineResolver:  committer,
				Instruments:       instruments,
				Preparse:          preparseSource,
			},
			selector,
		}}
	}

	return collector.Service{
		Source: &githost.GitSource{
			Component:              "collector-git",
			Selector:               selector,
			SnapshotOptions:        snapshotOptions,
			SnapshotWorkers:        config.SnapshotWorkers,
			LargeRepoThreshold:     config.LargeRepoThreshold,
			LargeRepoMaxConcurrent: config.LargeRepoMaxConcurrent,
			StreamBuffer:           config.StreamBuffer,
			Tracer:                 tracer,
			Instruments:            instruments,
			Logger:                 logger,
		},
		Committer:    committer,
		DeadLetters:  postgres.NewCollectorGenerationDeadLetterStore(database),
		PollInterval: defaultCollectorPollInterval,
		Tracer:       tracer,
		Instruments:  instruments,
		Logger:       logger,
	}, nil
}
