// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package payloadusage

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"sort"
	"strings"

	packcontract "github.com/eshu-hq/eshu/go/tools/internal/correlation/pack/contract"
)

// MarshalIndent renders m as indented JSON, terminated by a trailing
// newline, in the exact shape both the CLI's generate mode and this
// package's own idempotency test use. The manifest is NOT a committed
// artifact — the gate recomputes it fresh each run (see README.md's design
// note) — but generate mode can still write it to a file for inspection.
// Keeping one encoding call in the library (rather than duplicating
// json.MarshalIndent at each call site) guarantees the CLI's -out output and
// the idempotency test's byte-comparison agree on formatting.
func MarshalIndent(m Manifest) (string, error) {
	encoded, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return "", fmt.Errorf("payloadusage: encode manifest: %w", err)
	}
	return string(encoded) + "\n", nil
}

// resolveDecodeFiles returns the set of reducer decode-seam files to parse.
// When DecodeFiles is already set it is returned as-is; when only DecodeFile is
// set (the CLI -decode-file override or the ResolvePaths legacy default) that
// one file is used; otherwise it walks ReducerDir (at any depth, see
// globFilesRecursive) for every factschema_decode*.go file so a family whose
// wrappers live in a split file — including one relocated into a
// subdirectory — is covered. An empty result is an error rather than a
// silent zero-seam manifest.
func resolveDecodeFiles(p Paths) ([]string, error) {
	if len(p.DecodeFiles) > 0 {
		return p.DecodeFiles, nil
	}
	if strings.TrimSpace(p.DecodeFile) != "" {
		return []string{p.DecodeFile}, nil
	}
	pattern := filepath.Join(p.ReducerDir, decodeSeamFileNamePattern)
	matches, err := globFilesRecursive(p.ReducerDir, decodeSeamFileNamePattern)
	if err != nil {
		return nil, fmt.Errorf("payloadusage: glob decode seam files %s: %w", pattern, err)
	}
	// Exclude _test.go files: the glob pattern would otherwise match a
	// factschema_decode*_test.go if one were added, and a test-only helper is
	// not a production seam.
	files := matches[:0]
	for _, m := range matches {
		if strings.HasSuffix(m, "_test.go") {
			continue
		}
		files = append(files, m)
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("payloadusage: no decode seam files matched %s", pattern)
	}
	sort.Strings(files)
	return files, nil
}

// resolveProjectorDecodeFiles returns the set of projector decode-seam files to
// parse. When ProjectorDecodeFiles is already set it is returned as-is;
// otherwise it globs every factschema_decode*.go under ProjectorDir so a
// projector family whose wrappers live in a split file is covered, mirroring
// resolveDecodeFiles for the reducer. Unlike the reducer glob, an EMPTY match is
// NOT an error: the projector has exactly one typed family today (oci_registry),
// so a repo checkout with no projector decode seam is a valid intermediate
// state, not a fail-closed misconfiguration. The reducer glob remains
// fail-closed because the reducer always has at least the AWS decode seam.
func resolveProjectorDecodeFiles(p Paths) ([]string, error) {
	if len(p.ProjectorDecodeFiles) > 0 {
		return p.ProjectorDecodeFiles, nil
	}
	legacy, err := resolveOptionalDecodeFiles("projector", p.ProjectorDir, nil)
	if err != nil {
		return nil, err
	}
	// Since #6781 the projector's typed decode seams live in their own package,
	// go/internal/projector/decode, where the whole package IS the seam and a
	// factschema_decode_* filename would repeat the directory name (the
	// filename-stutter gate rejects that). Glob it whole. This is additive so a
	// checkout that still carries root factschema_decode*.go files keeps working.
	// Getting this wrong is silent: the projector glob deliberately tolerates an
	// empty match, so a stale pattern drops kinds from the manifest instead of
	// failing closed.
	pkg, err := resolveOptionalDecodeFilesPattern("projector decode package",
		filepath.Join(p.ProjectorDir, "decode"), "*.go")
	if err != nil {
		return nil, err
	}
	merged := append(legacy, pkg...)
	sort.Strings(merged)
	return merged, nil
}

