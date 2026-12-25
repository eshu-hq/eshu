// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/coordinator/schedule"
)

const (
	envClaimPlaneURL      = "ESHU_WORKFLOW_CLAIM_PLANE_URL"
	envReconcileInterval  = "ESHU_WORKFLOW_COORDINATOR_RECONCILE_INTERVAL"
	defaultClaimPlaneHTTP = 10 * time.Second
)

type plannerConfig struct {
	ClaimPlaneURL     string
	ReconcileInterval time.Duration
}

func loadPlannerConfig(getenv func(string) string) (plannerConfig, error) {
	if getenv == nil {
		return plannerConfig{}, fmt.Errorf("derived planner getenv is required")
	}
	rawURL := strings.TrimSpace(getenv(envClaimPlaneURL))
	if rawURL == "" {
		return plannerConfig{}, fmt.Errorf("%s is required", envClaimPlaneURL)
	}
	parsedURL, err := parseClaimPlaneURL(rawURL)
	if err != nil {
		return plannerConfig{}, err
	}
	interval, err := parseReconcileInterval(getenv)
	if err != nil {
		return plannerConfig{}, err
	}
	return plannerConfig{
		ClaimPlaneURL:     parsedURL.String(),
		ReconcileInterval: interval,
	}, nil
}

func parseReconcileInterval(getenv func(string) string) (time.Duration, error) {
	raw := strings.TrimSpace(getenv(envReconcileInterval))
	if raw == "" {
		return schedule.DefaultReconcileInterval, nil
	}
	d, err := time.ParseDuration(raw)
	if err != nil {
		return 0, fmt.Errorf("%s must be a Go duration: %w", envReconcileInterval, err)
	}
	if d <= 0 {
		return 0, fmt.Errorf("%s must be positive", envReconcileInterval)
	}
	return d, nil
}

// parseClaimPlaneURL validates the claim-plane base URL without echoing the
// raw value in error messages (it could contain pasted credentials).
func parseClaimPlaneURL(raw string) (*url.URL, error) {
	parsed, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("%s is not a valid URL", envClaimPlaneURL)
	}
	switch {
	case parsed.Scheme != "http" && parsed.Scheme != "https":
		return nil, fmt.Errorf("%s must use the http or https scheme", envClaimPlaneURL)
	case parsed.User != nil:
		return nil, fmt.Errorf("%s must not carry credentials (user info)", envClaimPlaneURL)
	case parsed.Host == "" || parsed.Hostname() == "":
		return nil, fmt.Errorf("%s must name a host", envClaimPlaneURL)
	case !printableASCII(parsed.Hostname()):
		return nil, fmt.Errorf("%s host must be printable ASCII with no whitespace", envClaimPlaneURL)
	case !validPort(parsed.Port()):
		return nil, fmt.Errorf("%s port must be a number from 1 to 65535", envClaimPlaneURL)
	case parsed.RawQuery != "" || parsed.ForceQuery:
		return nil, fmt.Errorf("%s must not carry a query string", envClaimPlaneURL)
	case parsed.Fragment != "" || strings.Contains(raw, "#"):
		return nil, fmt.Errorf("%s must not carry a fragment", envClaimPlaneURL)
	case parsed.Path != "" && parsed.Path != "/":
		return nil, fmt.Errorf("%s must be a base URL with no path", envClaimPlaneURL)
	}
	return &url.URL{Scheme: parsed.Scheme, Host: parsed.Host}, nil
}

func printableASCII(host string) bool {
	for i := 0; i < len(host); i++ {
		if host[i] <= ' ' || host[i] > '~' {
			return false
		}
	}
	return true
}

func validPort(port string) bool {
	if port == "" {
		return true
	}
	n, err := strconv.Atoi(port)
	return err == nil && n >= 1 && n <= 65535
}
