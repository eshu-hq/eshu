// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package entrypoints

// serviceTemplate renders a collector command's service.go: the cassette
// service, the claimed service with its claim store selection through
// go/internal/collector/claim/store (#8875), and the claim id helper.
const serviceTemplate = managedHeader + `package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"log/slog"
	"sync/atomic"
	"time"

	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/collector"
	"github.com/eshu-hq/eshu/go/internal/collector/claim/store"
	"{{.Source.ImportPath}}"
	"github.com/eshu-hq/eshu/go/internal/replay/cassette"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	pgingestion "github.com/eshu-hq/eshu/go/internal/storage/postgres/ingestion"
	workflowcontrol "github.com/eshu-hq/eshu/go/internal/storage/postgres/workflow/control"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

var fallbackClaimSequence uint64

// buildCassetteService wires a credential-free cassette source onto the shared collector commit boundary.
func buildCassetteService(
	database db.ExecQueryer,
	cassettePath string,
	tracer trace.Tracer,
	instruments *telemetry.Instruments,
	logger *slog.Logger,
) (collector.Service, error) {
	src, err := cassette.NewSource(cassettePath)
	if err != nil {
		return collector.Service{}, fmt.Errorf("load cassette: %w", err)
	}
	committer := pgingestion.NewIngestionStore(database)
	committer.Logger = logger
	committer.Instruments = instruments
	return collector.Service{
		Source:       src,
		Committer:    committer,
		PollInterval: 24 * time.Hour,
		Tracer:       tracer,
		Instruments:  instruments,
		Logger:       logger,
	}, nil
}

func buildClaimedService(
	database db.ExecQueryer,
	getenv func(string) string,
	tracer trace.Tracer,
	instruments *telemetry.Instruments,
	logger *slog.Logger,
) (collector.ClaimedService, error) {
	config, err := loadClaimedRuntimeConfig(getenv)
	if err != nil {
		return collector.ClaimedService{}, err
	}
	{{.Source.ConfigAttacher}}(&config.Source, tracer, instruments)
	source, err := {{.Source.Constructor}}(config.Source)
	if err != nil {
		return collector.ClaimedService{}, err
	}
	committer := pgingestion.NewIngestionStore(database)
	committer.Logger = logger
	committer.Instruments = instruments
	// Instruments lets the grant leg's latch transitions reach the
	// eshu_dp_workflow_claim_pacing_* series; a nil value silences them. The leg
	// consults, and so records them, only when config.SourceBackpressure.Enabled()
	// holds (#10882).
	controlStore := workflowcontrol.NewWorkflowControlStore(database)
	controlStore.Instruments = instruments
	claimStore, err := store.New(context.Background(), store.Options{
		Service:     "{{.RuntimeName}}",
		Getenv:      getenv,
		Postgres:    controlStore,
		Logger:      logger,
		Instruments: instruments,
	})
	if err != nil {
		return collector.ClaimedService{}, err
	}
	if claimStore.Pinner != nil {
		// A plane-held claim has no core claim row: fence commits on the plane (#9376).
		committer.ClaimPlane = &pgingestion.ClaimPlaneFence{Pinner: claimStore.Pinner, Tracer: tracer, Instruments: instruments}
	}
	// Per-source reducer backpressure (#10882): the direct grant path
	// consults through SourceBackpressure under the shared env contract.
	// An enabled leg without a control store that serves the consult is
	// a startup refusal, never a silent no-throttle.
	var sourceBackpressure *workflow.SourceBackpressureConfig
	if config.SourceBackpressure.Enabled() {
		if _, ok := claimStore.Store.(collector.SourceBackpressureChecker); !ok {
			return collector.ClaimedService{}, fmt.Errorf(
				"source backpressure enabled but the claim store does not serve CheckSourceBackpressure: refusing startup rather than claiming unpaced")
		}
		sourceBackpressure = &config.SourceBackpressure
	}
	return collector.ClaimedService{
		ControlStore:        claimStore.Store,
		Source:              source,
		Committer:           committer,
		CollectorKind:       {{.CollectorKindExpr}},
		CollectorInstanceID: config.Instance.InstanceID,
		OwnerID:             config.OwnerID,
		ClaimIDFunc:         newClaimID,
		PollInterval:        config.PollInterval,
		ClaimLeaseTTL:       config.ClaimLeaseTTL,
		HeartbeatInterval:   config.HeartbeatInterval,
		{{- if .MaxAttemptsExpr }}
		MaxAttempts:         {{.MaxAttemptsExpr}},
		{{- end }}
		SourceBackpressure:  sourceBackpressure,
		Clock:               time.Now,
		Tracer:              tracer,
		Instruments:         instruments,
	}, nil
}

func newClaimID() string {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err == nil {
		return "{{.ClaimIDPrefix}}-" + hex.EncodeToString(raw[:])
	}
	next := atomic.AddUint64(&fallbackClaimSequence, 1)
	return fmt.Sprintf("{{.ClaimIDPrefix}}-fallback-%d-%d", time.Now().UTC().UnixNano(), next)
}

func {{.Source.ConfigAttacher}}(config *{{.Source.ConfigType}}, tracer trace.Tracer, instruments *telemetry.Instruments) {
	config.Tracer = tracer
	config.Instruments = instruments
}
`