// resolveQueryDecodeFiles returns the set of query-layer decode-seam files to
// parse. When QueryDecodeFiles is already set it is returned as-is; otherwise it
// globs every factschema_decode*.go under QueryDir so a query family whose
// wrappers live in a split file is covered, mirroring resolveProjectorDecodeFiles.
// Like the projector glob (and unlike the reducer's fail-closed glob), an EMPTY
// match is NOT an error: the query read model has exactly one typed family today
// (work_item), so a repo checkout with no query decode seam is a valid
// intermediate state rather than a fail-closed misconfiguration.
func resolveQueryDecodeFiles(p Paths) ([]string, error) {
	return resolveOptionalDecodeFiles("query", p.QueryDir, p.QueryDecodeFiles)
}

// resolveOptionalDecodeFilesPattern is resolveOptionalDecodeFiles with the
// filename pattern supplied by the caller, for a directory whose seam files do
// not carry the factschema_decode* prefix. Like the projector glob it treats an
// empty match as valid rather than fail-closed.
func resolveOptionalDecodeFilesPattern(label string, dir string, pattern string) ([]string, error) {
	matches, err := globFilesRecursive(dir, pattern)
	if err != nil {
		return nil, fmt.Errorf("payloadusage: glob %s decode seam files %s: %w", label, filepath.Join(dir, pattern), err)
	}
	files := matches[:0]
	for _, m := range matches {
		if strings.HasSuffix(m, "_test.go") {
			continue
		}
		files = append(files, m)
	}
	sort.Strings(files)
	return files, nil
}

// resolveOptionalDecodeFiles walks dir (at any depth, see globFilesRecursive)
// for every factschema_decode*.go file, excluding test files, for pipeline
// surfaces whose typed coverage is allowed to be empty during incremental
// migration. explicit, when non-empty, is returned as-is so tests and
// callers can pin fixture files.
func resolveOptionalDecodeFiles(label string, dir string, explicit []string) ([]string, error) {
	if len(explicit) > 0 {
		return explicit, nil
	}
	pattern := filepath.Join(dir, decodeSeamFileNamePattern)
	matches, err := globFilesRecursive(dir, decodeSeamFileNamePattern)
	if err != nil {
		return nil, fmt.Errorf("payloadusage: glob %s decode seam files %s: %w", label, pattern, err)
	}
	files := matches[:0]
	for _, m := range matches {
		if strings.HasSuffix(m, "_test.go") {
			continue
		}
		files = append(files, m)
	}
	sort.Strings(files)
	return files, nil
}

func resolveLoaderDecodeFiles(p Paths) ([]string, error) {
	return resolveOptionalDecodeFiles("loader", p.LoaderDir, p.LoaderDecodeFiles)
}

func resolveRelationshipsDecodeFiles(p Paths) ([]string, error) {
	return resolveOptionalDecodeFiles("relationships", p.RelationshipsDir, p.RelationshipsDecodeFiles)
}

func resolveReplayDecodeFiles(p Paths) ([]string, error) {
	return resolveOptionalDecodeFiles("replay", p.ReplayDir, p.ReplayDecodeFiles)
}

// parseDecodeSeamsFiles parses every file in files and returns the merged seam
// set, sorted by FuncName. A function name appearing in more than one file is a
// programming error (each decode<Kind> wrapper is defined once), reported rather
// than silently deduplicated so a copy-paste across split files is caught.
func parseDecodeSeamsFiles(files []string) ([]DecodeSeam, error) {
	seen := map[string]string{} // FuncName -> file it was first seen in
	var merged []DecodeSeam
	for _, file := range files {
		seams, err := ParseDecodeSeams(file)
		if err != nil {
			return nil, err
		}
		for _, s := range seams {
			if prior, dup := seen[s.FuncName]; dup {
				return nil, fmt.Errorf(
					"payloadusage: decode seam %s defined in both %s and %s; each decode<Kind> wrapper must be defined once",
					s.FuncName, prior, file,
				)
			}
			seen[s.FuncName] = file
			merged = append(merged, s)
		}
	}
	sort.Slice(merged, func(i, j int) bool { return merged[i].FuncName < merged[j].FuncName })
	return merged, nil
}

