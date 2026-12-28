// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package canonical

import (
	"fmt"
	"path"
	"sort"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/projector/decode"

	"github.com/eshu-hq/eshu-sdk/factschema"
	repositoryidentity "github.com/eshu-hq/eshu/go/internal/contract/repo/identity"
	"github.com/eshu-hq/eshu/go/internal/facts"
)

// extractRepository builds a RepositoryRow from the first RepositoryObserved
// fact envelope. A fatal decode failure (an unsupported schema major) is
// returned, never swallowed: it is version skew the whole build must fail
// loudly on, not one malformed fact (issue #7671).
func extractRepository(envelopes []facts.Envelope) (*RepositoryRow, error) {
	row, _, err := extractRepositoryWithQuarantine(envelopes)
	return row, err
}

// extractRepositoryWithQuarantine builds a RepositoryRow from the scope's
// repository fact envelopes. A fact missing a required typed identity field
// is quarantined and skipped, so a valid sibling repository fact can still
// set the materialization's repo identity and path. A fatal decode failure
// (an unsupported schema major, which is version skew rather than a malformed
// individual payload) is returned so the caller fails the whole build loudly
// instead of projecting a silent repository-less success.
//
// Which sibling wins is electScopeRepository: the loader hands envelopes in
// (observed_at, fact_id) order, so plain first-decodable-wins crowns hash
// luck on a multi-repository scope. The election prefers the first decodable
// active fact whose canonical remote no other active fact shares — the same
// active-only ambiguity rule the package-source correlation applies to hints
// (#6228) — and falls back to first decodable when no such candidate exists.
func extractRepositoryWithQuarantine(envelopes []facts.Envelope) (*RepositoryRow, []decode.QuarantinedFact, error) {
	repoFacts := decode.FilterRepositoryFacts(envelopes)
	if len(repoFacts) == 0 {
		return nil, nil, nil
	}

	var quarantined []decode.QuarantinedFact
	var candidates []decodableRepository
	for i := range repoFacts {
		repository, err := decode.CodegraphRepository(repoFacts[i])
		if err != nil {
			q, isQuarantine, fatal := decode.PartitionFailures(repoFacts[i], err)
			if fatal != nil {
				return nil, quarantined, fmt.Errorf("decode repository fact %q: %w", repoFacts[i].FactID, fatal)
			}
			if isQuarantine {
				quarantined = append(quarantined, q)
			}
			continue
		}

		p := repoFacts[i].Payload
		repoID := repository.RepoID
		name := decode.CodegraphDerefString(repository.Name)
		repoPath, _ := decode.PayloadString(p, "path")
		localPath := decode.CodegraphDerefString(repository.LocalPath)
		remoteURL := decode.CodegraphDerefString(repository.RemoteURL)
		repoSlug := decode.CodegraphDerefString(repository.RepoSlug)

		// The collector does not emit "path" — fall back to local_path which is
		// unique per repository and satisfies the Repository.path constraint.
		// Legacy tests/fixtures may still carry "path", so preserve it when
		// present without adding it to the public codegraph contract.
		if repoPath == "" {
			repoPath = localPath
		}

		// The collector does not emit "has_remote" — derive from remote_url
		// presence which the collector sets when the repository has an origin.
		hasRemote := false
		if ptr := decode.PayloadBoolPtr(p, "has_remote"); ptr != nil {
			hasRemote = *ptr
		} else {
			hasRemote = remoteURL != ""
		}

		candidates = append(candidates, decodableRepository{
			row: &RepositoryRow{
				RepoID:    repoID,
				Name:      name,
				Path:      repoPath,
				LocalPath: localPath,
				RemoteURL: remoteURL,
				RepoSlug:  repoSlug,
				HasRemote: hasRemote,
			},
			tombstone: repoFacts[i].IsTombstone,
			remoteKey: repositoryidentity.NormalizedRemoteKey(remoteURL),
		})
	}
	return electScopeRepository(candidates), quarantined, nil
}

// decodableRepository is one successfully decoded repository fact competing
// to define the scope's repository row.
type decodableRepository struct {
	row       *RepositoryRow
	tombstone bool
	remoteKey string
}

// electScopeRepository picks the scope's repository row. It prefers the
// first decodable active fact whose canonical remote no other active fact
// shares: a tombstoned fact is a deletion marker that must not define a live
// scope's identity, and facts sharing one remote are mutually ambiguous —
// the correlation already refuses to pick among them for edges, and the
// projection must not crown one of them as the scope repository either.
// Facts with no remote carry no distinguishing signal, so they collide with
// each other. When no uniquely-identified active fact exists the election
// falls back to the first decodable fact, preserving the historical
// behavior (and never leaving the scope repository-less).
func electScopeRepository(candidates []decodableRepository) *RepositoryRow {
	if len(candidates) == 0 {
		return nil
	}
	remoteCount := make(map[string]int, len(candidates))
	for _, c := range candidates {
		if c.tombstone {
			continue
		}
		remoteCount[c.remoteKey]++
	}
	for _, c := range candidates {
		if !c.tombstone && remoteCount[c.remoteKey] == 1 {
			return c.row
		}
	}
	return candidates[0].row
}

