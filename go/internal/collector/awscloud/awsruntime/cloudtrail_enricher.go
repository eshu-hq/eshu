// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package awsruntime

import (
	"fmt"
	"log/slog"
	"strconv"
	"strings"

	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

const envAWSCloudTrailLookupEnabled = "ESHU_AWS_CLOUDTRAIL_LOOKUP_ENABLED"

// CloudTrailEnricherDeps carries the runtime inputs used to build the default
// bounded finding-anchored CloudTrail LookupEvents enricher.
type CloudTrailEnricherDeps struct {
	EnvEnabled  bool
	Tracer      trace.Tracer
	Instruments *telemetry.Instruments
	Logger      *slog.Logger
}

// CloudTrailEnricherBuilder constructs a CloudTrailActivityEnricher from
// runtime-provided dependencies. Production runtimes register this from
// service/cloudtrail/runtimebind so awsruntime keeps no compile-time dependency
// on individual AWS service packages.
type CloudTrailEnricherBuilder func(CloudTrailEnricherDeps) CloudTrailActivityEnricher

// CloudTrailLookupEnvParser parses ESHU_AWS_CLOUDTRAIL_LOOKUP_ENABLED from
// getenv, returning false when unset or blank and failing closed on invalid
// boolean values.
type CloudTrailLookupEnvParser func(func(string) string) (bool, error)

var (
	cloudTrailEnricherBuilder CloudTrailEnricherBuilder
	cloudTrailLookupEnvParser CloudTrailLookupEnvParser
)

// LookupCloudTrailActivityEnricherBuilder returns the registered production
// CloudTrail activity enricher builder, if any.
func LookupCloudTrailActivityEnricherBuilder() (CloudTrailEnricherBuilder, bool) {
	registryMu.RLock()
	defer registryMu.RUnlock()
	if cloudTrailEnricherBuilder == nil {
		return nil, false
	}
	return cloudTrailEnricherBuilder, true
}

// ApplyCloudTrailLookupEnv resolves ESHU_AWS_CLOUDTRAIL_LOOKUP_ENABLED from
// getenv and writes the result to cfg.CloudTrailLookupEnabled. Unset or blank
// stays false (default OFF); non-boolean values fail closed naming the env var.
func ApplyCloudTrailLookupEnv(cfg *Config, getenv func(string) string) error {
	if cfg == nil {
		return fmt.Errorf("aws runtime config is required")
	}
	registryMu.RLock()
	parser := cloudTrailLookupEnvParser
	registryMu.RUnlock()
	if parser != nil {
		enabled, err := parser(getenv)
		if err != nil {
			return err
		}
		cfg.CloudTrailLookupEnabled = enabled
		return nil
	}
	if getenv == nil {
		cfg.CloudTrailLookupEnabled = false
		return nil
	}
	raw := strings.TrimSpace(getenv(envAWSCloudTrailLookupEnabled))
	if raw == "" {
		cfg.CloudTrailLookupEnabled = false
		return nil
	}
	parsed, err := strconv.ParseBool(raw)
	if err != nil {
		return fmt.Errorf("%s must be a boolean: %w", envAWSCloudTrailLookupEnabled, err)
	}
	cfg.CloudTrailLookupEnabled = parsed
	return nil
}