// mergeSeams returns the union of two decode-seam sets, sorted by FuncName. A
// decode function is defined in exactly one directory (the reducer's registry
// index uses a distinct *ForIndex name that is not a seam, so it never collides
// with a projector seam), so a same-FuncName appearing in both is a real
// duplication bug the caller should never produce; when it happens the later
// (projector) entry wins deterministically after the sort, and the collision is
// harmless because both would map the same fact kind to the same struct. The
// merged set is what the manifest is derived from across both pipeline stages.
func mergeSeams(a, b []DecodeSeam) []DecodeSeam {
	byName := make(map[string]DecodeSeam, len(a)+len(b))
	for _, s := range a {
		byName[s.FuncName] = s
	}
	for _, s := range b {
		byName[s.FuncName] = s
	}
	merged := make([]DecodeSeam, 0, len(byName))
	for _, s := range byName {
		merged = append(merged, s)
	}
	sort.Slice(merged, func(i, j int) bool { return merged[i].FuncName < merged[j].FuncName })
	return merged
}

// mergeUsage returns the union of two decode-func -> field-usage maps (reducer
// and projector), concatenating the usage slices for a decode func that both
// stages read (a fact kind decoded in both pipeline stages, e.g. an oci kind the
// projector projects and the reducer correlates), then re-sorting each merged
// slice by (File, GoFieldName) so the manifest stays deterministic regardless of
// scan order.
func mergeUsage(a, b map[string][]FieldUsage) map[string][]FieldUsage {
	merged := make(map[string][]FieldUsage, len(a)+len(b))
	for fn, uses := range a {
		merged[fn] = append(merged[fn], uses...)
	}
	for fn, uses := range b {
		merged[fn] = append(merged[fn], uses...)
	}
	for fn := range merged {
		sort.Slice(merged[fn], func(i, j int) bool {
			x, y := merged[fn][i], merged[fn][j]
			if x.File != y.File {
				return x.File < y.File
			}
			return x.GoFieldName < y.GoFieldName
		})
	}
	return merged
}

func mergeUsageSets(sets ...map[string][]FieldUsage) map[string][]FieldUsage {
	merged := map[string][]FieldUsage{}
	for _, set := range sets {
		merged = mergeUsage(merged, set)
	}
	return merged
}

