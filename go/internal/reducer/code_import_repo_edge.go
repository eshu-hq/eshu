// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer //nolint:dirgate // code_import family moves to repodependency/import after packages/correlation, not under code/

import (
	"fmt"
	"sort"
	"strings"
	"time"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/factload"
	"github.com/eshu-hq/eshu/go/internal/reducer/manifestdep"
	"github.com/eshu-hq/eshu/go/internal/reducer/packages/correlation"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
	"github.com/eshu-hq/eshu/go/internal/reducer/sharedintent"
)

// codeImportEvidenceSource labels repo-to-repo DEPENDS_ON edges derived from
// per-file external import sources correlated to package-registry ownership. It
// is deliberately distinct from packageConsumptionEvidenceSource
// ("projection/package-consumption") and crossrepo.CrossRepoEvidenceSource
// ("resolver/cross-repo") so the code-import edges are independently retractable
// and so query surfaces can attribute the edge to parser import provenance
// (issue #3642).
const codeImportEvidenceSource = "projection/code-imports"

// codeImportRepoEdgeConfidence is the fixed confidence for code-import-derived
// edges. It mirrors packageConsumptionRepoEdgeConfidence: the owning repository
// is resolved from a package source hint (exact/derived URL match) rather than
// an explicit cross-repo runtime reference, so it sits below resolver/cross-repo
// and runtime service-list confidence.
const codeImportRepoEdgeConfidence = 0.6

// CodeImportRepoDependencyInput carries the per-file import facts for one
// reducer scope plus the already-resolved package-owner index and the acceptance
// identity used to enqueue durable repo-dependency projection intents.
//
// Owners is the codeImportOwnerIndex built from exact/derived
// PackagePublicationDecision and PackageSourceDecision records joined
// to package-registry identity facts on the sanctioned (ecosystem, name) key
// (the same join issue #3598 uses) via buildCodeImportOwnerIndex.
type CodeImportRepoDependencyInput struct {
	ScopeID       string
	GenerationID  string
	SourceRunID   string
	CreatedAt     time.Time
	FileEnvelopes []facts.Envelope
	Owners        codeImportOwnerIndex
}

// BuildCodeImportRepoDependencyIntents scans per-file import sources, normalizes
// each external import to an (ecosystem, package coordinate), resolves the
// coordinate to an owning repository through the package-registry decision
// space, and returns deduplicated consumer-repo DEPENDS_ON owner-repo upsert
// intents for the shared repo-dependency projection lane.
//
// Conservatism is the top correctness rule (eshu-correlation-truth): only
// exact/derived owner resolutions reach Owners, and any import source that is
// relative, intra-repo, unresolved, or owned by no indexed repository is
// dropped, never guessed. Self-references (consumer == owner) are dropped.
// Multiple files importing packages that resolve to the same consumer/owner pair
// collapse to one edge whose evidence_count records how many distinct packages
// backed it.
//
// The returned rows reuse sharedintent.Build so the intent id is a
// deterministic function of the acceptance identity and partition key; running
// the join twice over the same input yields identical intent ids, which keeps
// the downstream DEPENDS_ON MERGE idempotent under retries and re-projection.
// Overlap with the #3598 manifest-consumption edges is intentional and safe: the
// MERGE keyed on (source_repo, target_repo) is idempotent, and net-new
// code-import edges add value where no manifest declares the dependency.
func BuildCodeImportRepoDependencyIntents(
	input CodeImportRepoDependencyInput,
) []sharedintent.Row {
	if input.Owners.empty() || len(input.FileEnvelopes) == 0 {
		return nil
	}

	type edgeAccumulator struct {
		consumerRepoID string
		ownerRepoID    string
		packageCoords  map[string]struct{}
		ecosystems     map[string]struct{}
	}

	edges := make(map[string]*edgeAccumulator)
	order := make([]string, 0)

	for _, envelope := range input.FileEnvelopes {
		if envelope.FactKind != factload.FactKindFile {
			continue
		}
		file, ok := decodeCodegraphFileImportIdentity(envelope)
		if !ok {
			continue
		}
		consumerRepoID := file.repoID

		for _, entry := range payloadcore.MapSlice(file.imports) {
			source := codeImportEntrySource(entry)
			if source == "" {
				continue
			}
			ecosystem, coordinate := normalizeImportSource(source, file.language)
			if ecosystem == "" || coordinate == "" {
				continue
			}
			ownerRepoID := matchImportCoordinateToOwner(ecosystem, coordinate, input.Owners)
			if ownerRepoID == "" {
				continue
			}
			if ownerRepoID == consumerRepoID {
				continue
			}

			edgeKey := consumerRepoID + "\x00" + ownerRepoID
			acc, exists := edges[edgeKey]
			if !exists {
				acc = &edgeAccumulator{
					consumerRepoID: consumerRepoID,
					ownerRepoID:    ownerRepoID,
					packageCoords:  make(map[string]struct{}),
					ecosystems:     make(map[string]struct{}),
				}
				edges[edgeKey] = acc
				order = append(order, edgeKey)
			}
			acc.packageCoords[ecosystem+":"+coordinate] = struct{}{}
			acc.ecosystems[ecosystem] = struct{}{}
		}
	}

	if len(edges) == 0 {
		return nil
	}

	sort.Strings(order)
	rows := make([]sharedintent.Row, 0, len(order))
	for _, edgeKey := range order {
		acc := edges[edgeKey]
		rows = append(rows, buildCodeImportRepoEdgeIntent(
			input,
			acc.consumerRepoID,
			acc.ownerRepoID,
			len(acc.packageCoords),
			payloadcore.SortedKeys(acc.ecosystems),
		))
	}
	return rows
}

