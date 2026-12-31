// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reach

import (
	"context"
	"slices"
	"strings"

	contractsupply "github.com/eshu-hq/eshu/go/internal/contract/model/supply"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/facts/load"
	"github.com/eshu-hq/eshu/go/internal/reducer/facts/payload"
)

// FileReachabilityDigestFactKind is the in-memory kind of the one envelope a
// FileReachabilityFold stands in for. It never reaches Postgres or a writer:
// the pass builds it after the active-evidence load and the index builders
// consume it in place of the parser file envelopes it replaced.
const FileReachabilityDigestFactKind = contractsupply.FactKindFileReachabilityDigest

const fileReachabilityDigestPayloadKey = "fold"

// pythonReachabilityDigestFactID identifies the digest envelope the Python
// reachability stage appends for the files it folded (#9860). It shares the
// digest fact kind so every digest reader (index builders, evidence
// expansion, envelope counting) treats it like the active-evidence digest,
// but its fact ID is distinct so the unique-append keeps both digests when a
// pass folded JS/TS files in the active stage and Python files afterwards.
const pythonReachabilityDigestFactID = "reducer_python_reachability_digest"

// FileReachabilityFold reduces parser `file` envelopes to the JS/TS package
// reachability index and the Python reachability evidence they would have
// produced, then lets the caller drop each decoded payload (#9781).
//
// A pass's npm batch can name most of the fleet's JS/TS files. Keeping those
// decoded payloads until the index builders ran held about 140 KB of heap per
// file, and eight concurrent passes exceeded the container limit. Only the
// package roots, the evidence priority, and the fact ID of the winning file
// survive the reduction, so the fold's size follows the number of distinct
// (repository, package) pairs, not the payload bytes.
//
// The fold runs the same per-file bodies as buildJSTSPackageReachabilityIndex
// and extractPythonReachabilityEvidence (jsTSPackageReachabilityIndex.addFile
// and addPythonReachabilityFile), so a folded file and a retained envelope
// read the same keys the same way. Order matters because the first usage of
// the best evidence priority wins and Python evidence lists keep fact order:
// Add files in the order the pass would have appended them. A fold is owned by
// one pass and one goroutine; it has no locks.
type FileReachabilityFold struct {
	Seen   map[string]struct{}
	jsTS   JsTSPackageReachabilityIndex
	python map[string]PythonReachabilityRepositoryEvidence
	files  int
}

// NewFileReachabilityFold starts a fold for a pass that already holds
// existing. Their file fact IDs are remembered, so a file the pass already has
// is not folded a second time, as appendUniqueSupplyChainImpactFacts would not
// append it twice.
func NewFileReachabilityFold(existing []facts.Envelope) *FileReachabilityFold {
	fold := &FileReachabilityFold{
		Seen:   map[string]struct{}{},
		jsTS:   JsTSPackageReachabilityIndex{Repositories: map[string]*JsTSRepositoryReachability{}},
		python: map[string]PythonReachabilityRepositoryEvidence{},
	}
	for _, envelope := range existing {
		if prior := FileReachabilityFoldFromDigest(envelope); prior != nil {
			for factID := range prior.Seen {
				fold.Seen[factID] = struct{}{}
			}
			continue
		}
		if envelope.FactKind == load.FactKindFile && envelope.FactID != "" {
			fold.Seen[envelope.FactID] = struct{}{}
		}
	}
	return fold
}

// Add folds one parser file envelope and reports whether it was new. A
// non-file kind or a tombstone is not folded, and a fact ID the fold or the
// pass already holds is not folded again. A file with an empty fact ID is
// always folded, matching appendUniqueSupplyChainImpactFacts.
func (f *FileReachabilityFold) Add(envelope facts.Envelope) bool {
	if f == nil || envelope.FactKind != load.FactKindFile {
		return false
	}
	if envelope.FactID != "" {
		if _, duplicate := f.Seen[envelope.FactID]; duplicate {
			return false
		}
		f.Seen[envelope.FactID] = struct{}{}
	}
	if envelope.IsTombstone {
		return false
	}
	f.files++
	f.jsTS.addFile(envelope)
	addPythonReachabilityFile(f.python, envelope)
	return true
}

// Files is how many file envelopes the fold absorbed.
func (f *FileReachabilityFold) Files() int {
	if f == nil {
		return 0
	}
	return f.files
}

