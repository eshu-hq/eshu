// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"context"
	"database/sql"
	"sync/atomic"
	"testing"

	apptelemetry "github.com/eshu-hq/eshu/go/internal/app/reducer/telemetry"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
)

func TestOpenReducerQueueObserverRoutesStandbyAndFallsBackToPrimary(t *testing.T) {
	t.Parallel()

	primary := sql.OpenDB(emptySQLDBConnector{})
	t.Cleanup(func() { _ = primary.Close() })

	t.Run("falls back to primary when no standby configured", func(t *testing.T) {
		t.Parallel()
		observer, gaugeDB, closeFn, err := apptelemetry.OpenReducerQueueObserver(
			context.Background(),
			func(key string) string {
				if key == "ESHU_POSTGRES_DSN" {
					return "postgres://primary.example:5432/eshu?sslmode=disable"
				}
				return ""
			},
			primary,
			nil,
		)
		if err != nil {
			t.Fatalf("apptelemetry.OpenReducerQueueObserver() error = %v, want nil", err)
		}
		defer func() { _ = closeFn() }()
		if observer == nil {
			t.Fatal("observer = nil, want *postgres.QueueObserverStore")
		}
		if gaugeDB != primary {
			t.Fatalf("gaugeDB = %p, want primary %p fallback", gaugeDB, primary)
		}
	})

	t.Run("routes gauge observer to distinct standby reader while leaving primary untouched", func(t *testing.T) {
		t.Parallel()
		var observer *postgres.QueueObserverStore
		var gaugeDB *sql.DB
		var closeFn func() error
		var err error
		observer, gaugeDB, closeFn, err = apptelemetry.OpenReducerQueueObserver(
			context.Background(),
			func(key string) string {
				switch key {
				case "ESHU_POSTGRES_DSN":
					return "postgres://primary.example:5432/eshu?sslmode=disable"
				case "ESHU_POSTGRES_READ_DSN":
					return "postgres://standby.example:5432/eshu?sslmode=disable"
				case "ESHU_POSTGRES_READ_TOPOLOGY":
					return "standby"
				default:
					return ""
				}
			},
			primary,
			nil,
		)
		if err != nil {
			t.Fatalf("apptelemetry.OpenReducerQueueObserver(standby) error = %v, want nil", err)
		}
		defer func() { _ = closeFn() }()
		if observer == nil {
			t.Fatal("observer = nil, want *postgres.QueueObserverStore")
		}
		if gaugeDB == nil || gaugeDB == primary {
			t.Fatalf("gaugeDB = %p, want distinct standby *sql.DB (primary=%p)", gaugeDB, primary)
		}
	})
}

func TestRegisterReducerObservableGaugesWiresStandbyAndClosesOnRefresherStop(t *testing.T) {
	t.Parallel()

	primary := sql.OpenDB(emptySQLDBConnector{})
	t.Cleanup(func() { _ = primary.Close() })

	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })

	instruments, err := telemetry.NewInstruments(provider.Meter("reducer-test"))
	if err != nil {
		t.Fatalf("telemetry.NewInstruments() error = %v", err)
	}

	activeWorkers := new(atomic.Int64)
	graphRefresher, postgresRefresher, err := registerReducerObservableGauges(
		context.Background(),
		instruments,
		provider.Meter("reducer-test"),
		primary,
		activeWorkers,
		nil,
		nil,
		func(key string) string {
			switch key {
			case "ESHU_POSTGRES_DSN":
				return "postgres://primary.example:5432/eshu?sslmode=disable"
			case "ESHU_POSTGRES_READ_DSN":
				return "postgres://standby.example:5432/eshu?sslmode=disable"
			case "ESHU_POSTGRES_READ_TOPOLOGY":
				return "standby"
			case "ESHU_POSTGRES_GAUGE_REFRESH_INTERVAL":
				return "10s"
			case "ESHU_POSTGRES_GAUGE_REFRESH_TIMEOUT":
				return "50ms"
			default:
				return ""
			}
		},
		nil,
	)
	if err != nil {
		t.Fatalf("registerReducerObservableGauges() error = %v", err)
	}
	if postgresRefresher == nil {
		t.Fatal("postgresRefresher = nil, want non-nil refresher")
	}
	if !apptelemetry.HasPostgresGaugeCloser(postgresRefresher) {
		t.Fatal("expected standby closer attached to postgresRefresher")
	}

	ctx, cancel := context.WithCancel(context.Background())
	waitGraph := apptelemetry.StartGraphGaugeRefresher(ctx, graphRefresher)
	waitPostgres := apptelemetry.StartPostgresGaugeRefresher(ctx, postgresRefresher)
	cancel()
	waitGraph()
	waitPostgres()

	if apptelemetry.HasPostgresGaugeCloser(postgresRefresher) {
		t.Fatal("expected standby closer to be invoked and removed when waitPostgres() finished")
	}
}