// codeImportEntrySource returns the external import identity for one parser
// import entry, preferring the language-resolved source over the raw source
// when the resolved value is a bare or scoped npm/pypi/go specifier. For
// TypeScript/JavaScript imports resolved via tsconfig baseUrl or paths,
// resolved_source is a repo-relative path (e.g. "src/components/Button"),
// not a bare specifier. Passing such a path to normalizeNPMImportSource
// reduces it to its first segment ("src"), which can collide with a real
// owned npm package named "src" and fabricate a cross-repo DEPENDS_ON edge.
//
// Resolution semantics:
//
//   - resolved_source present and external: use it (the tsconfig parser proved a
//     real external specifier).
//   - resolved_source present but repo-relative (a baseUrl/paths-resolved
//     intra-repo path such as "src/resources/jwt.ts"): DROP the import by
//     returning "". The raw source field must NOT be used as a fallback here —
//     it can itself be a repo-local alias with a separator (e.g. "resources/jwt")
//     that normalizeNPMImportSource would wrongly reduce to a package name
//     ("resources") and fabricate a DEPENDS_ON edge. Once resolution proves the
//     import is intra-repo, no alias of it is an external dependency.
//   - resolved_source absent (Go/Python, or a JS import the tsconfig parser left
//     unresolved): use the raw external specifier.
func codeImportEntrySource(entry map[string]any) string {
	resolved := strings.TrimSpace(anyToString(entry["resolved_source"]))
	if resolved != "" {
		if isRepoRelativeResolvedSource(resolved) {
			return ""
		}
		return resolved
	}
	// Field semantics differ by language. JS/TS/Python always set "source" to the
	// module specifier (with "name" usually the imported symbol, or the module
	// itself for bare `import X` / side-effect imports), so the resolvable
	// coordinate is "source"; reading "name" first could key on a symbol and drop
	// the edge (or fabricate a false one on a symbol/package name collision). Go
	// emits the import PATH under "name" and never sets "source". So prefer
	// "source" and fall back to "name" only when "source" is absent.
	//
	// Many parsers besides Go emit "name"-only import entries (Java, C#, Rust, …),
	// so the fallback is NOT Go-exclusive in general. It is safe today because
	// normalizeImportSource only resolves the js/ts/python/go ecosystems and drops
	// every other language to ("",""); among the resolved four, only Go omits
	// "source". A future normalizeImportSource ecosystem whose parser emits a
	// symbol-style "name" MUST keep this source-before-name precedence (or carry
	// its own field handling) so the fallback never feeds a symbol into owner
	// resolution.
	if source := strings.TrimSpace(anyToString(entry["source"])); source != "" {
		return source
	}
	return strings.TrimSpace(anyToString(entry["name"]))
}

