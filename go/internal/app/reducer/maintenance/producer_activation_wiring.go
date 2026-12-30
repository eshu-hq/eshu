// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package maintenance

import (
	"fmt"
	"log/slog"

	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/reducer/maintenance/obligation"
	"github.com/eshu-hq/eshu/go/internal/reducer/maintenance/producer"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/activation"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	pgingestion "github.com/eshu-hq/eshu/go/internal/storage/postgres/ingestion"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// producerActivationConsumerEnabledEnv turns on the #7635 producer
// activation consumer. On by default since #11942 Stage 2B; parsed via
// LoadBoolOrDefault (1/true/t/yes/y/on enables, 0/false/f/no/n/off disables,
// unset or unparsable falls back to true).
const producerActivationConsumerEnabledEnv = "ESHU_PRODUCER_ACTIVATION_CONSUMER_ENABLED"

// producerActivationRunnerFor builds the producer activation consumer, or
// nil when it is disabled. The lease owner is process-unique so a restarted
// reducer never renews a dead process's lease.
func ProducerActivationRunnerFor(
	getenv func(string) string,
	database db.ExecQueryer,
	tracer trace.Tracer,
	instruments *telemetry.Instruments,
	logger *slog.Logger,
) (*producer.Runner, error) {
	if getenv == nil {
		getenv = func(string) string { return "" }
	}
	if !LoadBoolOrDefault(getenv, producerActivationConsumerEnabledEnv, true) {
		return nil, nil
	}
	storeDB, ok := database.(activation.Database)
	if !ok {
		return nil, fmt.Errorf("%s=true requires a database that supports transactions", producerActivationConsumerEnabledEnv)
	}
	return &producer.Runner{
		Store: pgingestion.ProducerActivationRunnerStore{
			Activation: activation.NewStore(storeDB),
			Ingestion:  pgingestion.NewIngestionStore(database),
		},
		Config: producer.Config{
			Owner: LoadProcessUniqueProjectionLeaseOwner(getenv, "", "producer-activation-consumer"),
		},
		Instruments: instruments,
		Logger:      logger,
		Tracer:      tracer,
	}, nil
}

// ActivationRunners bundles the two activation consumers the reducer
// service wires: the exact-generation obligation consumer (#7584) and the
// producer activation consumer (#7635). Either runner is nil when its
// consumer is disabled.
type ActivationRunners struct {
	Obligation *obligation.Runner
	Producer   *producer.Runner
}

// ActivationRunnersFor builds both activation consumers in one call so the
// service constructor stays under the file cap.
func ActivationRunnersFor(
	getenv func(string) string,
	database db.ExecQueryer,
	tracer trace.Tracer,
	instruments *telemetry.Instruments,
	logger *slog.Logger,
) (ActivationRunners, error) {
	obligation, err := ActivationObligationRunnerFor(getenv, database, tracer, instruments, logger)
	if err != nil {
		return ActivationRunners{}, err
	}
	producer, err := ProducerActivationRunnerFor(getenv, database, tracer, instruments, logger)
	if err != nil {
		return ActivationRunners{}, err
	}
	return ActivationRunners{Obligation: obligation, Producer: producer}, nil
}
