// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package wake

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	// MaxChannelBytes is strictly below PostgreSQL's 63-byte NAMEDATALEN - 1
	// identifier limit so channel names are never silently truncated.
	MaxChannelBytes = 62

	// StageProjector and StageReducer are the closed stage labels emitted on
	// push-wake OTel counters.
	StageProjector = "projector"
	StageReducer   = "reducer"

	// ChannelProjector wakes projector workers on projector work enqueue/reopen.
	ChannelProjector = "eshu_work_wake_projector"
	// ChannelReducerAll wakes unfiltered (all-domains) reducer workers.
	ChannelReducerAll = "eshu_work_wake_reducer_all"
	// ChannelReducerAny wakes domain-filtered reducer workers when a reopen or
	// waiting-wake does not carry an explicit domain list.
	ChannelReducerAny = "eshu_work_wake_reducer_any"

	reducerLanePrefix = "eshu_work_wake_r_"

	// DefaultFallbackPollInterval is the default idle safety-net poll interval
	// when LISTEN/NOTIFY push-wake is enabled (bounded within 2s–5s).
	DefaultFallbackPollInterval = 3 * time.Second
	// MinFallbackPollInterval is the lower bound of the configurable fallback poll.
	MinFallbackPollInterval = 2 * time.Second
	// MaxFallbackPollInterval is the upper bound of the configurable fallback poll.
	MaxFallbackPollInterval = 5 * time.Second

	// FallbackPollIntervalEnv configures the 2s–5s fallback poll interval.
	FallbackPollIntervalEnv = "ESHU_WORK_WAKE_FALLBACK_POLL_INTERVAL"
	// EnabledEnv optionally disables LISTEN/NOTIFY push-wake when set to false.
	EnabledEnv = "ESHU_WORK_WAKE_ENABLED"
)

// ReducerLaneChannel returns the bounded (<63-byte) PostgreSQL NOTIFY channel
// for one reducer domain. Domains whose sanitized name would exceed
// MaxChannelBytes are deterministically suffixed with a 12-hex SHA-256 digest
// so two long domains never collide on PostgreSQL's 63-byte truncation boundary.
func ReducerLaneChannel(domain string) string {
	trimmed := strings.ToLower(strings.TrimSpace(domain))
	if trimmed == "" {
		return ChannelReducerAll
	}
	var b strings.Builder
	b.Grow(len(trimmed))
	for i := 0; i < len(trimmed); i++ {
		c := trimmed[i]
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_' {
			b.WriteByte(c)
		} else {
			b.WriteByte('_')
		}
	}
	sanitized := strings.Trim(b.String(), "_")
	if sanitized == "" {
		return ChannelReducerAll
	}
	candidate := reducerLanePrefix + sanitized
	if len(candidate) <= MaxChannelBytes {
		return candidate
	}
	sum := sha256.Sum256([]byte(trimmed))
	hashSuffix := "_" + hex.EncodeToString(sum[:6]) // 13 bytes
	keep := MaxChannelBytes - len(reducerLanePrefix) - len(hashSuffix)
	return reducerLanePrefix + sanitized[:keep] + hashSuffix
}

// ReducerListenChannels returns the sorted, deduplicated LISTEN channel set for
// a reducer process. An unfiltered process (len(claimDomains) == 0) subscribes
// to ChannelReducerAll; a domain-filtered lane subscribes to each domain's lane
// channel plus ChannelReducerAny for domain-agnostic reopens and wait-wakes.
func ReducerListenChannels(claimDomains []string) []string {
	if len(claimDomains) == 0 {
		return []string{ChannelReducerAll}
	}
	seen := make(map[string]struct{}, len(claimDomains)+1)
	out := make([]string, 0, len(claimDomains)+1)
	add := func(ch string) {
		if _, ok := seen[ch]; ok {
			return
		}
		seen[ch] = struct{}{}
		out = append(out, ch)
	}
	for _, domain := range claimDomains {
		if strings.TrimSpace(domain) == "" {
			continue
		}
		add(ReducerLaneChannel(domain))
	}
	if len(out) == 0 {
		return []string{ChannelReducerAll}
	}
	add(ChannelReducerAny)
	sort.Strings(out)
	return out
}

// ReducerNotifyChannels returns the sorted, deduplicated NOTIFY channel set for
// a reducer mutation. ChannelReducerAll is always notified so unfiltered
// workers wake. When specific domains are given, each domain's lane channel is
// notified; when no domain is known, ChannelReducerAny is notified so
// domain-filtered lanes also wake.
func ReducerNotifyChannels(domains ...string) []string {
	seen := map[string]struct{}{
		ChannelReducerAll: {},
	}
	out := []string{ChannelReducerAll}
	specific := 0
	for _, domain := range domains {
		if strings.TrimSpace(domain) == "" {
			continue
		}
		ch := ReducerLaneChannel(domain)
		if _, ok := seen[ch]; !ok {
			seen[ch] = struct{}{}
			out = append(out, ch)
		}
		specific++
	}
	if specific == 0 {
		if _, ok := seen[ChannelReducerAny]; !ok {
			out = append(out, ChannelReducerAny)
		}
	}
	sort.Strings(out)
	return out
}

// ValidateChannel ensures ch is a valid, safe, strictly <63-byte PostgreSQL
// identifier suitable for LISTEN/NOTIFY.
func ValidateChannel(ch string) error {
	if len(ch) == 0 {
		return fmt.Errorf("work wake channel must not be empty")
	}
	if len(ch) > MaxChannelBytes {
		return fmt.Errorf("work wake channel %q exceeds %d bytes (got %d)", ch, MaxChannelBytes, len(ch))
	}
	for i := 0; i < len(ch); i++ {
		c := ch[i]
		valid := (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_'
		if i == 0 {
			valid = (c >= 'a' && c <= 'z') || c == '_'
		}
		if !valid {
			return fmt.Errorf("work wake channel %q contains invalid identifier byte %q at %d", ch, c, i)
		}
	}
	return nil
}

// LoadFallbackPollInterval reads ESHU_WORK_WAKE_FALLBACK_POLL_INTERVAL from
// getenv, defaulting to DefaultFallbackPollInterval (3s) and enforcing the
// [2s, 5s] liveness bound.
func LoadFallbackPollInterval(getenv func(string) string) (time.Duration, error) {
	if getenv == nil {
		return DefaultFallbackPollInterval, nil
	}
	raw := strings.TrimSpace(getenv(FallbackPollIntervalEnv))
	if raw == "" {
		return DefaultFallbackPollInterval, nil
	}
	d, err := time.ParseDuration(raw)
	if err != nil {
		return 0, fmt.Errorf("parse %s=%q: %w", FallbackPollIntervalEnv, raw, err)
	}
	if d < MinFallbackPollInterval || d > MaxFallbackPollInterval {
		return 0, fmt.Errorf("%s=%s must be between %s and %s",
			FallbackPollIntervalEnv, d, MinFallbackPollInterval, MaxFallbackPollInterval)
	}
	return d, nil
}

// Enabled reports whether ESHU_WORK_WAKE_ENABLED permits push-wake (default true).
func Enabled(getenv func(string) string) (bool, error) {
	if getenv == nil {
		return true, nil
	}
	raw := strings.TrimSpace(getenv(EnabledEnv))
	if raw == "" {
		return true, nil
	}
	v, err := strconv.ParseBool(raw)
	if err != nil {
		return false, fmt.Errorf("parse %s=%q: %w", EnabledEnv, raw, err)
	}
	return v, nil
}
