// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationships

import (
	"path"
	"strings"

	"github.com/eshu-hq/eshu-sdk/factschema"
	codegraphv1 "github.com/eshu-hq/eshu-sdk/factschema/codegraph/v1"
)

// discoverKustomizeDocumentEvidence extracts DEPLOYS_FROM evidence from one
// parsed Kustomize YAML document for resources, helmCharts, and images fields.
// commitSHA is forwarded from the fact envelope's commit_sha payload field and
// stored in Details so Canonical() can project a typed version pin. An empty
// string degrades safely — no fabricated citation is emitted.
func discoverKustomizeDocumentEvidence(
	sourceRepoID, filePath string,
	document map[string]any,
	matcher *catalogMatcher,
	seen map[evidenceKey]struct{},
	commitSHA string,
) []EvidenceFact {
	extra := mergeCommitSHA(nil, commitSHA)

	var evidence []EvidenceFact

	appendValues := func(values []string, kind EvidenceKind, confidence float64, rationale string) {
		for _, value := range values {
			evidence = append(evidence, matchCatalogScoped(
				sourceRepoID, value, filePath,
				kind, RelDeploysFrom, confidence, rationale,
				"kustomize", matcher, seen, extra,
			)...)
		}
	}

	appendValues(withoutSameRepoKustomizeRefs(withoutLocalManifestFiles(kustomizeResourceStrings(document))), EvidenceKindKustomizeResource,
		DefaultConfidenceRegistry.ConfidenceFor(EvidenceKindKustomizeResource),
		"Kustomize resources source deployment config from the target repository")
	appendValues(kustomizeHelmStrings(document), EvidenceKindKustomizeHelmChart,
		DefaultConfidenceRegistry.ConfidenceFor(EvidenceKindKustomizeHelmChart),
		"Kustomize Helm configuration deploys from the target repository")
	appendValues(kustomizeImageStrings(document), EvidenceKindKustomizeImage,
		DefaultConfidenceRegistry.ConfidenceFor(EvidenceKindKustomizeImage),
		"Kustomize image configuration deploys artifacts from the target repository")

	return evidence
}

// kustomizeResourceStrings gathers `bases` as well as `resources` and
// `components`. The legacy `bases:` key was not walked at all, so a target
// written there — remote or not — produced no evidence on this path, while the
// same target under `resources:` did.
//
// This keeps the raw read and the structured read (discoverStructuredKustomizeEvidence,
// which reads the parser's bases and resource_refs together) producing the same
// set. They both run: the collector emits a content fact and a file fact for one
// file, and only the file fact carries parsed_file_data, so the content fact
// still takes this path. Two extractions of one file that disagree do not
// conflict — they union, and the graph shows the wider answer with nothing
// reporting why (#5609).
func kustomizeResourceStrings(document map[string]any) []string {
	return gatherStrings(document, "resources", "components", "bases")
}

func kustomizeHelmStrings(document map[string]any) []string {
	return gatherObjectStrings(document, "helmCharts", "name", "repo", "releaseName")
}

func kustomizeImageStrings(document map[string]any) []string {
	return gatherObjectStrings(document, "images", "name", "newName")
}

func gatherStrings(document map[string]any, keys ...string) []string {
	var result []string
	for _, key := range keys {
		for _, item := range sliceValue(document[key]) {
			if value := stringValue(item); value != "" {
				result = append(result, value)
			}
		}
	}
	return uniqueStrings(result)
}

func gatherObjectStrings(document map[string]any, listKey string, fieldKeys ...string) []string {
	var result []string
	for _, item := range sliceValue(document[listKey]) {
		entry, ok := item.(map[string]any)
		if !ok {
			continue
		}
		for _, key := range fieldKeys {
			if value := stringValue(entry[key]); value != "" {
				result = append(result, value)
			}
		}
	}
	return uniqueStrings(result)
}

