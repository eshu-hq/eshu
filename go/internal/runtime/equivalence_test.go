// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package runtime

import (
	"reflect"
	"testing"
)

var (
	_ = NewAdminMux
	_ = ResolveAPIKey
	_ = IsTruthy
	_ = OpenBoundedPostgres
	_ = LoadConfig
	_ = LoadGraphBackend
	_ = LoadPostgresConfig
	_ = ConfigurePostgresPool
	_ = OpenPostgres
	_ = OpenPostgresWithSession
	_ = OpenPostgresWithSessionHooks
	_ = LoadNeo4jConfig
	_ = ApplyNeo4jConfig
	_ = OpenNeo4jDriver
	_ = NewNeo4jDriverLazy
	_ = NewHTTPServer
	_ = NewLegacyWorkloadRetirementHandler
	_ = NewLifecycle
	_ = ConfigureMemoryLimit
	_ = NewStatusMetricsHandler
	_ = NewCompositeMetricsHandler
	_ = NewObservability
	_ = NewPprofServer
	_ = NewProcessGroupCommand
	_ = PostgresReadinessProbe
	_ = ReadinessProbesForDependencies
	_ = GraphReadinessProbe
	_ = NewRecoveryHandler
	_ = LoadRetryPolicyConfig
	_ = LoadPostgresRoleContract
	_ = OpenPostgresForWorkload
	_ = OpenPostgresForWorkloadWithSessionHooks
	_ = NewStatusAdminMux
	_ = NewStatusRequestHandler
	_ = WithRecoveryHandler
	_ = WithLegacyWorkloadRetirement
	_ = WithPrometheusHandler
	_ = WithReadinessProbes
	_ = NewStatusAdminServer
	_ = NewStatusMetricsServer
	_ = NewOrphanReaper
	_ = StartOrphanReaper
	_ = EnableChildSubreaper
)

func TestExportedTypeSurface(t *testing.T) {
	tests := []struct {
		name string
		want reflect.Type
	}{
		{name: "AdminCheck", want: reflect.TypeOf((*AdminCheck)(nil)).Elem()},
		{name: "AdminMuxConfig", want: reflect.TypeOf((*AdminMuxConfig)(nil)).Elem()},
		{name: "Config", want: reflect.TypeOf((*Config)(nil)).Elem()},
		{name: "GraphBackend", want: reflect.TypeOf((*GraphBackend)(nil)).Elem()},
		{name: "PostgresConfig", want: reflect.TypeOf((*PostgresConfig)(nil)).Elem()},
		{name: "PostgresPoolSetter", want: reflect.TypeOf((*PostgresPoolSetter)(nil)).Elem()},
		{name: "Neo4jConfig", want: reflect.TypeOf((*Neo4jConfig)(nil)).Elem()},
		{name: "HTTPServerConfig", want: reflect.TypeOf((*HTTPServerConfig)(nil)).Elem()},
		{name: "HTTPServer", want: reflect.TypeOf((*HTTPServer)(nil)).Elem()},
		{name: "LegacyWorkloadRetirer", want: reflect.TypeOf((*LegacyWorkloadRetirer)(nil)).Elem()},
		{name: "LegacyWorkloadRetirementHandler", want: reflect.TypeOf((*LegacyWorkloadRetirementHandler)(nil)).Elem()},
		{name: "ContextRunner", want: reflect.TypeOf((*ContextRunner)(nil)).Elem()},
		{name: "Lifecycle", want: reflect.TypeOf((*Lifecycle)(nil)).Elem()},
		{name: "Observability", want: reflect.TypeOf((*Observability)(nil)).Elem()},
		{name: "ReadinessProbe", want: reflect.TypeOf((*ReadinessProbe)(nil)).Elem()},
		{name: "RecoveryHandler", want: reflect.TypeOf((*RecoveryHandler)(nil)).Elem()},
		{name: "RepositoryReindexRequest", want: reflect.TypeOf((*RepositoryReindexRequest)(nil)).Elem()},
		{name: "RetryPolicyConfig", want: reflect.TypeOf((*RetryPolicyConfig)(nil)).Elem()},
		{name: "PostgresWorkload", want: reflect.TypeOf((*PostgresWorkload)(nil)).Elem()},
		{name: "PostgresRoute", want: reflect.TypeOf((*PostgresRoute)(nil)).Elem()},
		{name: "PostgresRoleRouteAssertion", want: reflect.TypeOf((*PostgresRoleRouteAssertion)(nil)).Elem()},
		{name: "PostgresRoleContract", want: reflect.TypeOf((*PostgresRoleContract)(nil)).Elem()},
		{name: "RequestState", want: reflect.TypeOf((*RequestState)(nil)).Elem()},
		{name: "ScanRequest", want: reflect.TypeOf((*ScanRequest)(nil)).Elem()},
		{name: "ReindexRequest", want: reflect.TypeOf((*ReindexRequest)(nil)).Elem()},
		{name: "StatusRequestStore", want: reflect.TypeOf((*StatusRequestStore)(nil)).Elem()},
		{name: "StatusRequestHandler", want: reflect.TypeOf((*StatusRequestHandler)(nil)).Elem()},
		{name: "StatusAdminOption", want: reflect.TypeOf((*StatusAdminOption)(nil)).Elem()},
		{name: "OrphanReaper", want: reflect.TypeOf((*OrphanReaper)(nil)).Elem()},
	}
	for _, tt := range tests {
		if tt.want.Name() != tt.name {
			t.Errorf("type name = %q, want %q", tt.want.Name(), tt.name)
		}
	}
}

func TestExportedValueSurface(t *testing.T) {
	values := []any{
		GraphBackendNeo4j,
		DefaultMemLimitRatio,
		MinMemLimit,
		PprofAddrEnvVar,
		PostgresWorkloadRuntime,
		PostgresWorkloadAPI,
		PostgresWorkloadMCP,
		PostgresWorkloadCoordinator,
		PostgresWorkloadBootstrap,
		PostgresWorkloadAdvisoryProducer,
		PostgresRouteWriter,
		PostgresRouteReader,
		PostgresRouteControl,
		PostgresRouteBootstrap,
		PostgresRouteProducer,
		ReindexIngesterRepository,
		RequestStateIdle,
		RequestStatePending,
		RequestStateRunning,
		RequestStateCompleted,
		RequestStateFailed,
		DefaultOrphanReaperMinAge,
		DefaultOrphanReaperInterval,
	}
	for i, v := range values {
		if v == nil {
			t.Errorf("values[%d] is nil", i)
		}
	}
}
