// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/workflow/webhook/intake"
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

// webhookIntakeConfig carries the ingester-hosted intake lane's runtime
// settings. It holds no provider secrets and no provider route paths: this
// lane serves core's authenticated intake API only and never faces
// providers directly.
type webhookIntakeConfig struct {
	// ListenAddr is the dedicated intake listen address
	// (ESHU_WEBHOOK_INTAKE_LISTEN). It is separate from the ingester
	// status surface so the satellite-facing /healthz and intake routes
	// never share the admin mux.
	ListenAddr string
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

// envWebhookIntakeListen names the dedicated intake listen address variable.
const envWebhookIntakeListen = "ESHU_WEBHOOK_INTAKE_LISTEN"

// envWebhookIntakeToken names the satellite Bearer variable.
// #nosec G101 -- this constant holds the environment variable name, not a credential value.
const envWebhookIntakeToken = "ESHU_WEBHOOK_INTAKE_TOKEN"

// webhookIntakeConfigFromEnv is the dark/fail-closed gate for the
// ingester-hosted intake lane: both ESHU_WEBHOOK_INTAKE_LISTEN and
// ESHU_WEBHOOK_INTAKE_TOKEN unset keeps the lane dark (nil config, nil
// error); exactly one set is a half-wired contract and fails startup
// before the ingester claims any work. A fully set contract still runs
// every loadWebhookIntakeConfig validation (body cap, claim-plane URL,
// AWS burst interval). Errors name variables, never values, and never
// the Bearer.
func webhookIntakeConfigFromEnv(getenv func(string) string) (*webhookIntakeConfig, error) {
	if getenv == nil {
		return nil, fmt.Errorf("webhook intake getenv is required")
	}
	listenAddr := strings.TrimSpace(getenv(envWebhookIntakeListen))
	tokenSet := strings.TrimSpace(getenv(envWebhookIntakeToken)) != ""
	switch {
	case listenAddr == "" && !tokenSet:
		return nil, nil
	case listenAddr == "":
		return nil, fmt.Errorf("webhook intake %s is required when %s is set", envWebhookIntakeListen, envWebhookIntakeToken)
	case !tokenSet:
		return nil, fmt.Errorf("webhook intake token is required when %s is set", envWebhookIntakeListen)
	}
	if err := validateWebhookIntakeListenAddr(listenAddr); err != nil {
		return nil, err
	}
	cfg, err := loadWebhookIntakeConfig(getenv)
	if err != nil {
		return nil, err
	}
	cfg.ListenAddr = listenAddr
	return &cfg, nil
}

// validateWebhookIntakeListenAddr admits a host:port endpoint with a
// numeric port in 1-65535. The host may be empty (all interfaces), a
// literal IP, or a name the process host resolves at bind time.
func validateWebhookIntakeListenAddr(addr string) error {
	_, port, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("webhook intake %s: invalid listen address: %w", envWebhookIntakeListen, err)
	}
	if !validPortNumber(port) || port == "" {
		return fmt.Errorf("webhook intake %s: invalid port %q", envWebhookIntakeListen, port)
	}
	return nil
}
