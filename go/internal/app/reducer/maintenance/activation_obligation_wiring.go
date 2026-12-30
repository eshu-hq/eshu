// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package maintenance

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/reducer/maintenance/obligation"
	"github.com/eshu-hq/eshu/go/internal/reducer/workload/cross/repo"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/activation"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	pgingestion "github.com/eshu-hq/eshu/go/internal/storage/postgres/ingestion"
	pgtfstate "github.com/eshu-hq/eshu/go/internal/storage/postgres/tfstate"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

const (
	// activationObligationConsumerEnabledEnv turns on the #7584 activation
	// obligation consumer. It is on by default since the #7638 default flip;
	// setting it to false restores the old behavior, under which
	// ProjectorQueue.Ack still writes obligations and they stay pending
	// until retention removes their generation.
	activationObligationConsumerEnabledEnv = "ESHU_ACTIVATION_OBLIGATION_CONSUMER_ENABLED"
	// activationObligationLeaseEnv overrides how long one claim holds an
	// obligation (#7638 item 2, arbiter-ruled 30m interim). An unparsable
	// or non-positive value uses the default, as the other reducer
	// maintenance knobs do; lower the default back only when a corpus-scale
	// targeted pass measurement re-measures p99 far below the
	// lease-minus-a-fifth deadline.
	activationObligationLeaseEnv = "ESHU_ACTIVATION_OBLIGATION_LEASE"
	// activationObligationPollIntervalEnv overrides the wait after a cycle
	// that claimed nothing. An unparsable or non-positive value uses the
	// default, as the other reducer maintenance knobs do.
	activationObligationPollIntervalEnv = "ESHU_ACTIVATION_OBLIGATION_POLL_INTERVAL"
	// activationObligationWorkersEnv overrides the number of concurrent
	// claim loops. An unparsable or non-positive value uses the default, as
	// the other reducer maintenance knobs do.
	activationObligationWorkersEnv = "ESHU_ACTIVATION_OBLIGATION_WORKERS"
	// crossRepoBackwardEvidenceMaxWaitEnv overrides how long one repair cycle
	// of deployment_mapping defers on missing backward_evidence_committed
	// before escalating to CrossRepoBackwardEvidenceStaleFailureClass (#12876).
	// An unparsable or non-positive value uses crossrepo.DefaultBackwardEvidenceMaxWait (2h).
	crossRepoBackwardEvidenceMaxWaitEnv = "ESHU_REDUCER_CROSS_REPO_BACKWARD_EVIDENCE_MAX_WAIT"
)

// newActivationObligationIngestionStore builds the activation obligation
// maintainer's store with the reducer's backend-caller label (#10102). It is
// the single construction site activationObligationRunnerFor uses, so the
// targeted-maintenance seam always reports LoadTerraformRemoteStateIndex
// reads as caller=reducer.
func newActivationObligationIngestionStore(database db.ExecQueryer, instruments *telemetry.Instruments) pgingestion.IngestionStore {
	ingestion := pgingestion.NewIngestionStore(database)
	ingestion.Instruments = instruments
	ingestion.TerraformBackendCaller = pgtfstate.TerraformBackendCallerReducer
	return ingestion
}

// activationObligationRunnerFor builds the activation obligation consumer,
// or nil when it is disabled. Its maintainer is the partition-scoped pass on
// the obligation's own (scope, generation); the whole-corpus pass is never
// wired here. The lease owner is process-unique so a restarted reducer never
// renews a dead process's lease.
func ActivationObligationRunnerFor(
	getenv func(string) string,
	database db.ExecQueryer,
	tracer trace.Tracer,
	instruments *telemetry.Instruments,
	logger *slog.Logger,
) (*obligation.Runner, error) {
	if !LoadBoolOrDefault(getenv, activationObligationConsumerEnabledEnv, true) {
		return nil, nil
	}
	storeDB, ok := database.(activation.Database)
	if !ok {
		return nil, fmt.Errorf("%s=true requires a database that supports transactions", activationObligationConsumerEnabledEnv)
	}
	ingestion := newActivationObligationIngestionStore(database, instruments)
	return &obligation.Runner{
		Store:      activation.RunnerStore{Store: activation.NewStore(storeDB)},
		Maintainer: pgingestion.NewActivationMaintainer(ingestion, tracer, instruments),
		Config: obligation.Config{
			Owner:        LoadProcessUniqueProjectionLeaseOwner(getenv, "", "activation-obligation-consumer"),
			Lease:        LoadDurationOrDefault(getenv, activationObligationLeaseEnv, obligation.DefaultActivationLease),
			PollInterval: LoadDurationOrDefault(getenv, activationObligationPollIntervalEnv, obligation.DefaultActivationPollInterval),
			Workers:      LoadPositiveIntOrDefault(getenv, activationObligationWorkersEnv, obligation.DefaultActivationWorkers),
		},
		Instruments: instruments,
		Logger:      logger,
		Tracer:      tracer,
	}, nil
}

// BackwardEvidenceInapplicableLookup wires the PK-seek lookup that lets
// cross-repo resolution bypass backward_evidence_committed when the exact
// generation's activation obligation has terminally retired as inapplicable.
func BackwardEvidenceInapplicableLookup(database db.ExecQueryer) repo.BackwardEvidenceInapplicableLookup {
	if database == nil {
		return nil
	}
	return func(ctx context.Context, scopeID, generationID string) (bool, error) {
		return activation.IsInapplicable(ctx, database, scopeID, generationID)
	}
}

// LoadCrossRepoBackwardEvidenceMaxWait returns the configured bounded deferral
// window for cross-repo backward-evidence readiness, defaulting to
// crossrepo.DefaultBackwardEvidenceMaxWait (2h).
func LoadCrossRepoBackwardEvidenceMaxWait(getenv func(string) string) time.Duration {
	return LoadDurationOrDefault(getenv, crossRepoBackwardEvidenceMaxWaitEnv, repo.DefaultBackwardEvidenceMaxWait)
}