// isRepoRelativeResolvedSource reports whether a resolved_source value is a
// repo-relative path produced by tsconfig baseUrl/paths resolution rather than
// a true bare external specifier. Such paths contain a "/" separator but do
// not match any of the forms that belong to real external packages:
//
//   - relative: starts with "./" or "../" (intra-repo, dropped by normalizer)
//   - node built-in: starts with "node:"
//   - scoped npm: starts with "@" (e.g. "@scope/name")
//
// A value that contains "/" but fits none of these patterns is treated as a
// repo-relative path (e.g. "src/components/Button") and is not used for owner
// lookup. Bare specifiers without a "/" (e.g. "express", "requests") are
// unambiguously external and are not repo-relative, so they return false.
func isRepoRelativeResolvedSource(resolved string) bool {
	if !strings.Contains(resolved, "/") {
		// No path separator — bare specifier, definitely external.
		return false
	}
	// Known-external forms that legitimately contain "/".
	if strings.HasPrefix(resolved, "./") ||
		strings.HasPrefix(resolved, "../") ||
		strings.HasPrefix(resolved, "node:") ||
		strings.HasPrefix(resolved, "@") {
		return false
	}
	// Contains "/" but matches no external-specifier prefix: repo-relative.
	return true
}

// buildCodeImportRepoEdgeIntent builds one upsert intent for a single
// consumer-repo DEPENDS_ON owner-repo edge backed by code-import evidence.
func buildCodeImportRepoEdgeIntent(
	input CodeImportRepoDependencyInput,
	consumerRepoID string,
	ownerRepoID string,
	packageCount int,
	ecosystems []string,
) sharedintent.Row {
	partitionKey := fmt.Sprintf("repo:%s->%s", consumerRepoID, ownerRepoID)
	rationale := fmt.Sprintf(
		"Consumer repository imports %d external package(s) owned by target repository",
		packageCount,
	)
	payload := map[string]any{
		"action":            "upsert",
		"repo_id":           consumerRepoID,
		"target_repo_id":    ownerRepoID,
		"relationship_type": "DEPENDS_ON",
		"evidence_source":   codeImportEvidenceSource,
		"evidence_type":     "code_imports",
		"resolution_source": codeImportEvidenceSource,
		"confidence":        codeImportRepoEdgeConfidence,
		"evidence_count":    packageCount,
		"evidence_kinds":    ecosystems,
		"generation_id":     input.GenerationID,
		"rationale":         rationale,
		"resolved_id":       codeImportResolvedID(consumerRepoID, ownerRepoID),
	}

	return sharedintent.Build(sharedintent.Input{
		ProjectionDomain: reducercontract.DomainRepoDependency,
		PartitionKey:     partitionKey,
		ScopeID:          input.ScopeID,
		AcceptanceUnitID: consumerRepoID,
		RepositoryID:     consumerRepoID,
		SourceRunID:      strings.TrimSpace(input.SourceRunID),
		GenerationID:     input.GenerationID,
		Payload:          payload,
		CreatedAt:        input.CreatedAt,
	})
}

// codeImportResolvedID is the stable provenance id for one code-import-derived
// edge, distinct from package-consumption and resolver/cross-repo resolved ids.
func codeImportResolvedID(consumerRepoID, ownerRepoID string) string {
	return "code-imports:" + consumerRepoID + "->" + ownerRepoID
}