// parsedFileRef is one decoded, materializable file fact, handed to the
// extractors that read the parser's per-file buckets out of parsed_file_data.
//
// It exists so those extractors do not decode the same file fact a second time.
// CodegraphFile runs a reflect-based typed decode per envelope; on a
// 2,000-file generation a second pass costs about 1ms and 7,900 allocations for
// data extractFilesWithQuarantine already holds. Path and Language are carried
// alongside so a consumer does not recompute the repo-qualified path either.
type parsedFileRef struct {
	Path           string
	Language       string
	ParsedFileData map[string]any

	// FactID and FactKind identify the file fact this reference came from, so
	// an extractor that cannot read one of its parser buckets can quarantine
	// the fact by name instead of silently reading it as "this file has
	// nothing". Without them a malformed bucket is invisible: the delta
	// refresh still deletes the file's edges and then writes none.
	FactID   string
	FactKind string
}

// extractFilesWithQuarantine builds FileRow entries from typed file fact
// envelopes. A fact missing a required typed identity field is quarantined and
// skipped; a present-but-empty relative_path decodes but cannot form a row
// identity, so it is quarantined as input_invalid rather than skipped silently
// (issue #7671: a silent skip is indistinguishable from a fact the collector
// never emitted). A fatal decode failure (an unsupported schema major) is
// returned so the caller fails the whole build loudly.
//
// It also returns one parsedFileRef per materialized file, in the same order,
// so the parsed_file_data extractors (currently the import extractor, issue
// #5691) can read the parser buckets off an already-decoded file.
func extractFilesWithQuarantine(envelopes []facts.Envelope, repoID, repoPath string) ([]FileRow, []parsedFileRef, []decode.QuarantinedFact, error) {
	fileFacts := decode.FilterFileFacts(envelopes)
	var rows []FileRow
	var parsed []parsedFileRef
	var quarantined []decode.QuarantinedFact

	for i := range fileFacts {
		if fileFacts[i].IsTombstone {
			continue
		}

		file, err := decode.CodegraphFile(fileFacts[i])
		if err != nil {
			q, isQuarantine, fatal := decode.PartitionFailures(fileFacts[i], err)
			if fatal != nil {
				return nil, nil, quarantined, fmt.Errorf("decode file fact %q: %w", fileFacts[i].FactID, fatal)
			}
			if isQuarantine {
				quarantined = append(quarantined, q)
			}
			continue
		}

		relativePath := strings.TrimSpace(file.RelativePath)
		if relativePath == "" {
			// The fact decoded but carries no usable identity: dropping it
			// silently would leave a missing File row with no dead-letter.
			// Quarantine it on the visible input_invalid path instead, so the
			// metric increment plus structured error log names the fact.
			quarantined = append(quarantined, decode.QuarantinedFact{
				FactID:         fileFacts[i].FactID,
				FactKind:       fileFacts[i].FactKind,
				Field:          "relative_path",
				Classification: factschema.ClassificationInputInvalid,
			})
			continue
		}
		if !isRepositoryLocalRelativePath(relativePath) {
			// A fact that would have produced graph rows is being discarded,
			// so it takes the package's visible dead-letter path rather than a
			// bare skip: RecordQuarantinedFacts turns this into the
			// eshu_dp_projector_input_invalid_facts_total increment plus a
			// structured error log naming the fact and relative_path. Without
			// it, a file absent from the graph is indistinguishable from one
			// the collector never emitted.
			quarantined = append(quarantined, decode.QuarantinedFact{
				FactID:         fileFacts[i].FactID,
				FactKind:       fileFacts[i].FactKind,
				Field:          "relative_path",
				Classification: factschema.ClassificationInputInvalid,
			})
			continue
		}

		fullPath := qualifyPath(repoPath, relativePath)
		name := path.Base(relativePath)
		language := decode.CodegraphDerefString(file.Language)
		dirPath := path.Dir(fullPath)

		rows = append(rows, FileRow{
			Path:         fullPath,
			RelativePath: relativePath,
			Name:         name,
			Language:     language,
			RepoID:       repoID,
			DirPath:      dirPath,
		})
		parsed = append(parsed, parsedFileRef{
			Path:           fullPath,
			Language:       strings.TrimSpace(language),
			ParsedFileData: file.ParsedFileData,
			FactID:         fileFacts[i].FactID,
			FactKind:       fileFacts[i].FactKind,
		})
	}

	return rows, parsed, quarantined, nil
}