// Clone returns a deep copy of f so a retryable read attempt (such as an
// LSN-fenced standby read falling back to primary on SQLSTATE 40001, #11938)
// can fold files without mutating the caller's fold until the attempt commits.
func (f *FileReachabilityFold) Clone() contractsupply.FileFoldSnapshot {
	if f == nil {
		return nil
	}
	cloned := &FileReachabilityFold{
		Seen:   make(map[string]struct{}, len(f.Seen)),
		jsTS:   JsTSPackageReachabilityIndex{Repositories: make(map[string]*JsTSRepositoryReachability, len(f.jsTS.Repositories))},
		python: make(map[string]PythonReachabilityRepositoryEvidence, len(f.python)),
		files:  f.files,
	}
	for id := range f.Seen {
		cloned.Seen[id] = struct{}{}
	}
	for repoID, repo := range f.jsTS.Repositories {
		if repo == nil {
			continue
		}
		repoCopy := &JsTSRepositoryReachability{
			Packages:        make(map[string]JsTSPackageAPIUsage, len(repo.Packages)),
			AmbiguousBases:  make(map[string]struct{}, len(repo.AmbiguousBases)),
			HasParserOrSCIP: repo.HasParserOrSCIP,
		}
		for pkg, usage := range repo.Packages {
			repoCopy.Packages[pkg] = usage
		}
		for base := range repo.AmbiguousBases {
			repoCopy.AmbiguousBases[base] = struct{}{}
		}
		cloned.jsTS.Repositories[repoID] = repoCopy
	}
	mergePythonReachabilityEvidence(cloned.python, f.python)
	return cloned
}

// ReplaceFrom overwrites f with other's state after a retryable attempt commits.
// A nil other fails the type assertion exactly like a foreign snapshot, so no
// separate nil check is needed: both leave the fold unchanged.
func (f *FileReachabilityFold) ReplaceFrom(other contractsupply.FileFoldSnapshot) {
	if f == nil {
		return
	}
	concrete, ok := other.(*FileReachabilityFold)
	if !ok || concrete == nil {
		return
	}
	*f = *concrete
}

// sortedFoldedFileIDs lists the fact IDs the fold absorbed, in byte order:
// the same order AppendEvidenceFactIDs contributes them.
func (f *FileReachabilityFold) sortedFoldedFileIDs() []string {
	ids := make([]string, 0, len(f.Seen))
	for factID := range f.Seen {
		ids = append(ids, factID)
	}
	slices.Sort(ids)
	return ids
}

// DigestEnvelope returns the envelope the index builders read in place of the
// folded files, or false when nothing was folded. Append it where the folded
// files would have gone: after the pass's earlier files and before the files
// a later stage loads.
func (f *FileReachabilityFold) DigestEnvelope() (facts.Envelope, bool) {
	if f == nil || f.files == 0 {
		return facts.Envelope{}, false
	}
	return facts.Envelope{
		FactID:   FileReachabilityDigestFactKind,
		FactKind: FileReachabilityDigestFactKind,
		Payload: map[string]any{
			fileReachabilityDigestPayloadKey:                       f,
			contractsupply.PayloadKeyFileReachabilityDigestFileIDs: f.sortedFoldedFileIDs(),
		},
	}, true
}

// PythonReachabilityDigestEnvelope returns the envelope the Python
// reachability stage appends for the files its fold absorbed, or false when
// the fold absorbed nothing. It goes where the loaded file envelopes would
// have gone: after the pass's earlier files, at the end of the evidence set.
// The envelope shares the digest kind with the active-evidence digest but
// carries a distinct fact ID, so both survive the unique-append.
func (f *FileReachabilityFold) PythonReachabilityDigestEnvelope() (facts.Envelope, bool) {
	if f == nil || f.files == 0 {
		return facts.Envelope{}, false
	}
	return facts.Envelope{
		FactID:   pythonReachabilityDigestFactID,
		FactKind: FileReachabilityDigestFactKind,
		Payload: map[string]any{
			fileReachabilityDigestPayloadKey:                       f,
			contractsupply.PayloadKeyFileReachabilityDigestFileIDs: f.sortedFoldedFileIDs(),
		},
	}, true
}

// FileReachabilityFoldFromDigest returns the fold a digest envelope carries,
// or nil for any other envelope.
func FileReachabilityFoldFromDigest(envelope facts.Envelope) *FileReachabilityFold {
	if envelope.FactKind != FileReachabilityDigestFactKind {
		return nil
	}
	fold, _ := envelope.Payload[fileReachabilityDigestPayloadKey].(*FileReachabilityFold)
	return fold
}

// AppendEvidenceFactIDs appends the fact IDs an envelope stands for in the
// pass's evidence to dst. A plain envelope is its own FactID. A digest stands
// for every parser file fact the fold absorbed, so it contributes those file
// IDs, in byte order, and not its synthetic ID: a finding's reachability
// evidence cites the files, and the protected writer accepts an evidence fact
// ID only when the loader listed it (#9855). Tombstoned files are listed too;
// they were part of the pass's evidence before the fold.
func AppendEvidenceFactIDs(dst []string, envelope facts.Envelope) []string {
	fold := FileReachabilityFoldFromDigest(envelope)
	if fold == nil {
		return append(dst, envelope.FactID)
	}
	ids := make([]string, 0, len(fold.Seen))
	for factID := range fold.Seen {
		ids = append(ids, factID)
	}
	slices.Sort(ids)
	return append(dst, ids...)
}

