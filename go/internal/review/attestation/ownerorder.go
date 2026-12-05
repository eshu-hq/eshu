// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package attestation

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// Owner push-order token contract v1 (see the eshu-agent-kit page
// docs/eshu/owner-order-tokens.md). The kit mints kind=prompt tokens from a
// prompt hook that only the owner's typed prompts reach; this package mints
// kind=terminal tokens and spends both kinds. Change the format on both sides
// together.
const (
	// OwnerOrderSchema is the only token schema this package reads and writes.
	OwnerOrderSchema = "eshu.owner-order.v1"
	// OwnerOrderTTL is how long a token lives after it is minted.
	OwnerOrderTTL = 60 * time.Minute
	// OwnerOrderPhrase is what the owner types to order one push.
	OwnerOrderPhrase = "push it"

	tokenKindPrompt   = "prompt"
	tokenKindTerminal = "terminal"
	orderTimeFormat   = "2006-01-02T15:04:05Z"
	maxTokenBytes     = 64 * 1024
)

// OwnerOrderToken is one token file. The field order is the key order on disk,
// which matches the kit's writer.
type OwnerOrderToken struct {
	Schema         string `json:"schema"`
	ID             string `json:"id"`
	Kind           string `json:"kind"`
	OrderLine      string `json:"order_line"`
	MintedAt       string `json:"minted_at"`
	ExpiresAt      string `json:"expires_at"`
	SessionID      string `json:"session_id"`
	PromptSHA256   string `json:"prompt_sha256"`
	HarnessPID     int    `json:"harness_pid"`
	HarnessStart   string `json:"harness_start"`
	HarnessComm    string `json:"harness_comm"`
	Branch         string `json:"branch"`
	WorktreeSHA256 string `json:"worktree_sha256"`
	Note           string `json:"note"`
}

var tokenIDPattern = regexp.MustCompile(`^[0-9a-f]{32}$`)

// OwnerOrderDir returns <git-common-dir>/eshu-review/owner-orders. It is the
// common dir, not a worktree's own git dir, so every worktree shares one pool.
func OwnerOrderDir(repoRoot string) (string, error) {
	common, err := gitRepo{root: repoRoot}.text("rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return "", err
	}
	return filepath.Join(common, "eshu-review", "owner-orders"), nil
}

// orderWrappers mark a prompt that came from a harness or a teammate, never
// from the owner's keyboard. A prompt holding one mints nothing.
var orderWrappers = []string{"<teammate-message", "<cross-session-message", "<task-notification", "<system-reminder"}

// orderNegations void a line that begins with the order phrase.
var orderNegations = []string{"don't", "don’t", "dont", "do not", "not yet", "wait", "?"}

// OrderLine applies the push-order grammar to a prompt and returns the first
// matching line. The kit's mint hook applies the same grammar; eshu keeps it so
// the two can be tested against each other and so the consumer can re-check a
// token's order line.
func OrderLine(prompt string) (string, bool) {
	lower := strings.ToLower(prompt)
	for _, wrapper := range orderWrappers {
		if strings.Contains(lower, wrapper) {
			return "", false
		}
	}
	for _, line := range strings.Split(prompt, "\n") {
		line = strings.TrimRight(line, "\r")
		if orderLineValid(line) {
			return line, true
		}
	}
	return "", false
}

// orderLineValid reports whether one line is an owner push order.
func orderLineValid(line string) bool {
	trimmed := strings.TrimLeft(line, " \t\v\f")
	lower := strings.ToLower(trimmed)
	if !strings.HasPrefix(lower, OwnerOrderPhrase) {
		return false
	}
	if rest := lower[len(OwnerOrderPhrase):]; rest != "" {
		next := rest[0]
		if next == '_' || next >= '0' && next <= '9' || next >= 'a' && next <= 'z' {
			return false
		}
	}
	for _, negation := range orderNegations {
		if strings.Contains(lower, negation) {
			return false
		}
	}
	return true
}

// validate checks a token read from disk. name is the file's base name.
func (t OwnerOrderToken) validate(name string, now time.Time) error {
	if t.Schema != OwnerOrderSchema {
		return fmt.Errorf("schema %q, want %q", t.Schema, OwnerOrderSchema)
	}
	if !tokenIDPattern.MatchString(t.ID) || name != t.ID+".json" {
		return fmt.Errorf("id %q does not match the file name %s", t.ID, name)
	}
	minted, err := time.Parse(orderTimeFormat, t.MintedAt)
	if err != nil {
		return fmt.Errorf("minted_at: %w", err)
	}
	expires, err := time.Parse(orderTimeFormat, t.ExpiresAt)
	if err != nil {
		return fmt.Errorf("expires_at: %w", err)
	}
	if expires.After(minted.Add(OwnerOrderTTL)) {
		return fmt.Errorf("expires_at is more than %s after minted_at", OwnerOrderTTL)
	}
	if !now.Before(expires) {
		return fmt.Errorf("expired at %s", t.ExpiresAt)
	}
	switch t.Kind {
	case tokenKindPrompt:
		if t.HarnessPID <= 1 || t.HarnessStart == "" {
			return fmt.Errorf("a prompt token needs the harness pid and start time")
		}
		if !orderLineValid(t.OrderLine) {
			return fmt.Errorf("order line %q is not a push order", t.OrderLine)
		}
	case tokenKindTerminal:
		if t.Branch == "" || t.WorktreeSHA256 == "" {
			return fmt.Errorf("a terminal token needs a branch and a worktree")
		}
	default:
		return fmt.Errorf("kind %q is neither prompt nor terminal", t.Kind)
	}
	return nil
}
