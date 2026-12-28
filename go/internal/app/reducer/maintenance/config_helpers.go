// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package maintenance

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/reducer"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/maintenance/liveness"
	"github.com/eshu-hq/eshu/go/internal/reducer/maintenance/poison"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
)

const (
	// ReducerWorkersEnv configures the reducer worker goroutine count.
	ReducerWorkersEnv = "ESHU_REDUCER_WORKERS"
	// ReducerClaimDomainEnv is the legacy single-domain claim filter env var.
	ReducerClaimDomainEnv = "ESHU_REDUCER_CLAIM_DOMAIN"
	// ReducerClaimDomainsEnv is the plural claim-domain filter env var.
	ReducerClaimDomainsEnv = "ESHU_REDUCER_CLAIM_DOMAINS"
	// QueryProfileEnv selects the runtime query profile.
	QueryProfileEnv = "ESHU_QUERY_PROFILE"

	generationLivenessEnabledEnv            = "ESHU_GENERATION_LIVENESS_ENABLED"
	generationLivenessPollIntervalEnv       = "ESHU_GENERATION_LIVENESS_POLL_INTERVAL"
	generationLivenessActivationDeadlineEnv = "ESHU_GENERATION_LIVENESS_ACTIVATION_DEADLINE"
	generationLivenessMaxRecoverAttemptsEnv = "ESHU_GENERATION_LIVENESS_MAX_RECOVER_ATTEMPTS"
	generationLivenessBatchLimitEnv         = "ESHU_GENERATION_LIVENESS_BATCH_LIMIT"
	generationLivenessProgressWindowEnv     = "ESHU_GENERATION_LIVENESS_PROGRESS_WINDOW"

	poisonLivenessAutoRetryEnabledEnv   = "ESHU_POISON_LIVENESS_AUTO_RETRY_ENABLED"
	poisonLivenessPollIntervalEnv       = "ESHU_POISON_LIVENESS_POLL_INTERVAL"
	poisonLivenessMaxRecoverAttemptsEnv = "ESHU_POISON_LIVENESS_MAX_RECOVER_ATTEMPTS"
	poisonLivenessBatchLimitEnv         = "ESHU_POISON_LIVENESS_BATCH_LIMIT"

	defaultGenerationLivenessPollInterval       = 5 * time.Minute
	defaultGenerationLivenessActivationDeadline = 30 * time.Minute
	defaultGenerationLivenessMaxRecoverAttempts = 5
	defaultGenerationLivenessBatchLimit         = 200
	defaultGenerationLivenessProgressWindow     = 10 * time.Minute

	defaultPoisonLivenessPollInterval       = 5 * time.Minute
	defaultPoisonLivenessMaxRecoverAttempts = 1
	defaultPoisonLivenessBatchLimit         = 200

	supplyChainImpactWinnersShardsEnv = "ESHU_SUPPLY_CHAIN_IMPACT_WINNERS_SHARDS"
)

var projectionLeaseOwnerBootNonce = NewProjectionLeaseOwnerBootNonce()

// GenerationLivenessConfig configures the generation liveness sweep runner.
type GenerationLivenessConfig struct {
	Enabled bool
	Runner  liveness.Config
	// ProgressWindowClampedFrom is the configured progress window when it was
	// below the poll interval and was raised to it; zero when no clamp applied.
	ProgressWindowClampedFrom time.Duration
}

// PoisonLivenessConfig configures the #4740 dead-letter/poison bounded
// recovery arm.
type PoisonLivenessConfig struct {
	Runner poison.Config
}

// LoadPoisonLivenessConfig loads the poison liveness runner configuration.
func LoadPoisonLivenessConfig(getenv func(string) string) PoisonLivenessConfig {
	if getenv == nil {
		getenv = func(string) string { return "" }
	}
	return PoisonLivenessConfig{
		Runner: poison.Config{
			AutoRetryEnabled: LoadBoolOrDefault(getenv, poisonLivenessAutoRetryEnabledEnv, false),
			PollInterval:     LoadDurationOrDefault(getenv, poisonLivenessPollIntervalEnv, defaultPoisonLivenessPollInterval),
			Policy: poison.Policy{
				MaxRecoverAttempts: LoadPositiveIntOrDefault(getenv, poisonLivenessMaxRecoverAttemptsEnv, defaultPoisonLivenessMaxRecoverAttempts),
				BatchLimit:         LoadPositiveIntOrDefault(getenv, poisonLivenessBatchLimitEnv, defaultPoisonLivenessBatchLimit),
			},
		},
	}
}

// LoadClaimDomain parses a single reducer claim domain from the environment.
func LoadClaimDomain(getenv func(string) string) (reducercontract.Domain, error) {
	domains, err := LoadClaimDomains(getenv)
	if err != nil {
		return "", err
	}
	if len(domains) == 0 {
		return "", nil
	}
	if len(domains) > 1 {
		return "", fmt.Errorf("%s supports exactly one reducer domain; set %s for multiple domains and wire the plural claim-domain configuration", ReducerClaimDomainEnv, ReducerClaimDomainsEnv)
	}
	return domains[0], nil
}

