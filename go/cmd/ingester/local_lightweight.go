// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"time"

	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"

	"github.com/eshu-hq/eshu/go/internal/projector/canonical"
	"github.com/eshu-hq/eshu/go/internal/projector/runtime"
	reduceradmission "github.com/eshu-hq/eshu/go/internal/reducer/engine/admission"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

type lightweightCanonicalWriter struct{}

func (lightweightCanonicalWriter) Write(context.Context, canonical.CanonicalMaterialization) error {
	return nil
}

type lightweightReducerIntentWriter struct{}

func (lightweightReducerIntentWriter) Enqueue(_ context.Context, intents []runtime.ReducerIntent) (runtime.IntentResult, error) {
	return runtime.IntentResult{Count: len(intents)}, nil
}

type noopCloser struct{}

func (noopCloser) Close() error {
	return nil
}

func ingesterLocalLightweight(getenv func(string) string) bool {
	if strings.EqualFold(strings.TrimSpace(getenv("ESHU_DISABLE_NEO4J")), "true") {
		return true
	}
	return strings.TrimSpace(getenv("ESHU_QUERY_PROFILE")) == "local_lightweight"
}

func maybeLocalLightweightCanonicalWriter(getenv func(string) string) (runtime.CanonicalWriter, io.Closer, bool) {
	if !ingesterLocalLightweight(getenv) {
		return nil, nil, false
	}
	return lightweightCanonicalWriter{}, noopCloser{}, true
}

func reducerIntentWriterForProfile(getenv func(string) string, fallback runtime.ReducerIntentWriter) runtime.ReducerIntentWriter {
	if ingesterLocalLightweight(getenv) {
		return lightweightReducerIntentWriter{}
	}
	return fallback
}

// ingesterAdmissionIntentWriter builds the ingester's reducer intent
// writer: the deployment profile's inner queue writer wrapped with the
// shared reducer admission gate (#10882 decision 3). The local
// lightweight profile has no real reducer queue behind it, so it keeps
// the profile writer unwrapped instead of gating against a database that
// is not there.
func ingesterAdmissionIntentWriter(
	database db.ExecQueryer,
	getenv func(string) string,
	instruments *telemetry.Instruments,
	logger *slog.Logger,
) (runtime.ReducerIntentWriter, error) {
	inner := reducerIntentWriterForProfile(getenv, reducerqueue.NewReducerQueue(database, "ingester", time.Minute))
	if ingesterLocalLightweight(getenv) {
		return inner, nil
	}
	return reduceradmission.AdmissionIntentWriter(database, inner, getenv, instruments, logger)
}

// ingesterSourcePacer builds the projector's pre-write source consult
// (#10882 F8): a slowed source's claim is released before any canonical or
// content write. It is nil when the per-source leg is unconfigured and under
// the local lightweight profile, which has no reducer queue to measure.
func ingesterSourcePacer(
	database db.ExecQueryer,
	getenv func(string) string,
	instruments *telemetry.Instruments,
	logger *slog.Logger,
) (reduceradmission.ProjectorSourcePacer, error) {
	if ingesterLocalLightweight(getenv) {
		return nil, nil
	}
	return reduceradmission.NewSourcePacer(database, getenv, instruments, logger)
}