// codeImportOwnerIndex resolves an import (ecosystem, coordinate) to its owning
// repository through the sanctioned (ecosystem, name) consumption key. It is the
// composition of two maps proven correct by issue #3598:
//
//   - byKey: correlation.PackageConsumptionKeys(ecosystem, name) -> owning RepositoryID,
//     built from package-registry identity facts joined to exact/derived
//     ownership/publication decisions on PackageID.
//   - ambiguous: consumption keys that resolved to more than one distinct owning
//     repository. A coordinate that maps to an ambiguous key is dropped, never
//     guessed (eshu-correlation-truth).
type codeImportOwnerIndex struct {
	byKey     map[string]string
	ambiguous map[string]struct{}
}

// empty reports whether the index resolves no owners.
func (idx codeImportOwnerIndex) empty() bool {
	return len(idx.byKey) == 0
}

// lookup returns the owning repository for one (ecosystem, coordinate). It
// returns "" when no key matches or when every matching key is ambiguous.
func (idx codeImportOwnerIndex) lookup(ecosystem, coordinate string) string {
	repoID, _ := idx.lookupStatus(ecosystem, coordinate)
	return repoID
}

// codeImportLookupStatus classifies one owner-lookup outcome so the handler can
// emit a precise skip-reason counter.
type codeImportLookupStatus int

const (
	// codeImportLookupNoOwner means no consumption key matched a registered owner.
	codeImportLookupNoOwner codeImportLookupStatus = iota
	// codeImportLookupResolved means exactly one owning repository matched.
	codeImportLookupResolved
	// codeImportLookupAmbiguous means a matching key was recorded ambiguous.
	codeImportLookupAmbiguous
)

// lookupStatus returns the owning repository plus a status that distinguishes a
// resolved owner, an ambiguous key (matched a key that mapped to two owners),
// and no owner at all. Ambiguous takes precedence over no-owner so an ambiguous
// import is never silently counted as unresolved.
func (idx codeImportOwnerIndex) lookupStatus(ecosystem, coordinate string) (string, codeImportLookupStatus) {
	sawAmbiguous := false
	for _, key := range correlation.PackageConsumptionKeys(ecosystem, coordinate) {
		if _, bad := idx.ambiguous[key]; bad {
			sawAmbiguous = true
			continue
		}
		if repoID := idx.byKey[key]; repoID != "" {
			return repoID, codeImportLookupResolved
		}
	}
	if sawAmbiguous {
		return "", codeImportLookupAmbiguous
	}
	return "", codeImportLookupNoOwner
}

// codeImportEdgeCounts records the per-import outcome tally for one projection
// run so the handler can emit operator counters and a structured log.
type codeImportEdgeCounts struct {
	considered        int
	skippedRelative   int
	skippedUnresolved int
	skippedAmbiguous  int
	skippedNoOwner    int
	skippedSelf       int
	// skippedMalformedFile counts "file" facts whose outer envelope failed the
	// codegraph decode seam (a missing repo_id or relative_path, or a
	// non-object parsed_file_data) — visible operator signal for the
	// accuracy hole issue #4749 closes: before typed decode, such a fact
	// silently contributed no edges with no distinguishing counter from a
	// file that legitimately has no imports.
	skippedMalformedFile int
}

// classifyCodeImportEdges tallies the per-import outcome over the same file
// envelopes BuildCodeImportRepoDependencyIntents consumes, so the telemetry skip
// reasons stay in lockstep with the edges actually built. "considered" counts
// every non-empty import source seen; the skip buckets are mutually exclusive
// per import. A resolved owner that is not a self-reference contributes to
// neither skip bucket (it becomes an edge).
func classifyCodeImportEdges(input CodeImportRepoDependencyInput) codeImportEdgeCounts {
	var counts codeImportEdgeCounts
	for _, envelope := range input.FileEnvelopes {
		if envelope.FactKind != factload.FactKindFile {
			continue
		}
		file, ok := decodeCodegraphFileImportIdentity(envelope)
		if !ok {
			counts.skippedMalformedFile++
			continue
		}
		consumerRepoID := file.repoID
		for _, entry := range payloadcore.MapSlice(file.imports) {
			source := codeImportEntrySource(entry)
			if source == "" {
				continue
			}
			counts.considered++
			ecosystem, coordinate := normalizeImportSource(source, file.language)
			if ecosystem == "" || coordinate == "" {
				counts.skippedRelative++
				continue
			}
			ownerRepoID, status := input.Owners.lookupStatus(ecosystem, coordinate)
			switch status {
			case codeImportLookupAmbiguous:
				counts.skippedAmbiguous++
			case codeImportLookupNoOwner:
				if input.Owners.empty() {
					counts.skippedUnresolved++
				} else {
					counts.skippedNoOwner++
				}
			case codeImportLookupResolved:
				if ownerRepoID == consumerRepoID {
					counts.skippedSelf++
				}
			}
		}
	}
	return counts
}

