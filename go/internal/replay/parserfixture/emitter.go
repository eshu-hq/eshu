// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package parserfixture

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/collector"
	"github.com/eshu-hq/eshu/go/internal/collector/gitsatellite"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/replay"
	"github.com/eshu-hq/eshu/go/internal/scope"
)

// Compile-time proof that the emitter satisfies the shared replay.Source
// contract so it drains through the same drain helper as the replay Source and
// can be handed to Record.
var _ replay.Source = (*Emitter)(nil)

// Parser-fact scope identity constants. Parser file facts are produced by the
// pinned eshu-collector-git-satellite binary, so the recorded scope mirrors the
// Git collector family.
const (
	// parserFactSourceSystem is the provenance source system for parser file
	// facts emitted by the Git satellite.
	parserFactSourceSystem = "git"
	// parserFactCollectorKind is the collector family label for parser file facts.
	parserFactCollectorKind = "git"
	// parserFactScopeKind classifies the recorded scope.
	parserFactScopeKind = "repository"
	// defaultSatelliteWaitDelay bounds post-cancellation pipe drain on the child.
	defaultSatelliteWaitDelay = 5 * time.Second
	// maxSatelliteStderrBytes bounds stderr retained for error diagnostics.
	maxSatelliteStderrBytes = 4096
)

// emitterObservedAt is the fixed observation timestamp the emitter stamps onto
// the recorded generation. A fixed instant keeps the recorded fixture stable
// across re-records (canonicalization would collapse a real timestamp anyway,
// but stamping a fixed value keeps the live-vs-replayed round-trip exact).
var emitterObservedAt = time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)

// EmitterOptions configures one record-time parser-fact emission pass over a
// source tree.
type EmitterOptions struct {
	// ScopeID is the durable scope identity the parser facts are emitted under
	// (required).
	ScopeID string
	// RepoID is the stable repository identity used in fact keys and payloads
	// (required). It must not contain checkout paths, commit SHAs, or hostnames so
	// the recorded fixture stays portable.
	RepoID string
	// TreePath is the source tree the pinned git satellite records over
	// (required).
	TreePath string
	// GenerationID is the durable generation identity. Defaults to a value derived
	// from ScopeID so a re-record is stable.
	GenerationID string
	// SatelliteBinary overrides the eshu-collector-git-satellite binary path.
	// When empty, NewEmitter resolves it via gitsatellite.ResolveBinaryPath(os.Getenv).
	SatelliteBinary string
}

// Emitter invokes the pinned eshu-collector-git-satellite subprocess
// (`record -tree <absTree> -repo-id <repoID> -scope-id <scopeID>`), parses the
// emitted canonical fixture JSON, and yields the resulting file-fact envelopes
// as a CollectedGeneration. Core stays pure Go with no in-process parser or
// CGO dependency; Emitter reads the local source tree through the satellite
// subprocess and makes no network calls and needs no credentials. It is
// single-goroutine per collector.Service; Next is not safe for concurrent use.
type Emitter struct {
	opts            EmitterOptions
	satelliteBinary string
	drained         bool
}