// parseAllStructShapes parses every typed-struct directory a migrated family
// declares (aws/v1, iam/v1, ... workitem/v1) and returns their union keyed by
// qualified struct name, the shape lookup BuildManifest joins each decode seam
// against. A data-driven family list (rather than one repeated 3-line
// parse-and-merge block per family) keeps this proportional to the number of
// typed families as new ones are added. Any family's parse error is returned
// as a startup-time configuration error, not silently skipped.
func parseAllStructShapes(resolved Paths) (map[string]StructShape, error) {
	families := []struct{ dir, alias string }{
		{resolved.AWSStructDir, "awsv1"},
		{resolved.IAMStructDir, "iamv1"},
		{resolved.IncidentStructDir, "incidentv1"},
		{resolved.GCPStructDir, "gcpv1"},
		{resolved.AzureStructDir, "azurev1"},
		{resolved.KubernetesLiveStructDir, "kuberneteslivev1"},
		{resolved.OCIRegistryStructDir, "ociregistryv1"},
		{resolved.TerraformStateStructDir, "tfstatev1"},
		{resolved.PackageRegistryStructDir, "packageregistryv1"},
		{resolved.SBOMStructDir, "sbomv1"},
		{resolved.VulnerabilityStructDir, "vulnerabilityv1"},
		{resolved.CICDRunStructDir, "cicdrunv1"},
		{resolved.SecretsIAMStructDir, "secretsiamv1"},
		{resolved.WorkItemStructDir, "workitemv1"},
		{resolved.SecurityAlertStructDir, "securityalertv1"},
		{resolved.ObservabilityStructDir, "observabilityv1"},
		{resolved.DocumentationStructDir, "documentationv1"},
		{resolved.CodegraphStructDir, "codegraphv1"},
		{resolved.CodedataflowStructDir, "codedataflowv1"},
		{resolved.ServiceCatalogStructDir, "servicecatalogv1"},
		{resolved.ReducerDerivedStructDir, "reducerderivedv1"},
		{resolved.CodeownersStructDir, "codeownersv1"},
		{resolved.SubmoduleStructDir, "submodulev1"},
		{resolved.RuntimeDeclarationStructDir, "runtimedeclarationv1"},
		{resolved.ScannerWorkerStructDir, "scannerworkerv1"},
		{resolved.CloudflareStructDir, "cloudflarev1"},
		{resolved.SecurityFindingStructDir, "securityfindingv1"},
	}
	shapes := make(map[string]StructShape)
	for _, family := range families {
		parsed, err := ParseStructShapes(family.dir, family.alias)
		if err != nil {
			return nil, err
		}
		maps.Copy(shapes, parsed)
	}
	return shapes, nil
}

// resolveAllDecodeSeams resolves and merges the decode-seam set across every
// surface Load scans -- reducer, projector, query, loader, relationships,
// replay -- applying the same root-forwarder resolution Load applies to
// reducer seams before the cross-stage merge. Load and this package's own
// qualifier-drift test (qualifier_drift_test.go) both call this single
// path, so a seam that exists only in a non-reducer surface is not invisible
// to the test the way a hand-rolled, reducer-only re-derivation would leave
// it (#6382 review finding 1).
func resolveAllDecodeSeams(resolved Paths) ([]DecodeSeam, RootForwarders, error) {
	decodeFiles, err := resolveDecodeFiles(resolved)
	if err != nil {
		return nil, nil, err
	}
	reducerSeams, err := parseDecodeSeamsFiles(decodeFiles)
	if err != nil {
		return nil, nil, err
	}
	if len(reducerSeams) == 0 {
		return nil, nil, fmt.Errorf("payloadusage: no decode seams found in %s", strings.Join(decodeFiles, ", "))
	}

	// A decode seam relocated into a subpackage (e.g.
	// go/internal/reducer/facts/schema, issue #6061) is parsed above under its
	// exported name (e.g. "DecodeAWSResource"). The reducer root's own
	// compatibility forwarders keep handler call sites on the original
	// lowercase name (e.g. "decodeAWSResource"); resolve every seam back to
	// that root identity before it is used for cross-stage merging or usage
	// attribution, or both break silently (#6383).
	rootForwarders, err := ParseRootForwarders(resolved.ReducerDir)
	if err != nil {
		return nil, nil, err
	}
	reducerSeams = ResolveForwardedSeams(reducerSeams, rootForwarders)

	// The projector is the primary graph-identity producer for the oci_registry
	// family: its canonical extractor decodes through the same github.com/eshu-hq/eshu-sdk/factschema
	// seam the reducer uses. Parse its decode-seam files and merge them so the
	// manifest gate covers projector decode sites too. An empty projector seam
	// set is valid (only oci_registry is typed in the projector today).
	projectorDecodeFiles, err := resolveProjectorDecodeFiles(resolved)
	if err != nil {
		return nil, nil, err
	}
	projectorSeams, err := parseDecodeSeamsFiles(projectorDecodeFiles)
	if err != nil {
		return nil, nil, err
	}

	seams := mergeSeams(reducerSeams, projectorSeams)
	for _, group := range []struct {
		name  string
		files func(Paths) ([]string, error)
	}{
		{"query", resolveQueryDecodeFiles},
		{"loader", resolveLoaderDecodeFiles},
		{"relationships", resolveRelationshipsDecodeFiles},
		{"replay", resolveReplayDecodeFiles},
	} {
		files, resolveErr := group.files(resolved)
		if resolveErr != nil {
			return nil, nil, resolveErr
		}
		groupSeams, parseErr := parseDecodeSeamsFiles(files)
		if parseErr != nil {
			return nil, nil, fmt.Errorf("payloadusage: parse %s decode seams: %w", group.name, parseErr)
		}
		seams = mergeSeams(seams, groupSeams)
	}

	return seams, rootForwarders, nil
}