// buildCodeImportOwnerIndex builds the (ecosystem, name) -> owning-repository
// index from package-registry identity facts and the exact/derived ownership and
// publication decisions. It reuses extractPackageRegistryIdentities and
// resolvePackageOwners so the join key and owner admission match issue #3598
// exactly; no new ownership invariant is asserted.
//
// A consumption key that resolves to more than one distinct owning repository is
// recorded as ambiguous and excluded from byKey, so a later lookup returns no
// owner rather than picking one arbitrarily.
func buildCodeImportOwnerIndex(
	envelopes []facts.Envelope,
	ownership []correlation.PackageSourceDecision,
	publication []correlation.PackagePublicationDecision,
) codeImportOwnerIndex {
	ownersByPackageID := correlation.ResolvePackageOwners(ownership, publication)
	if len(ownersByPackageID) == 0 {
		return codeImportOwnerIndex{}
	}

	byKey := make(map[string]string)
	ambiguous := make(map[string]struct{})
	for _, identity := range correlation.ExtractPackageRegistryIdentities(envelopes) {
		owner, ok := ownersByPackageID[strings.TrimSpace(identity.PackageID)]
		if !ok || owner.RepoID == "" {
			continue
		}
		for _, name := range identity.Names {
			for _, key := range correlation.PackageConsumptionKeys(identity.Ecosystem, name) {
				if _, bad := ambiguous[key]; bad {
					continue
				}
				existing, seen := byKey[key]
				if seen && existing != owner.RepoID {
					// Same coordinate, two different owners: ambiguous, drop it.
					delete(byKey, key)
					ambiguous[key] = struct{}{}
					continue
				}
				byKey[key] = owner.RepoID
			}
		}
	}
	return codeImportOwnerIndex{byKey: byKey, ambiguous: ambiguous}
}

// mergeManifestOwnersIntoCodeImportIndex folds unambiguous in-tree manifest
// package owners into the code-import owner index so source-code imports
// resolve even without an external package-registry collector (issue #12707).
// Any multi-repo collision — either within manifests or between a registry
// owner and a manifest owner — marks the key ambiguous and fails closed.
func mergeManifestOwnersIntoCodeImportIndex(
	base codeImportOwnerIndex,
	manifestOwners manifestdep.OwnerIndex,
) codeImportOwnerIndex {
	if manifestOwners.Empty() {
		return base
	}
	byKey := make(map[string]string, len(base.byKey))
	for k, v := range base.byKey {
		byKey[k] = v
	}
	ambiguous := make(map[string]struct{}, len(base.ambiguous))
	for k := range base.ambiguous {
		ambiguous[k] = struct{}{}
	}
	for _, ambKey := range manifestOwners.AmbiguousKeys() {
		for _, key := range correlation.PackageConsumptionKeys(ambKey.Ecosystem, ambKey.PackageName) {
			delete(byKey, key)
			ambiguous[key] = struct{}{}
		}
	}
	for _, entry := range manifestOwners.UniqueOwners() {
		for _, key := range correlation.PackageConsumptionKeys(entry.Ecosystem, entry.PackageName) {
			if _, bad := ambiguous[key]; bad {
				continue
			}
			if existing, seen := byKey[key]; seen && existing != entry.RepoID {
				delete(byKey, key)
				ambiguous[key] = struct{}{}
				continue
			}
			byKey[key] = entry.RepoID
		}
	}
	return codeImportOwnerIndex{byKey: byKey, ambiguous: ambiguous}
}