// LoadClaimDomains parses reducer claim domains from ESHU_REDUCER_CLAIM_DOMAINS
// or legacy ESHU_REDUCER_CLAIM_DOMAIN.
func LoadClaimDomains(getenv func(string) string) ([]reducercontract.Domain, error) {
	if getenv == nil {
		getenv = func(string) string { return "" }
	}
	legacyRaw := strings.TrimSpace(getenv(ReducerClaimDomainEnv))
	raw := strings.TrimSpace(getenv(ReducerClaimDomainsEnv))
	sourceEnv := ReducerClaimDomainsEnv
	if legacyRaw != "" && raw != "" {
		return nil, fmt.Errorf("%s and %s cannot both be set", ReducerClaimDomainEnv, ReducerClaimDomainsEnv)
	}
	if raw == "" {
		raw = legacyRaw
		sourceEnv = ReducerClaimDomainEnv
	}
	if raw == "" {
		return nil, nil
	}

	parts := strings.Split(raw, ",")
	domains := make([]reducercontract.Domain, 0, len(parts))
	seen := make(map[reducercontract.Domain]struct{}, len(parts))
	for _, part := range parts {
		value := strings.TrimSpace(part)
		if value == "" {
			return nil, fmt.Errorf("%s contains an empty reducer domain", sourceEnv)
		}
		domain, err := reducer.ParseDomain(value)
		if err != nil {
			return nil, fmt.Errorf("%s contains invalid reducer domain %q: %w", sourceEnv, value, err)
		}
		if _, ok := seen[domain]; ok {
			continue
		}
		seen[domain] = struct{}{}
		domains = append(domains, domain)
	}
	return domains, nil
}

// LoadProcessUniqueProjectionLeaseOwner treats the operator value as a label
// prefix and appends host, PID, and a process boot nonce so a restarted
// replica cannot renew or release a prior process's active lease.
func LoadProcessUniqueProjectionLeaseOwner(getenv func(string) string, envName, defaultPrefix string) string {
	if getenv == nil {
		getenv = func(string) string { return "" }
	}
	prefix := LoadStringOrDefault(getenv, envName, defaultPrefix)
	hostname, err := os.Hostname()
	if err != nil || strings.TrimSpace(hostname) == "" {
		hostname = "unknown-host"
	}
	return fmt.Sprintf("%s:%s:%d:%s", prefix, hostname, os.Getpid(), projectionLeaseOwnerBootNonce)
}

// NewProjectionLeaseOwnerBootNonce generates a random per-process boot nonce.
func NewProjectionLeaseOwnerBootNonce() string {
	bytes := make([]byte, 16)
	if _, err := rand.Read(bytes); err == nil {
		return hex.EncodeToString(bytes)
	}
	return fmt.Sprintf("%016x", time.Now().UnixNano())
}

// LoadSupplyChainImpactWinnersShards parses ESHU_SUPPLY_CHAIN_IMPACT_WINNERS_SHARDS
// ("1" default, or "16" for 16 independent hash-sharded workers, #11940).
func LoadSupplyChainImpactWinnersShards(getenv func(string) string) (int, error) {
	if getenv == nil {
		return 1, nil
	}
	switch raw := strings.TrimSpace(getenv(supplyChainImpactWinnersShardsEnv)); raw {
	case "", "1":
		return 1, nil
	case "16":
		return postgres.SupplyChainImpactWinnersShardCount, nil
	default:
		return 0, fmt.Errorf("%s=%q: want 1 or %d", supplyChainImpactWinnersShardsEnv, raw, postgres.SupplyChainImpactWinnersShardCount)
	}
}

func defaultSupplyChainImpactWinnersLeaseOwner() string {
	hostname, err := os.Hostname()
	if err != nil || strings.TrimSpace(hostname) == "" {
		hostname = "unknown-host"
	}
	return fmt.Sprintf("supply-chain-impact-winners-maintainer:%s:%d", hostname, os.Getpid())
}

func defaultAdvisoryCatalogRollupLeaseOwner() string {
	hostname, err := os.Hostname()
	if err != nil || strings.TrimSpace(hostname) == "" {
		hostname = "unknown-host"
	}
	return fmt.Sprintf("advisory-catalog-rollup-maintainer:%s:%d", hostname, os.Getpid())
}

// LoadStringOrDefault reads key from getenv or returns defaultValue when blank.
func LoadStringOrDefault(getenv func(string) string, key string, defaultValue string) string {
	raw := strings.TrimSpace(getenv(key))
	if raw == "" {
		return defaultValue
	}
	return raw
}

// LoadDurationOrDefault reads a positive Go duration from getenv or returns defaultValue.
func LoadDurationOrDefault(getenv func(string) string, key string, defaultValue time.Duration) time.Duration {
	raw := strings.TrimSpace(getenv(key))
	if raw == "" {
		return defaultValue
	}
	value, err := time.ParseDuration(raw)
	if err != nil || value <= 0 {
		return defaultValue
	}
	return value
}

// LoadPositiveIntOrDefault reads a positive int from getenv or returns defaultValue.
func LoadPositiveIntOrDefault(getenv func(string) string, key string, defaultValue int) int {
	raw := strings.TrimSpace(getenv(key))
	if raw == "" {
		return defaultValue
	}
	value, err := strconv.Atoi(raw)
	if err != nil || value <= 0 {
		return defaultValue
	}
	return value
}

// LoadPositiveInt64OrDefault reads a positive int64 from getenv or returns defaultValue.
func LoadPositiveInt64OrDefault(getenv func(string) string, key string, defaultValue int64) int64 {
	raw := strings.TrimSpace(getenv(key))
	if raw == "" {
		return defaultValue
	}
	value, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || value <= 0 {
		return defaultValue
	}
	return value
}

// LoadBoolOrDefault reads a boolean flag from getenv or returns defaultValue.
func LoadBoolOrDefault(getenv func(string) string, key string, defaultValue bool) bool {
	raw := strings.TrimSpace(strings.ToLower(getenv(key)))
	switch raw {
	case "":
		return defaultValue
	case "1", "true", "t", "yes", "y", "on":
		return true
	case "0", "false", "f", "no", "n", "off":
		return false
	default:
		return defaultValue
	}
}
