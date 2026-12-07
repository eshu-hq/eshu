// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package shared

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
)

// RuntimeValue is one source-positioned, parser-private version declaration.
type RuntimeValue struct {
	SourceKind   string
	Runtime      string
	Value        string
	Distribution string `json:",omitempty"`
	Line         int
}

// RuntimeEvidence is bounded parser output tied to the exact file revision.
// Only accepted version strings survive; callers must remove it before facts persist.
type RuntimeEvidence struct {
	Values     []RuntimeValue
	Rejected   int
	ByteSize   int
	TokenCount int
	State      string
	Digest     string
}

// RuntimeDigest binds a parser result to the raw bytes, including line endings.
func RuntimeDigest(source []byte) string {
	sum := sha256.Sum256(source)
	return hex.EncodeToString(sum[:])
}

// NewRuntimeEvidence starts an empty, digest-bound result.
func NewRuntimeEvidence(source []byte) RuntimeEvidence {
	state := "parsed_empty"
	if len(source) > 1<<20 {
		state = "over_cap"
	}
	return RuntimeEvidence{State: state, ByteSize: len(source), Digest: RuntimeDigest(source)}
}

// BindOriginal binds digest and size cap to the raw on-disk bytes when
// parsing ran on a line-ending-normalized or sanitized view.
func (e *RuntimeEvidence) BindOriginal(original []byte) {
	e.ByteSize = len(original)
	e.Digest = RuntimeDigest(original)
	if len(original) > 1<<20 {
		e.Values = nil
		e.State = "over_cap"
	}
}

// Add keeps a short, safe version source value under the token cap.
func (e *RuntimeEvidence) Add(kind, runtime, raw string, line int) {
	e.AddWithDistribution(kind, runtime, raw, "", line)
}

// AddWithDistribution keeps a short, safe version source value and optional
// runtime distribution token (for example "corretto", "openjdk", "temurin")
// under the token cap.
func (e *RuntimeEvidence) AddWithDistribution(kind, runtime, raw, distribution string, line int) {
	e.TokenCount++
	if e.State == "over_cap" || e.State == "over_tokens" || e.State == "unavailable" {
		return
	}
	if e.TokenCount > RuntimeVersionTokenCap {
		e.Values = nil
		e.State = "over_tokens"
		return
	}
	value := strings.TrimSpace(raw)
	if line < 1 || !SafeVersionSpec(value) {
		e.Rejected++
		return
	}
	dist := strings.TrimSpace(distribution)
	if dist != "" && !safeDistributionToken(dist) {
		dist = ""
	}
	e.Values = append(e.Values, RuntimeValue{
		SourceKind:   kind,
		Runtime:      runtime,
		Value:        strings.Clone(value),
		Distribution: strings.Clone(dist),
		Line:         line,
	})
	e.State = "parsed_values"
}

func safeDistributionToken(raw string) bool {
	if len(raw) == 0 || len(raw) > 32 {
		return false
	}
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '-', c == '_':
		default:
			return false
		}
	}
	return true
}
