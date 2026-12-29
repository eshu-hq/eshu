// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package parserfixture implements the deterministic-replay parser-fixture
// flavor (R-7): record and replay the facts.Envelope values the pinned
// eshu-collector-git-satellite binary produces over a source tree, including
// their SourceRef provenance.
//
// The flavor has three pieces. Emitter (record side) invokes the pinned
// `eshu-collector-git-satellite record -tree <absTree> -repo-id <repoID>
// -scope-id <scopeID>` subprocess (resolving the binary via
// EmitterOptions.SatelliteBinary or gitsatellite.ResolveBinaryPath), decodes
// and validates its canonical fixture JSON output, and yields the resulting
// "file" fact envelopes as one collector.CollectedGeneration. Core stays pure
// Go with no in-process parser or CGO dependency, and Emitter fails closed
// with an actionable error naming ESHU_COLLECTOR_GIT_SATELLITE_BINARY when the
// satellite binary is missing or fails. Record canonicalizes the emitted
// envelopes into a stable, reviewable fixture file (sorted keys, generation_id
// derived, observed_at collapsed, the parser payload preserved verbatim).
// Source (replay side) loads that fixture and yields the same envelopes —
// including provenance — credential-free, with no satellite run and no source
// tree on disk, satisfying replay.Source so it drops into the standard
// collector.Service poll loop.
//
// Provenance is first-class: the fixture records each fact's SourceURI and
// (when it diverges) SourceRecordID, and the loader requires SourceURI, so a
// dropped or changed provenance field is caught by the offline round-trip gate
// rather than silently lost.
//
// Committed fixtures are portable. Parser file facts carry the file's absolute
// path in both provenance (SourceURI) and the parser-embedded payload, so a
// fixture recorded on one machine would otherwise bake in that checkout path.
// RecordOptions.RepoRoot tokenizes the repository root out on record, and
// NewSourceRehydrated / LoadFileRehydrated bind the sentinel back to the local
// checkout on replay, so a committed fixture replays byte-identically across
// machines and CI. A temp-dir recording (no RepoRoot) keeps absolute paths and
// replays through NewSource. The committed fixtures for every
// parser-backing-ledger parser live under testdata/fixtures and back the C-1
// replay-coverage manifest's parser surfaces (C-3, issue #4175); regenerate
// them with `ESHU_COLLECTOR_GIT_SATELLITE_BINARY=<path> go test
// ./internal/replay/parserfixture/ -update-fixtures`.
package parserfixture