// Load runs the full derivation pipeline against p (auto-resolving empty
// fields via ResolvePaths): parse the reducer and projector decode seams, parse
// the aws/v1, iam/v1, incident/v1, gcp/v1, azure/v1, kuberneteslive/v1,
// ociregistry/v1, terraformstate/v1, packageregistry/v1, sbom/v1,
// vulnerability/v1, cicdrun/v1, secretsiam/v1, workitem/v1,
// documentation/v1, codegraph/v1, codedataflow/v1, and servicecatalog/v1 typed
// shapes, scan the reducer and projector directories' files for field usage,
// and join the three into a Manifest.
//
// It returns an error if any seam's fact kind has no schema-file mapping
// (UnmappedSeamFactKinds) or if any seam's struct type was not found in the
// parsed shapes (a wiring gap between DecodeSeam and the struct dirs the
// caller supplied) — both are startup-time configuration errors, not gate
// findings, so they fail loudly rather than silently shrinking the manifest.
func Load(p Paths) (Manifest, error) {
	resolved, err := resolveFactschemaPaths(ResolvePaths(p), nil)
	if err != nil {
		return Manifest{}, err
	}
	seams, rootForwarders, err := resolveAllDecodeSeams(resolved)
	if err != nil {
		return Manifest{}, err
	}
	if missing := UnmappedSeamFactKinds(seams); len(missing) > 0 {
		return Manifest{}, fmt.Errorf(
			"payloadusage: %d decode seam(s) have no schema-file mapping in factKindSchemaFile: %s — add the mapping before this kind can be gated",
			len(missing), JoinSorted(missing),
		)
	}
	shapes, err := parseAllStructShapes(resolved)
	if err != nil {
		return Manifest{}, err
	}
	scanDirs := decodeScanDirs(resolved)
	usages := make([]map[string][]FieldUsage, 0, len(scanDirs))
	for _, dir := range scanDirs {
		dirUsage, scanErr := ScanDecodeUsage(dir, seams, rootForwarders, KnownDecodeQualifiers)
		if scanErr != nil {
			return Manifest{}, scanErr
		}
		usages = append(usages, dirUsage)
	}
	usage := mergeUsageSets(usages...)
	mergedSeams, mergedUsage := mergeSeamsByIdentity(seams, usage)
	manifest := BuildManifest(mergedSeams, shapes, mergedUsage)
	if err := verifyEverySeamProduced(seams, manifest); err != nil {
		return Manifest{}, err
	}
	return manifest, nil
}