// NewEmitter validates opts, resolves the tree path and satellite binary path,
// and returns a ready Emitter.
func NewEmitter(opts EmitterOptions) (*Emitter, error) {
	if strings.TrimSpace(opts.ScopeID) == "" {
		return nil, errors.New("parserfixture: scope_id is required")
	}
	if strings.TrimSpace(opts.RepoID) == "" {
		return nil, errors.New("parserfixture: repo_id is required")
	}
	if strings.TrimSpace(opts.TreePath) == "" {
		return nil, errors.New("parserfixture: tree path is required")
	}
	info, err := os.Stat(opts.TreePath)
	if err != nil {
		return nil, fmt.Errorf("parserfixture: stat tree %q: %w", opts.TreePath, err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("parserfixture: tree %q is not a directory", opts.TreePath)
	}
	// Resolve the tree to an absolute path before handing it to the satellite so
	// relative tree paths still preserve nested directory segments in
	// stable_fact_key and relative_path regardless of the caller's working
	// directory (the #4019 nested-path class).
	absTree, err := filepath.Abs(opts.TreePath)
	if err != nil {
		return nil, fmt.Errorf("parserfixture: resolve tree %q: %w", opts.TreePath, err)
	}
	opts.TreePath = absTree
	if strings.TrimSpace(opts.GenerationID) == "" {
		// Stamp the canonical generation_id derived from the scope so the live run's
		// generation_id already equals its recorded/replayed form: canonicalization
		// re-derives the same value, so record is a no-op on it and live==replayed.
		opts.GenerationID = replay.DerivedGenerationID(opts.ScopeID)
	}
	satelliteBinary := strings.TrimSpace(opts.SatelliteBinary)
	if satelliteBinary == "" {
		satelliteBinary = gitsatellite.ResolveBinaryPath(os.Getenv)
	}
	return &Emitter{
		opts:            opts,
		satelliteBinary: satelliteBinary,
	}, nil
}

// Next yields one CollectedGeneration carrying every parser file fact for the
// tree, then returns ok=false to signal the batch is exhausted (mirroring the
// cassette source's single-batch-per-poll contract).
func (e *Emitter) Next(ctx context.Context) (collector.CollectedGeneration, bool, error) {
	if e.drained {
		e.drained = false
		return collector.CollectedGeneration{}, false, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}

	envelopes, err := e.emit(ctx)
	if err != nil {
		return collector.CollectedGeneration{}, false, err
	}
	e.drained = true

	scopeValue := scope.IngestionScope{
		ScopeID:       e.opts.ScopeID,
		SourceSystem:  parserFactSourceSystem,
		ScopeKind:     parserFactScopeKind,
		CollectorKind: parserFactCollectorKind,
		PartitionKey:  e.opts.ScopeID,
	}
	generationValue := scope.ScopeGeneration{
		GenerationID: e.opts.GenerationID,
		ScopeID:      e.opts.ScopeID,
		ObservedAt:   emitterObservedAt,
		IngestedAt:   emitterObservedAt,
		Status:       scope.GenerationStatusPending,
		TriggerKind:  scope.TriggerKind("snapshot"),
	}
	return collector.FactsFromSlice(scopeValue, generationValue, envelopes), true, nil
}

// emit runs `eshu-collector-git-satellite record -tree ... -repo-id ... -scope-id ...`,
// decodes and validates the canonical fixture JSON written to stdout, and
// materializes the corresponding facts.Envelope slice.
func (e *Emitter) emit(ctx context.Context) ([]facts.Envelope, error) {
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("parserfixture: %w", err)
	}

	args := []string{
		"record",
		"-tree", e.opts.TreePath,
		"-repo-id", e.opts.RepoID,
		"-scope-id", e.opts.ScopeID,
	}
	cmd := exec.CommandContext(ctx, e.satelliteBinary, args...) // #nosec G204 -- operator-configured or resolved pinned git satellite binary path
	cmd.Env = gitsatellite.AllowedChildEnv(os.Environ())
	cmd.WaitDelay = defaultSatelliteWaitDelay
	var stdout bytes.Buffer
	stderr := &boundedBuffer{max: maxSatelliteStderrBytes}
	cmd.Stdout = &stdout
	cmd.Stderr = stderr
	if err := cmd.Run(); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, fmt.Errorf("parserfixture: git satellite %q record canceled: %w", e.satelliteBinary, ctxErr)
		}
		detail := gitsatellite.SanitizeStderr(stderr.String(), maxSatelliteStderrBytes)
		if detail != "" {
			return nil, fmt.Errorf(
				"parserfixture: run git satellite %q record (set %s to a valid eshu-collector-git-satellite binary): %w (stderr=%q)",
				e.satelliteBinary,
				gitsatellite.BinaryEnv,
				err,
				detail,
			)
		}
		return nil, fmt.Errorf(
			"parserfixture: run git satellite %q record (set %s to a valid eshu-collector-git-satellite binary): %w",
			e.satelliteBinary,
			gitsatellite.BinaryEnv,
			err,
		)
	}

	recorded, err := ParseAndValidate(stdout.Bytes())
	if err != nil {
		return nil, fmt.Errorf("parserfixture: decode git satellite %q record output: %w", e.satelliteBinary, err)
	}
	if err := e.validateRecordedScope(recorded.Scope); err != nil {
		return nil, err
	}

	sc := recorded.Scope
	sc.GenerationID = e.opts.GenerationID
	sc.ObservedAt = emitterObservedAt

	envelopes := make([]facts.Envelope, 0, len(sc.Facts))
	for i, fct := range sc.Facts {
		env, err := buildEnvelope(sc, fct)
		if err != nil {
			return nil, fmt.Errorf("parserfixture: build envelope for fact[%d]: %w", i, err)
		}
		// Preserve the satellite fact's recorded fencing token (0 when omitted)
		// so Record -> toFact keeps canonical fixture JSON byte-identical.
		env.FencingToken = fct.FencingToken
		envelopes = append(envelopes, env)
	}
	if len(envelopes) == 0 {
		return nil, fmt.Errorf("parserfixture: no parseable files under %q", e.opts.TreePath)
	}
	return envelopes, nil
}

func (e *Emitter) validateRecordedScope(sc Scope) error {
	if sc.ScopeID != e.opts.ScopeID {
		return fmt.Errorf(
			"parserfixture: git satellite %q returned scope_id %q, want %q",
			e.satelliteBinary,
			sc.ScopeID,
			e.opts.ScopeID,
		)
	}
	if sc.RepoID != e.opts.RepoID {
		return fmt.Errorf(
			"parserfixture: git satellite %q returned repo_id %q, want %q",
			e.satelliteBinary,
			sc.RepoID,
			e.opts.RepoID,
		)
	}
	if sc.SourceSystem != parserFactSourceSystem {
		return fmt.Errorf(
			"parserfixture: git satellite %q returned source_system %q, want %q",
			e.satelliteBinary,
			sc.SourceSystem,
			parserFactSourceSystem,
		)
	}
	if sc.ScopeKind != parserFactScopeKind {
		return fmt.Errorf(
			"parserfixture: git satellite %q returned scope_kind %q, want %q",
			e.satelliteBinary,
			sc.ScopeKind,
			parserFactScopeKind,
		)
	}
	if sc.CollectorKind != parserFactCollectorKind {
		return fmt.Errorf(
			"parserfixture: git satellite %q returned collector_kind %q, want %q",
			e.satelliteBinary,
			sc.CollectorKind,
			parserFactCollectorKind,
		)
	}
	return nil
}

type boundedBuffer struct {
	buf bytes.Buffer
	max int
}

func (b *boundedBuffer) Write(p []byte) (int, error) {
	remaining := b.max - b.buf.Len()
	if remaining > 0 {
		if len(p) > remaining {
			_, _ = b.buf.Write(p[:remaining])
		} else {
			_, _ = b.buf.Write(p)
		}
	}
	return len(p), nil
}

func (b *boundedBuffer) String() string {
	return b.buf.String()
}
