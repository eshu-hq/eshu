// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/webhook/intake"
)

// defaultMaxWebhookIntakeBodyBytes caps one intake request body at 1 MiB,
// matching the provider-facing webhook listener cap and the intake wire cap.
const defaultMaxWebhookIntakeBodyBytes = int64(1 << 20)

// envClaimPlaneURL names the canonical workflow.v1 claim-plane base URL
// variable shared with hosted collectors (#8875, #13293).
const envClaimPlaneURL = "ESHU_WORKFLOW_CLAIM_PLANE_URL"

// envAWSFreshnessMinInterval sets the burst bound for AWS freshness triggers
// routed to a component activation (#12470, #13293).
const envAWSFreshnessMinInterval = "ESHU_WORKFLOW_COORDINATOR_AWS_FRESHNESS_MIN_INTERVAL"

// webhookIntakeConfig carries the dedicated intake host's runtime settings.
// It holds no provider secrets and no provider route paths: this host serves
// core's authenticated intake API only and never faces providers directly.
type webhookIntakeConfig struct {
	// IntakeToken is the Bearer the satellite presents. Required: an
	// intake API without authentication must never serve. It arrives from
	// the process environment (populated from a secret object in
	// deployment) and is never logged.
	IntakeToken string
	// MaxRequestBodyBytes bounds one intake request body.
	MaxRequestBodyBytes int64
	// ClaimPlaneURL is the normalized http/https base URL (scheme and host,
	// no path) of eshu-workflow's workflow.v1 claim plane. When set, AWS,
	// GCP, incident (PagerDuty/Jira), and GitHub Actions webhooks submit
	// runs directly over workflow.v1 instead of writing legacy Postgres
	// trigger tables. When unset, repository intake still serves via
	// Postgres and the four workflow-backed routes fail closed with 503.
	ClaimPlaneURL string
	// AWSComponentMinInterval bounds burst re-triggering of AWS component
	// activation scans (default 1h, configurable within 1m..24h).
	AWSComponentMinInterval time.Duration
}

func loadWebhookIntakeConfig(getenv func(string) string) (webhookIntakeConfig, error) {
	if getenv == nil {
		return webhookIntakeConfig{}, fmt.Errorf("webhook intake getenv is required")
	}
	maxBody, err := intakeBodyBytesFromEnv(getenv)
	if err != nil {
		return webhookIntakeConfig{}, err
	}
	claimPlaneURL, err := claimPlaneURLFromEnv(getenv)
	if err != nil {
		return webhookIntakeConfig{}, err
	}
	awsComponentMinInterval, err := awsFreshnessMinIntervalFromEnv(getenv)
	if err != nil {
		return webhookIntakeConfig{}, err
	}
	cfg := webhookIntakeConfig{
		IntakeToken:             strings.TrimSpace(getenv("ESHU_WEBHOOK_INTAKE_TOKEN")),
		MaxRequestBodyBytes:     maxBody,
		ClaimPlaneURL:           claimPlaneURL,
		AWSComponentMinInterval: awsComponentMinInterval,
	}
	if cfg.IntakeToken == "" {
		return webhookIntakeConfig{}, fmt.Errorf("webhook intake token is required")
	}
	return cfg, nil
}

func awsFreshnessMinIntervalFromEnv(getenv func(string) string) (time.Duration, error) {
	raw := strings.TrimSpace(getenv(envAWSFreshnessMinInterval))
	if raw == "" {
		return intake.DefaultAWSComponentMinInterval, nil
	}
	interval, err := time.ParseDuration(raw)
	if err != nil {
		return 0, fmt.Errorf("%s must be a valid Go duration", envAWSFreshnessMinInterval)
	}
	if interval < intake.MinAWSComponentMinInterval || interval > intake.MaxAWSComponentMinInterval {
		return 0, fmt.Errorf(
			"%s must be between %s and %s",
			envAWSFreshnessMinInterval, intake.MinAWSComponentMinInterval, intake.MaxAWSComponentMinInterval,
		)
	}
	return interval, nil
}

// intakeBodyBytesFromEnv resolves the intake body cap. Unset means the
// default; an explicitly set but non-positive or non-numeric value is a
// configuration error, never a silent fallback: a wrong cap changes the
// provider-visible 413 boundary. The error carries no values, only the
// constraint — never the Bearer.
func intakeBodyBytesFromEnv(getenv func(string) string) (int64, error) {
	raw := strings.TrimSpace(getenv("ESHU_WEBHOOK_MAX_BODY_BYTES"))
	if raw == "" {
		return defaultMaxWebhookIntakeBodyBytes, nil
	}
	value, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || value <= 0 {
		return 0, fmt.Errorf("webhook intake max body bytes must be positive")
	}
	return value, nil
}

// claimPlaneURLFromEnv validates ESHU_WORKFLOW_CLAIM_PLANE_URL using the same
// fail-closed boundary rules as hosted collectors: http or https scheme,
// printable-ASCII host, optional port in 1-65535, and no user info, query,
// fragment, or path. Errors name the variable and never echo the raw value.
func claimPlaneURLFromEnv(getenv func(string) string) (string, error) {
	raw := strings.TrimSpace(getenv(envClaimPlaneURL))
	if raw == "" {
		return "", nil
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("%s is not a valid URL", envClaimPlaneURL)
	}
	switch {
	case parsed.Scheme != "http" && parsed.Scheme != "https":
		return "", fmt.Errorf("%s must use the http or https scheme", envClaimPlaneURL)
	case parsed.User != nil:
		return "", fmt.Errorf("%s must not carry credentials (user info); the claim plane takes none", envClaimPlaneURL)
	case parsed.Host == "" || parsed.Hostname() == "":
		return "", fmt.Errorf("%s must name a host", envClaimPlaneURL)
	case !printableASCIIHost(parsed.Hostname()):
		return "", fmt.Errorf("%s host must be printable ASCII with no whitespace (use the punycode form)", envClaimPlaneURL)
	case !validPortNumber(parsed.Port()):
		return "", fmt.Errorf("%s port must be a number from 1 to 65535", envClaimPlaneURL)
	case parsed.RawQuery != "" || parsed.ForceQuery:
		return "", fmt.Errorf("%s must not carry a query string", envClaimPlaneURL)
	case parsed.Fragment != "" || strings.Contains(raw, "#"):
		return "", fmt.Errorf("%s must not carry a fragment", envClaimPlaneURL)
	case parsed.Path != "" && parsed.Path != "/":
		return "", fmt.Errorf("%s must be a base URL with no path", envClaimPlaneURL)
	}
	return (&url.URL{Scheme: parsed.Scheme, Host: parsed.Host}).String(), nil
}

func printableASCIIHost(host string) bool {
	for i := 0; i < len(host); i++ {
		if host[i] <= ' ' || host[i] > '~' {
			return false
		}
	}
	return true
}

func validPortNumber(port string) bool {
	if port == "" {
		return true
	}
	n, err := strconv.Atoi(port)
	return err == nil && n >= 1 && n <= 65535
}