// isLocalManifestFileRef reports whether a Kustomize resource entry names a
// manifest file inside the overlay's own repository (`s3.yaml`,
// `./install.yaml`, `overlays/report.yaml`). Such a path cannot reach another
// repository, but the catalog matcher strips a trailing `.yaml`, so
// `s3.yaml` would otherwise tokenize to a repository named `s3` (issue #12696).
//
// The guard is deliberately narrow so it cannot drop real cross-repo refs:
//   - only `.yaml`, `.yml`, and `.json` suffixes qualify, so this guard alone
//     does not drop a local directory base such as `./base` (issue #12708's
//     separate same-repo ref filter drops explicit `./` refs);
//   - a URL scheme, scp-style `host:path`, or `@` disqualifies the entry, and so
//     does any `..` segment left after `path.Clean`, so a path that escapes the
//     repository (`../payments-service/base.yaml`, `a/../../b.yaml`) and remote
//     refs still match, while an internal fold that stays inside the repository
//     (`overlays/../s3.yaml`, `./overlays/../install.yaml`) is local;
//   - a multi-segment path qualifies only when its first segment has no dot, so
//     a host-style remote such as `github.com/acme/repo/deploy.yaml` still
//     matches while `overlays/report.yaml` does not.
func isLocalManifestFileRef(ref string) bool {
	ref = strings.TrimSpace(ref)
	lower := strings.ToLower(ref)
	if !strings.HasSuffix(lower, ".yaml") &&
		!strings.HasSuffix(lower, ".yml") &&
		!strings.HasSuffix(lower, ".json") {
		return false
	}
	if strings.ContainsAny(ref, ":@?") {
		return false
	}
	segments := strings.Split(path.Clean(ref), "/")
	for _, segment := range segments {
		if segment == ".." {
			return false
		}
	}
	return len(segments) == 1 || !strings.Contains(segments[0], ".")
}

// withoutLocalManifestFiles drops same-repo manifest file entries from a
// Kustomize resource list before catalog matching. Shared by the raw
// document path and the structured parsed_file_data path so both agree.
func withoutLocalManifestFiles(refs []string) []string {
	kept := make([]string, 0, len(refs))
	for _, ref := range refs {
		if !isLocalManifestFileRef(ref) {
			kept = append(kept, ref)
		}
	}
	return kept
}

// discoverStructuredKustomizeEvidence extracts DEPLOYS_FROM evidence from the
// parser's kustomize_overlays bucket, the same bucket that materializes the
// KustomizeOverlay node.
//
// This replaces a second, independent parse of the same file. Kustomize was
// the one source #5445 slice 1 could not type, because it had no
// parsed_file_data read site to convert — evidence discovery re-parsed the raw
// YAML and read `resources`, `helmCharts`, and `images` off the document, while
// the parser separately produced a richer structured bucket (#5609).
//
// It reads Bases and ResourceRefs TOGETHER, and the union is the whole point.
// An earlier version of this function read only ResourceRefs, on the reasoning
// that a same-repo-shaped path cannot be a deployment source. That reasoning
// is wrong for parent refs, and Eshu's confidence calibration corpus is where
// it shows: `resources: [../payments-service/base]` is a golden positive at
// 0.90 — a sibling directory naming another repository's config. Reading
// ResourceRefs alone would have dropped that positive. Issue #12708 drops
// only explicit `./` and `/` same-repo refs (withoutSameRepoKustomizeRefs),
// which cannot name another repository, before scoped matching.
//
// Measured against the raw path it replaces, the union carries every value the
// raw read produced plus the entries under the legacy `bases:` key, which
// `gatherStrings(document, "resources", "components")` never walked at all.
//
// commitSHA is forwarded from the fact envelope's commit_sha payload field and
// stored in Details so Canonical() can project a typed version pin. An empty
// string degrades safely — no fabricated citation is emitted.
func discoverStructuredKustomizeEvidence(
	sourceRepoID, filePath, commitSHA string,
	parsedFileData map[string]any,
	decoded *decodedStructuredBuckets,
	matcher *catalogMatcher,
	seen map[evidenceKey]struct{},
) []EvidenceFact {
	var overlays []codegraphv1.KustomizeOverlay
	if decoded != nil {
		overlays = decoded.kustomizeOverlays
	} else {
		var err error
		overlays, err = factschema.DecodeParsedFileDataKustomizeOverlays(parsedFileData)
		if err != nil {
			return nil
		}
	}
	if len(overlays) == 0 {
		return nil
	}

	extra := mergeCommitSHA(nil, commitSHA)
	var evidence []EvidenceFact

	appendValues := func(values []string, kind EvidenceKind, rationale string) {
		for _, value := range values {
			evidence = append(evidence, matchCatalogScoped(
				sourceRepoID, value, filePath,
				kind, RelDeploysFrom, DefaultConfidenceRegistry.ConfidenceFor(kind), rationale,
				"kustomize", matcher, seen, extra,
			)...)
		}
	}

	for _, overlay := range overlays {
		resources := make([]string, 0, len(overlay.ResourceRefs)+len(overlay.Bases))
		resources = append(resources, overlay.ResourceRefs...)
		resources = append(resources, overlay.Bases...)
		appendValues(withoutSameRepoKustomizeRefs(withoutLocalManifestFiles(resources)), EvidenceKindKustomizeResource,
			"Kustomize resources source deployment config from the target repository")
		appendValues(overlay.HelmRefs, EvidenceKindKustomizeHelmChart,
			"Kustomize Helm configuration deploys from the target repository")
		appendValues(overlay.ImageRefs, EvidenceKindKustomizeImage,
			"Kustomize image configuration deploys artifacts from the target repository")
	}

	return evidence
}