// isRepositoryLocalRelativePath reports whether a file fact's relative_path
// stays inside the repository it was collected from.
//
// It exists because the canonical graph derives a file's directory from this
// string and nothing downstream re-checks it. qualifyPath only concatenates,
// while path.Dir cleans, so "../beta/src/leak.go" under /repos/alpha yields the
// directory /repos/beta/src -- a SIBLING repository's path. buildDirectoryChain
// then walks that chain out of the repository and stamps every directory it
// creates, including the sibling's, with THIS repository's repo_id, and the
// canonical file phase links this repository's file to it.
//
// Both halves break a grant. The #6541 directory language query admits rows by
// `d.repo_id` and counts the files CONTAINS-linked to the directory without
// re-checking any file (buildDirectoryCypher, go/internal/query/language/cypher.go),
// so a re-pointed directory disappears for the caller granted the sibling and
// is counted for the caller granted this repository. Rejecting the path here
// keeps that query's premise -- one directory, one repository -- true by
// construction rather than by convention.
//
// Production discovery cannot emit such a path: every relative_path it writes
// comes from filepath.Rel against the repository root
// (go/internal/collector/repo/discovery/filesystem_walk.go). This is a guard on a
// malformed or hostile fact, so a rejected row is QUARANTINED rather than
// skipped: it would otherwise have produced Directory and File rows, and an
// operator needs to tell a fact this guard dropped from one that was never
// emitted. The caller routes it through RecordQuarantinedFacts on the
// input_invalid counter and log, the same visible dead-letter a decode failure
// takes. The empty-relative_path skip beside it quarantines the same way
// (issue #7671): it also materializes nothing, and a missing File row with no
// dead-letter is exactly the silent-success shape this guard exists to prevent.
func isRepositoryLocalRelativePath(relativePath string) bool {
	if path.IsAbs(relativePath) {
		return false
	}
	cleaned := path.Clean(relativePath)
	return cleaned != ".." && !strings.HasPrefix(cleaned, "../")
}

// summarizeFileIntent counts the live vs tombstoned file facts a build
// carried. It is the single source of truth for both the builder-level
// guard below and the FileIntent summary BuildMaterialization stamps on the
// materialization for the writer-side conditional retract (#8657).
func summarizeFileIntent(inputFacts []facts.Envelope) FileIntentSummary {
	var summary FileIntentSummary
	for _, f := range decode.FilterFileFacts(inputFacts) {
		if f.IsTombstone {
			summary.TombstonedFileFacts++
			continue
		}
		summary.LiveFileFacts++
	}
	return summary
}

// rejectSilentFilelessWipe fails a non-first, non-delta build that
// materialized zero File rows from live (non-tombstone) file facts. The
// writer's retract phase is unbounded for such a materialization
// (RetractFilesCypher plus the per-label entity retracts), so succeeding
// would DETACH DELETE every prior File node and write zero replacements
// while the projection reports success -- the exact shape observed in issue
// #7671 (Repository node, no edges, no File nodes, succeeded item).
//
// Builds that legitimately carry zero File rows still succeed: first
// generations run no retract, delta projections retract only their scoped
// path lists, and an all-tombstone full generation is a mass delete the
// full retract is meant to carry out. A build whose live file facts were
// all quarantined still fails: the drops are dead-lettered, but succeeding
// would wipe the prior graph, so the dead-letters alone are not loud
// enough. The error names every dropped fact so a recurrence names its
// fact in the failed projection instead of succeeding silently.
func rejectSilentFilelessWipe(inputFacts []facts.Envelope, mat CanonicalMaterialization, quarantined []decode.QuarantinedFact) error {
	if mat.FirstGeneration || mat.DeltaProjection {
		return nil
	}
	if len(mat.Files) > 0 {
		return nil
	}
	quarantinedField := make(map[string]string, len(quarantined))
	for _, q := range quarantined {
		if q.FactKind == decode.FactKindFileObserved {
			quarantinedField[q.FactID] = q.Field + ":" + q.Classification
		}
	}
	intent := summarizeFileIntent(inputFacts)
	live, tombstoned := intent.LiveFileFacts, intent.TombstonedFileFacts
	var unaccounted []string
	for _, f := range decode.FilterFileFacts(inputFacts) {
		if f.IsTombstone {
			continue
		}
		if _, ok := quarantinedField[f.FactID]; !ok {
			unaccounted = append(unaccounted, f.FactID)
		}
	}
	if live == 0 {
		return nil
	}
	var quarantinedIDs []string
	for factID, field := range quarantinedField {
		quarantinedIDs = append(quarantinedIDs, factID+" ("+field+")")
	}
	sort.Strings(quarantinedIDs)
	sort.Strings(unaccounted)
	return fmt.Errorf("build codegraph file materialization: generation %q scope %q carries %d live file facts but projected zero File rows (tombstoned=%d quarantined=%v unaccounted=%v); refusing a file-less success that would retract every prior File node; the empty_scope repository-fact declaration (issue #8668) excuses only builds that carry zero file facts, never dropped live facts",
		mat.GenerationID, mat.ScopeID, live, tombstoned, quarantinedIDs, unaccounted)
}
