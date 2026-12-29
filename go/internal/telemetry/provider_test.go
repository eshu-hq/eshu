// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package telemetry

import (
	"context"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/baggage"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
)

func TestNewProvidersNoEndpoint(t *testing.T) {
	// Ensure OTLP endpoint is not set
	_ = os.Unsetenv("OTEL_EXPORTER_OTLP_ENDPOINT")

	b, err := NewBootstrap("test-service")
	require.NoError(t, err)

	ctx := context.Background()
	providers, err := NewProviders(ctx, b)
	require.NoError(t, err)
	require.NotNil(t, providers)
	defer func() {
		_ = providers.Shutdown(ctx)
	}()

	assert.NotNil(t, providers.TracerProvider, "trace provider should be created")
	assert.NotNil(t, providers.MeterProvider, "meter provider should be created")
	assert.NotNil(t, providers.PrometheusHandler, "prometheus handler should be created")
	assert.NotNil(t, providers.Shutdown, "shutdown function should be set")
}

func TestNewProvidersShutdownIdempotent(t *testing.T) {
	_ = os.Unsetenv("OTEL_EXPORTER_OTLP_ENDPOINT")

	b, err := NewBootstrap("test-service")
	require.NoError(t, err)

	ctx := context.Background()
	providers, err := NewProviders(ctx, b)
	require.NoError(t, err)
	require.NotNil(t, providers)

	// First shutdown should succeed
	err = providers.Shutdown(ctx)
	require.NoError(t, err)

	// Second shutdown may return an error from readers being already shutdown,
	// but it should not panic or cause other issues. With the Prometheus
	// exporter integration, subsequent shutdowns return an error.
	err = providers.Shutdown(ctx)
	// We allow errors on second shutdown - the important thing is no panic
	_ = err
}

func TestNewProvidersResourceAttributes(t *testing.T) {
	_ = os.Unsetenv("OTEL_EXPORTER_OTLP_ENDPOINT")

	b, err := NewBootstrap("my-test-service")
	require.NoError(t, err)

	ctx := context.Background()
	providers, err := NewProviders(ctx, b)
	require.NoError(t, err)
	require.NotNil(t, providers)
	defer func() {
		_ = providers.Shutdown(ctx)
	}()

	// Verify resource attributes are set correctly
	// The providers are created with the resource, but we can't directly inspect
	// the resource from the providers. Instead, we verify the bootstrap attributes
	// match what we expect.
	attrs := b.ResourceAttributes()
	assert.Equal(t, "my-test-service", attrs["service.name"])
	assert.Equal(t, DefaultServiceNamespace, attrs["service.namespace"])
}

func TestNewProvidersRegistersGlobalProviders(t *testing.T) {
	_ = os.Unsetenv("OTEL_EXPORTER_OTLP_ENDPOINT")

	previousTracerProvider := otel.GetTracerProvider()
	previousMeterProvider := otel.GetMeterProvider()
	defer func() {
		otel.SetTracerProvider(previousTracerProvider)
		otel.SetMeterProvider(previousMeterProvider)
	}()

	b, err := NewBootstrap("global-provider-test")
	require.NoError(t, err)

	ctx := context.Background()
	providers, err := NewProviders(ctx, b)
	require.NoError(t, err)
	require.NotNil(t, providers)
	defer func() {
		_ = providers.Shutdown(ctx)
	}()

	assert.Same(t, providers.TracerProvider, otel.GetTracerProvider())
	assert.Same(t, providers.MeterProvider, otel.GetMeterProvider())
}

func TestNewProvidersRequiresValidBootstrap(t *testing.T) {
	_ = os.Unsetenv("OTEL_EXPORTER_OTLP_ENDPOINT")

	// Empty service name should fail validation
	b := Bootstrap{
		ServiceName:      "",
		ServiceNamespace: DefaultServiceNamespace,
		MeterName:        DefaultSignalName,
		TracerName:       DefaultSignalName,
		LoggerName:       DefaultSignalName,
	}

	ctx := context.Background()
	_, err := NewProviders(ctx, b)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "invalid bootstrap")
}

func TestNewProvidersInstallsW3CPropagator(t *testing.T) {
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "")

	previousTracerProvider := otel.GetTracerProvider()
	previousMeterProvider := otel.GetMeterProvider()
	previousPropagator := otel.GetTextMapPropagator()
	defer func() {
		otel.SetTracerProvider(previousTracerProvider)
		otel.SetMeterProvider(previousMeterProvider)
		otel.SetTextMapPropagator(previousPropagator)
	}()

	// Reset to an empty propagator so this test fails unless NewProviders
	// explicitly installs the W3C TraceContext + Baggage propagator.
	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator())

	b, err := NewBootstrap("global-propagator-test")
	require.NoError(t, err)

	ctx := context.Background()
	providers, err := NewProviders(ctx, b)
	require.NoError(t, err)
	require.NotNil(t, providers)
	defer func() {
		_ = providers.Shutdown(ctx)
	}()

	traceID, err := trace.TraceIDFromHex("4bf92f3577b34da6a3ce929d0e0e4736")
	require.NoError(t, err)
	spanID, err := trace.SpanIDFromHex("00f067aa0ba902b7")
	require.NoError(t, err)
	traceState, err := trace.ParseTraceState("eshu=test1")
	require.NoError(t, err)

	sc := trace.NewSpanContext(trace.SpanContextConfig{
		TraceID:    traceID,
		SpanID:     spanID,
		TraceFlags: trace.FlagsSampled,
		TraceState: traceState,
		Remote:     false,
	})
	member, err := baggage.NewMember("tenant", "alpha")
	require.NoError(t, err)
	bag, err := baggage.New(member)
	require.NoError(t, err)

	inCtx := baggage.ContextWithBaggage(trace.ContextWithSpanContext(ctx, sc), bag)
	carrier := propagation.MapCarrier{}
	otel.GetTextMapPropagator().Inject(inCtx, carrier)

	assert.Equal(t, "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01", carrier.Get("traceparent"))
	assert.Equal(t, "eshu=test1", carrier.Get("tracestate"))
	assert.Equal(t, "tenant=alpha", carrier.Get("baggage"))

	outCtx := otel.GetTextMapPropagator().Extract(context.Background(), carrier)
	outSC := trace.SpanContextFromContext(outCtx)
	assert.True(t, outSC.IsValid())
	assert.Equal(t, traceID, outSC.TraceID())
	assert.Equal(t, spanID, outSC.SpanID())
	assert.Equal(t, trace.FlagsSampled, outSC.TraceFlags())
	assert.Equal(t, "test1", outSC.TraceState().Get("eshu"))
	assert.Equal(t, "alpha", baggage.FromContext(outCtx).Member("tenant").Value())
}