// verifyEverySeamProduced fails loudly when a discovered DecodeSeam's
// QualifiedStruct has no entry in the parsed struct shapes (e.g. a decode
// function was added but its struct lives in a directory Load was not told
// to parse). Without this check BuildManifest's silent skip would let a
// newly migrated kind vanish from the manifest without any signal.
//
// seams is the RAW, pre-mergeSeamsByIdentity list, so more than one seam can
// legitimately share one manifest entry (see mergeSeamsByIdentity). Coverage
// is therefore checked by seamIdentity (fact kind + qualified struct), not by
// exact FuncName: a seam whose FuncName lost the identity-merge tie-break is
// still "produced" through the surviving representative entry, and checking
// FuncName directly against manifest.Kinds would flag it as missing even
// though its usage was folded into that entry.
func verifyEverySeamProduced(seams []DecodeSeam, manifest Manifest) error {
	produced := make(map[seamIdentity]struct{}, len(manifest.Kinds))
	for _, k := range manifest.Kinds {
		produced[seamIdentity{factKind: k.FactKind, qualifiedStruct: k.StructType}] = struct{}{}
	}
	var missing []string
	for _, s := range seams {
		id := seamIdentity{factKind: s.FactKindConst, qualifiedStruct: s.QualifiedStruct()}
		if _, ok := produced[id]; !ok {
			missing = append(missing, fmt.Sprintf("%s (struct %s)", s.FuncName, s.QualifiedStruct()))
		}
	}
	if len(missing) > 0 {
		sort.Strings(missing)
		return fmt.Errorf(
			"payloadusage: %d decode seam(s) produced no manifest entry, likely because their struct dir was not parsed: %s",
			len(missing), strings.Join(missing, ", "),
		)
	}
	return nil
}

// Gate runs Load against p and compares every used field against the
// declared JSON Schema field set at p's (resolved) SchemaDir, returning the
// violations found. An empty result means every reducer handler reads only
// fields its fact kind's schema declares.
func Gate(p Paths) (Manifest, []Violation, error) {
	resolved, err := resolveFactschemaPaths(ResolvePaths(p), nil)
	if err != nil {
		return Manifest{}, nil, err
	}
	manifest, err := Load(resolved)
	if err != nil {
		return Manifest{}, nil, err
	}
	rawAccesses, err := CheckRawPayloadConvention(DefaultRawPayloadConfig(resolved))
	if err != nil {
		return Manifest{}, nil, err
	}
	if len(rawAccesses) > 0 {
		return Manifest{}, nil, RawPayloadError(rawAccesses)
	}
	declared, err := LoadDeclaredFieldsFromSchemas(resolved.SchemaDir)
	if err != nil {
		return Manifest{}, nil, err
	}
	violations := CheckManifest(manifest, declared)
	packViolations, err := checkCorrelationPacks(resolved)
	if err != nil {
		return Manifest{}, nil, err
	}
	violations = append(violations, packViolations...)
	return manifest, violations, nil
}

// checkCorrelationPacks statically validates bundled correlation-pack/v1 YAML
// packs under resolved.PacksDir (or the default bundled directory when empty)
// against the fact-kind registry, checked-in eshu-sdk/factschema JSON Schemas,
// graph labels/identity-key groups, edge types, and truth-ceiling rules.
func checkCorrelationPacks(resolved Paths) ([]Violation, error) {
	packs, err := packcontract.DiscoverPacks(resolved.RepoRoot, resolved.PacksDir)
	if err != nil {
		return nil, fmt.Errorf("payloadusage: %w", err)
	}
	if len(packs) == 0 {
		return nil, nil
	}
	var factKinds map[string]packcontract.FactKindInfo
	registryPath := filepath.Join(resolved.RepoRoot, "specs", "fact-kind-registry.v1.yaml")
	if info, statErr := os.Stat(registryPath); statErr == nil && !info.IsDir() {
		factKinds, err = packcontract.LoadRegistryYAML(registryPath)
		if err != nil {
			return nil, fmt.Errorf("payloadusage: %w", err)
		}
	} else {
		factKinds = packcontract.RegistryFromFacts()
	}
	rawViolations, err := packcontract.ValidatePacks(packs, packcontract.ValidateOptions{
		FactKinds: factKinds,
		SchemaDir: resolved.SchemaDir,
	})
	if err != nil {
		return nil, fmt.Errorf("payloadusage: %w", err)
	}
	out := make([]Violation, 0, len(rawViolations))
	for _, v := range rawViolations {
		out = append(out, Violation{
			FactKind:    v.Kind,
			DecodeFunc:  "correlation-pack/v1",
			File:        v.PackPath,
			GoFieldName: v.Location,
			Detail:      v.String(),
		})
	}
	return out, nil
}
