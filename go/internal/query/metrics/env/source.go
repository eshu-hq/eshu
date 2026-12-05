// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package env

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/query/metrics"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

const (
	// CollectorInstancesVar names the env var carrying the JSON collector
	// inventory list.
	CollectorInstancesVar = "ESHU_COLLECTOR_INSTANCES_JSON"
	// PrometheusMimirCollectorInstanceIDVar names the env var pinning one
	// prometheus_mimir instance when multiple enabled instances are present.
	PrometheusMimirCollectorInstanceIDVar = "ESHU_PROMETHEUS_MIMIR_COLLECTOR_INSTANCE_ID"
)

type collectorConfiguration struct {
	Targets []targetConfiguration `json:"targets"`
}

type targetConfiguration struct {
	Provider    string `json:"provider"`
	BaseURL     string `json:"base_url"`
	PathPrefix  string `json:"path_prefix"`
	TokenEnv    string `json:"token_env"`
	TenantID    string `json:"tenant_id"`
	TenantIDEnv string `json:"tenant_id_env"`
	Enabled     bool   `json:"enabled"`
}

// NewSource resolves the Prometheus/Mimir time-series source from collector
// inventory environment variables. No enabled target yields a literal nil
// source and nil error so the metrics route fails closed with unavailable
// freshness.
func NewSource(getenv func(string) string) (metrics.TimeSeriesSource, error) {
	return NewSourceWithClient(getenv, nil)
}

// NewSourceWithClient resolves the Prometheus/Mimir time-series source from
// collector inventory environment variables and attaches client when non-nil.
func NewSourceWithClient(
	getenv func(string) string,
	client *http.Client,
) (metrics.TimeSeriesSource, error) {
	target, ok, err := ResolveConfig(getenv)
	if err != nil || !ok {
		return nil, err
	}
	target.Client = client
	source, err := metrics.NewPrometheusTimeSeriesSource(target)
	if err != nil {
		return nil, fmt.Errorf("create prometheus metrics time-series source: %w", err)
	}
	return source, nil
}

// ResolveConfig resolves the enabled Prometheus/Mimir target configuration from
// collector inventory environment variables. When no enabled collector instance
// or target is configured it returns ok=false and err=nil.
func ResolveConfig(
	getenv func(string) string,
) (metrics.PrometheusTimeSeriesConfig, bool, error) {
	if getenv == nil {
		getenv = func(string) string { return "" }
	}
	instances, err := workflow.ParseDesiredCollectorInstancesJSON(
		strings.TrimSpace(getenv(CollectorInstancesVar)),
	)
	if err != nil {
		return metrics.PrometheusTimeSeriesConfig{}, false, fmt.Errorf("parse %s: %w", CollectorInstancesVar, err)
	}
	instance, ok, err := selectCollectorInstance(instances, getenv(PrometheusMimirCollectorInstanceIDVar))
	if err != nil || !ok {
		return metrics.PrometheusTimeSeriesConfig{}, false, err
	}
	return selectTimeSeriesTarget(instance, getenv)
}

func selectCollectorInstance(
	instances []workflow.DesiredCollectorInstance,
	requestedInstanceID string,
) (workflow.DesiredCollectorInstance, bool, error) {
	requestedInstanceID = strings.TrimSpace(requestedInstanceID)
	var matches []workflow.DesiredCollectorInstance
	var requestedMatched bool
	for _, instance := range instances {
		if instance.CollectorKind != scope.CollectorPrometheusMimir {
			continue
		}
		if requestedInstanceID != "" && instance.InstanceID != requestedInstanceID {
			continue
		}
		requestedMatched = true
		if !instance.Enabled {
			continue
		}
		matches = append(matches, instance)
	}
	if requestedInstanceID != "" && !requestedMatched {
		return workflow.DesiredCollectorInstance{}, false, fmt.Errorf(
			"prometheus/mimir collector instance %q not found",
			requestedInstanceID,
		)
	}
	switch len(matches) {
	case 0:
		return workflow.DesiredCollectorInstance{}, false, nil
	case 1:
		return matches[0], true, nil
	default:
		return workflow.DesiredCollectorInstance{}, false, fmt.Errorf(
			"multiple prometheus/mimir collector instances configured; set %s",
			PrometheusMimirCollectorInstanceIDVar,
		)
	}
}

func selectTimeSeriesTarget(
	instance workflow.DesiredCollectorInstance,
	getenv func(string) string,
) (metrics.PrometheusTimeSeriesConfig, bool, error) {
	var config collectorConfiguration
	if err := json.Unmarshal([]byte(instance.Configuration), &config); err != nil {
		return metrics.PrometheusTimeSeriesConfig{}, false, fmt.Errorf(
			"decode prometheus/mimir collector configuration: %w",
			err,
		)
	}
	var matches []metrics.PrometheusTimeSeriesConfig
	for i, target := range config.Targets {
		if !target.Enabled {
			continue
		}
		mapped, err := mapTimeSeriesTarget(target, getenv)
		if err != nil {
			return metrics.PrometheusTimeSeriesConfig{}, false, fmt.Errorf("targets[%d]: %w", i, err)
		}
		matches = append(matches, mapped)
	}
	switch len(matches) {
	case 0:
		return metrics.PrometheusTimeSeriesConfig{}, false, nil
	case 1:
		return matches[0], true, nil
	default:
		return metrics.PrometheusTimeSeriesConfig{}, false, fmt.Errorf(
			"multiple enabled prometheus/mimir targets configured for %q",
			instance.InstanceID,
		)
	}
}

func mapTimeSeriesTarget(
	target targetConfiguration,
	getenv func(string) string,
) (metrics.PrometheusTimeSeriesConfig, error) {
	provider := strings.ToLower(strings.TrimSpace(target.Provider))
	if provider != "prometheus" && provider != "mimir" {
		return metrics.PrometheusTimeSeriesConfig{}, fmt.Errorf("provider must be prometheus or mimir")
	}
	token, err := envValue(target.TokenEnv, getenv, "token_env")
	if err != nil {
		return metrics.PrometheusTimeSeriesConfig{}, err
	}
	tenantID, err := envOverride(target.TenantID, target.TenantIDEnv, getenv, "tenant_id_env")
	if err != nil {
		return metrics.PrometheusTimeSeriesConfig{}, err
	}
	return metrics.PrometheusTimeSeriesConfig{
		BaseURL:    strings.TrimRight(strings.TrimSpace(target.BaseURL), "/"),
		PathPrefix: strings.TrimSpace(target.PathPrefix),
		Token:      token,
		TenantID:   tenantID,
	}, nil
}

func envValue(envName string, getenv func(string) string, field string) (string, error) {
	envName = strings.TrimSpace(envName)
	if envName == "" {
		return "", nil
	}
	value := strings.TrimSpace(getenv(envName))
	if value == "" {
		return "", fmt.Errorf("%s %s did not resolve a value", field, envName)
	}
	return value, nil
}

func envOverride(raw string, envName string, getenv func(string) string, field string) (string, error) {
	envName = strings.TrimSpace(envName)
	if envName == "" {
		return strings.TrimSpace(raw), nil
	}
	value := strings.TrimSpace(getenv(envName))
	if value == "" {
		return "", fmt.Errorf("%s %s did not resolve a value", field, envName)
	}
	return value, nil
}