// The Python reachability reader's per-file body and merge live here, beside
// the fold that reuses them, so both read file facts the same way (#9781).

// ExtractPythonReachabilityEvidence executes supply-chain reducer logic in the reach package.
func ExtractPythonReachabilityEvidence(envelopes []facts.Envelope) map[string]PythonReachabilityRepositoryEvidence {
	out := make(map[string]PythonReachabilityRepositoryEvidence)
	for _, envelope := range envelopes {
		if fold := FileReachabilityFoldFromDigest(envelope); fold != nil {
			mergePythonReachabilityEvidence(out, fold.python)
			continue
		}
		addPythonReachabilityFile(out, envelope)
	}
	return out
}

// addPythonReachabilityFile folds one parser file envelope into out. It is the
// one body extractPythonReachabilityEvidence and FileReachabilityFold.Add run.
func addPythonReachabilityFile(out map[string]PythonReachabilityRepositoryEvidence, envelope facts.Envelope) {
	if envelope.FactKind != load.FactKindFile || envelope.IsTombstone {
		return
	}
	repositoryID := payload.PayloadStr(envelope.Payload, "repo_id")
	if repositoryID == "" {
		return
	}
	fileData := payload.PayloadMap(envelope.Payload, "parsed_file_data")
	if fileData == nil {
		return
	}
	evidence := out[repositoryID]
	evidence.ensureMaps()
	aliases := collectPythonImportEvidence(&evidence, envelope.FactID, fileData)
	collectPythonCallEvidence(&evidence, envelope.FactID, fileData, aliases)
	collectPythonDecoratorEvidence(&evidence, envelope.FactID, fileData, aliases)
	for _, edge := range payload.MapSlice(fileData["function_calls_scip"]) {
		if symbol := strings.TrimSpace(payload.PayloadStr(edge, "callee_symbol")); symbol != "" {
			evidence.scipSymbols[symbol] = append(evidence.scipSymbols[symbol], envelope.FactID)
		}
	}
	out[repositoryID] = evidence
}

// mergePythonReachabilityEvidence appends later's evidence after out's, the
// order the same files would have produced one after the other.
func mergePythonReachabilityEvidence(
	out map[string]PythonReachabilityRepositoryEvidence,
	later map[string]PythonReachabilityRepositoryEvidence,
) {
	for repositoryID, source := range later {
		evidence := out[repositoryID]
		evidence.ensureMaps()
		for root, ids := range source.importedModules {
			evidence.importedModules[root] = append(evidence.importedModules[root], ids...)
		}
		for root, ids := range source.calledModules {
			evidence.calledModules[root] = append(evidence.calledModules[root], ids...)
		}
		for root, ids := range source.decoratedModules {
			evidence.decoratedModules[root] = append(evidence.decoratedModules[root], ids...)
		}
		for symbol, ids := range source.scipSymbols {
			evidence.scipSymbols[symbol] = append(evidence.scipSymbols[symbol], ids...)
		}
		evidence.dynamicImport = evidence.dynamicImport || source.dynamicImport
		evidence.pluginLoading = evidence.pluginLoading || source.pluginLoading
		out[repositoryID] = evidence
	}
}

// PythonReachabilityFileFolder pages parser file facts for the Python
// reachability stage and folds each page, so the stage's live memory is
// bounded by the index plus one page instead of every decoded payload (#9860).
// Loaders without paging keep the existing whole-load contract; the stage
// folds that load in memory. Production stores implement this on both the
// disengaged and the engaged snapshot loaders.
//
// The fold travels as contractsupply.FileFoldSnapshot, the Layer 0 seam the
// storage layer names (#13535); callers pass a *FileReachabilityFold, the only
// implementation. The signature must match the store's method exactly: Go
// satisfies this interface by identical signature, and a mismatch makes the
// handler's type assertion fail silently, which turns off scope-file
// delegation and the paged Python fold (#13722).
type PythonReachabilityFileFolder interface {
	FoldPythonReachabilityFiles(
		ctx context.Context,
		scopeID string,
		generationID string,
		payloadKey string,
		payloadValues []string,
		fold contractsupply.FileFoldSnapshot,
	) (files int, payloadBytes int64, err error)
}

// PythonReachabilityLoad is what the Python reachability stage contributes to
// the pass: a digest envelope for the folded files (or nothing when the stage
// folded nothing), plus the folded file and raw payload byte counts for the
// operator signals. The stage never retains file envelopes (#9860).
//
// foldedBytes is raw payload bytes as read: exact raw JSON on the pager path,
// re-encoded JSON length on the whole-load fallback path. Both bound the same
// operator signal; only the pager path runs in production.
type PythonReachabilityLoad struct {
	Envelopes   []facts.Envelope
	FoldedFiles int
	FoldedBytes int64
}
