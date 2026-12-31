// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package payloadusage

import (
	"path/filepath"
	"strings"
)

// Paths locates every filesystem input the manifest derivation reads. Every
// field defaults relative to RepoRoot when left empty; see ResolvePaths.
type Paths struct {
	// RepoRoot is the repository root used to resolve every other empty
	// field. Defaults to "." when empty.
	RepoRoot string
	// ReducerDir is go/internal/reducer — both the source of the decode
	// seam files (DecodeFiles) and the handler files ScanDecodeUsage walks.
	ReducerDir string
	// DecodeFile, when set, restricts seam parsing to that single file. It is
	// the CLI's -decode-file override; leaving it empty is the normal path and
	// lets DecodeFiles resolve to the per-family glob below. It is retained for
	// backward compatibility with callers that pin one file.
	DecodeFile string
	// DecodeFiles is the set of reducer decode-seam files ParseDecodeSeams
	// reads. Families split their decode wrappers into per-family files
	// (factschema_decode.go, factschema_decode_incident.go, ...) as the
	// 500-line cap forces a split, so the seam source is a GLOB, not a single
	// file. When empty, resolveDecodeFiles (called from Load) fills it from
	// DecodeFile (if set) or by walking ReducerDir at any depth for every
	// factschema_decode*.go file (globFilesRecursive in load.go). A gate that
	// read only the single top-level factschema_decode.go would silently
	// miss a family whose wrappers live in a split file — the false-green
	// this walk closes; walking recursively (not filepath.Glob's
	// single-directory match, #6055) additionally covers a split file that
	// has moved into a subdirectory.
	DecodeFiles []string
	// SchemaDir is github.com/eshu-hq/eshu-sdk/factschema/schema, the checked-in JSON Schemas
	// LoadDeclaredFieldsFromSchemas reads.
	SchemaDir string
	// AWSStructDir is github.com/eshu-hq/eshu-sdk/factschema/aws/v1.
	AWSStructDir string
	// IAMStructDir is github.com/eshu-hq/eshu-sdk/factschema/iam/v1.
	IAMStructDir string
	// IncidentStructDir is github.com/eshu-hq/eshu-sdk/factschema/incident/v1.
	IncidentStructDir string
	// GCPStructDir is github.com/eshu-hq/eshu-sdk/factschema/gcp/v1.
	GCPStructDir string
	// AzureStructDir is github.com/eshu-hq/eshu-sdk/factschema/azure/v1.
	AzureStructDir string
	// KubernetesLiveStructDir is github.com/eshu-hq/eshu-sdk/factschema/kuberneteslive/v1.
	KubernetesLiveStructDir string
	// OCIRegistryStructDir is github.com/eshu-hq/eshu-sdk/factschema/ociregistry/v1.
	OCIRegistryStructDir string
	// TerraformStateStructDir is github.com/eshu-hq/eshu-sdk/factschema/terraformstate/v1.
	TerraformStateStructDir string
	// PackageRegistryStructDir is github.com/eshu-hq/eshu-sdk/factschema/packageregistry/v1.
	PackageRegistryStructDir string
	// SBOMStructDir is github.com/eshu-hq/eshu-sdk/factschema/sbom/v1.
	SBOMStructDir string
	// VulnerabilityStructDir is github.com/eshu-hq/eshu-sdk/factschema/vulnerability/v1.
	VulnerabilityStructDir string
	// CICDRunStructDir is github.com/eshu-hq/eshu-sdk/factschema/cicdrun/v1.
	CICDRunStructDir string
	// SecretsIAMStructDir is github.com/eshu-hq/eshu-sdk/factschema/secretsiam/v1 (Contract System
	// v1: the secrets_iam family's VAULT + K8S lanes only; the AWS IAM
	// lane's structs live in IAMStructDir, and the GCP IAM lane is deferred).
	SecretsIAMStructDir string
	// WorkItemStructDir is github.com/eshu-hq/eshu-sdk/factschema/workitem/v1.
	WorkItemStructDir string
	// SecurityAlertStructDir is github.com/eshu-hq/eshu-sdk/factschema/securityalert/v1.
	SecurityAlertStructDir string
	// ObservabilityStructDir is github.com/eshu-hq/eshu-sdk/factschema/observability/v1 (Contract
	// System v1).
	ObservabilityStructDir string
	// DocumentationStructDir is github.com/eshu-hq/eshu-sdk/factschema/documentation/v1.
	DocumentationStructDir string
	// CodegraphStructDir is github.com/eshu-hq/eshu-sdk/factschema/codegraph/v1 (Contract System v1:
	// the code family's file/repository outer envelopes).
	CodegraphStructDir string
	// CodedataflowStructDir is github.com/eshu-hq/eshu-sdk/factschema/codedataflow/v1 (Contract
	// System v1: the git dataflow/taint/interproc/function-summary
	// family).
	CodedataflowStructDir string
	// ServiceCatalogStructDir is github.com/eshu-hq/eshu-sdk/factschema/servicecatalog/v1 (Contract
	// System v1: the service_catalog family's already-registered
	// entity/ownership/repository_link/operational_link kinds).
	ServiceCatalogStructDir string
	// ReducerDerivedStructDir is github.com/eshu-hq/eshu-sdk/factschema/reducerderived/v1 (reducer-owned
	// durable read-model and correlation facts).
	ReducerDerivedStructDir string
	// CodeownersStructDir is github.com/eshu-hq/eshu-sdk/factschema/codeowners/v1 (issue #5419 Phase
	// 3: the codeowners.ownership fact the reducer decodes).
	CodeownersStructDir string
	// SubmoduleStructDir is github.com/eshu-hq/eshu-sdk/factschema/submodule/v1 (issue #5420 Phase
	// 3: the submodule.pin fact the reducer decodes).
	SubmoduleStructDir string
	// RuntimeDeclarationStructDir is github.com/eshu-hq/eshu-sdk/factschema/runtimedeclaration/v1
	// (issue #8816: the runtime_declaration.version fact the reducer decodes).
	RuntimeDeclarationStructDir string
	// ScannerWorkerStructDir is github.com/eshu-hq/eshu-sdk/factschema/scannerworker/v1 (issue
	// #5463: the scanner_worker.analysis fact the supply-chain-impact index
	// builder decodes to anchor an os_package finding's SubjectDigest on a
	// real image digest instead of the os_package's own opaque ScopeID).
	ScannerWorkerStructDir string
	// CloudflareStructDir is github.com/eshu-hq/eshu-sdk/factschema/cloudflare/v1 (eshu-hq/eshu#12303:
	// the Cloudflare control-plane, DNS record, WAF, edge rule, tunnel, access app,
	// logpush, and warning facts the reducer decodes).
	CloudflareStructDir string
	// SecurityFindingStructDir is github.com/eshu-hq/eshu-sdk/factschema/securityfinding/v1
	// (eshu-hq/eshu#12405: the provider-neutral cloud_security_finding contract
	// decoded by the reducer).
	SecurityFindingStructDir string
	// ProjectorDir is go/internal/projector — the source of the projector's
	// decode-seam files (ProjectorDecodeFiles) and the canonical-extractor files
	// ScanDecodeUsage walks for the projector-side decode sites. The projector is
	// the primary graph-identity producer for the oci_registry family (its
	// canonical extractor decodes through the same github.com/eshu-hq/eshu-sdk/factschema seam the
	// reducer uses), so the manifest gate must scan it alongside ReducerDir.
	ProjectorDir string
	// ProjectorDecodeFiles is the set of projector decode-seam files to parse.
	// When empty, ResolvePaths does NOT default it (same rationale as
	// DecodeFiles); resolveProjectorDecodeFiles fills it by globbing
	// factschema_decode*.go under ProjectorDir.
	ProjectorDecodeFiles []string
	// QueryDir is go/internal/query — the source of the query layer's
	// decode-seam files (QueryDecodeFiles) and the read-model row-builder files
	// ScanDecodeUsage walks for the query-side decode sites. The query
	// read-model layer is the ONLY decode site for the work_item family (no
	// reducer or projector domain consumes work_item.* payloads; see
	// github.com/eshu-hq/eshu-sdk/factschema/workitem/v1/README.md), so the manifest gate must scan
	// it alongside ReducerDir and ProjectorDir.
	QueryDir string
	// QueryDecodeFiles is the set of query-layer decode-seam files to parse.
	// When empty, ResolvePaths does NOT default it (same rationale as
	// ProjectorDecodeFiles); resolveQueryDecodeFiles fills it by globbing
	// factschema_decode*.go under QueryDir. An empty match is valid (today only
	// the work_item family is typed at the query layer), mirroring the
	// projector's non-fail-closed glob.
	QueryDecodeFiles []string
	// LoaderDir is go/internal/storage/postgres — the loader/persistence
	// boundary where typed read-side loaders can decode facts before persisting
	// derived rows.
	LoaderDir string
	// LoaderDecodeFiles is the set of loader decode-seam files to parse. When
	// empty, Load globs factschema_decode*.go under LoaderDir; an empty match is
	// valid while loader families migrate incrementally.
	LoaderDecodeFiles []string
	// RelationshipsDir is go/internal/relationships — the relationship evidence
	// boundary where typed evidence extractors can decode facts before producing
	// edge inputs.
	RelationshipsDir string
	// RelationshipsDecodeFiles is the set of relationship decode-seam files to
	// parse. When empty, Load globs factschema_decode*.go under
	// RelationshipsDir; an empty match is valid while relationship families
	// migrate incrementally.
	RelationshipsDecodeFiles []string
	// ReplayDir is go/tools/internal/replay/offlinetier — the replay/offline-tier
	// boundary where replay materializers can decode cassette facts before
	// deriving outputs.
	ReplayDir string
	// ReplayDecodeFiles is the set of replay decode-seam files to parse. When
	// empty, Load globs factschema_decode*.go under ReplayDir; an empty match is
	// valid while replay families migrate incrementally.
	ReplayDecodeFiles []string
	// PacksDir is the directory of bundled correlation-pack/v1 YAML packs
	// validated against checked-in factschema JSON Schemas and graph contracts
	// (default: <RepoRoot>/go/internal/correlation/pack/bundled).
	PacksDir string
}

// decodeScanDirs returns, in the fixed order Load applies them, the six
// directory trees Load feeds to ScanDecodeUsage: reducer, projector, query,
// loader, relationships, replay. Load's own scan loop (load.go) and this
// package's qualifier-drift test (qualifier_drift_test.go) both iterate this
// single slice rather than each keeping an independent hard-coded list, so a
// surface added to Load is added here once and the test picks it up for
// free instead of silently continuing to check only the old set.
func decodeScanDirs(resolved Paths) []string {
	dirs := []string{
		resolved.ReducerDir,
		resolved.ProjectorDir,
	}
	if strings.TrimSpace(resolved.QueryDir) != "" {
		dirs = append(dirs, resolved.QueryDir)
	}
	dirs = append(dirs,
		resolved.LoaderDir,
		resolved.RelationshipsDir,
		resolved.ReplayDir,
	)
	return dirs
}

// ResolvePaths fills every empty DIRECTORY/RepoRoot field of p with its default
// relative to RepoRoot (defaulting RepoRoot itself to "." when empty) and
// returns the resolved copy. p is not mutated.
//
// It deliberately does NOT resolve DecodeFile or DecodeFiles: the decode-seam
// source is a glob whose resolution can fail, and ResolvePaths returns no error.
// resolveDecodeFiles (called from Load) fills them — from an explicit
// DecodeFile/DecodeFiles override, or by globbing factschema_decode*.go under
// ReducerDir. So a caller inspecting the returned Paths sees resolved
// directories but empty DecodeFile/DecodeFiles unless it set them.
func ResolvePaths(p Paths) Paths {
	resolved := p
	resolved.RepoRoot = strings.TrimSpace(resolved.RepoRoot)
	if resolved.RepoRoot == "" {
		resolved.RepoRoot = "."
	}
	if strings.TrimSpace(resolved.ReducerDir) == "" {
		resolved.ReducerDir = filepath.Join(resolved.RepoRoot, "go", "internal", "reducer")
	}
	if strings.TrimSpace(resolved.ProjectorDir) == "" {
		resolved.ProjectorDir = filepath.Join(resolved.RepoRoot, "go", "internal", "projector")
	}
	if strings.TrimSpace(resolved.LoaderDir) == "" {
		resolved.LoaderDir = filepath.Join(resolved.RepoRoot, "go", "internal", "storage", "postgres")
	}
	if strings.TrimSpace(resolved.RelationshipsDir) == "" {
		resolved.RelationshipsDir = filepath.Join(resolved.RepoRoot, "go", "internal", "relationships")
	}
	if strings.TrimSpace(resolved.ReplayDir) == "" {
		resolved.ReplayDir = filepath.Join(resolved.RepoRoot, "go", "tools", "internal", "replay", "offlinetier")
	}
	// SchemaDir and *StructDir are intentionally NOT defaulted here: resolving
	// github.com/eshu-hq/eshu-sdk/factschema via go list can fail, and
	// ResolvePaths returns no error. Load and Gate call resolveFactschemaPaths
	// to populate any unset SchemaDir or *StructDir fields.
	// DecodeFile / DecodeFiles are intentionally NOT defaulted here: the glob
	// path can fail, and ResolvePaths returns no error. resolveDecodeFiles (from
	// Load) fills them — from an explicit DecodeFile/DecodeFiles override, or by
	// globbing every factschema_decode*.go under ReducerDir. Defaulting
	// DecodeFile to the single legacy file here would defeat the glob and
	// silently drop the per-family split files (the false-green this closes).
	return resolved
}

type structDirBinding struct {
	dir  *string
	name string
}

func factschemaStructDirs(resolved *Paths) []structDirBinding {
	return []structDirBinding{
		{&resolved.AWSStructDir, "aws"},
		{&resolved.IAMStructDir, "iam"},
		{&resolved.IncidentStructDir, "incident"},
		{&resolved.GCPStructDir, "gcp"},
		{&resolved.AzureStructDir, "azure"},
		{&resolved.KubernetesLiveStructDir, "kuberneteslive"},
		{&resolved.OCIRegistryStructDir, "ociregistry"},
		{&resolved.TerraformStateStructDir, "terraformstate"},
		{&resolved.PackageRegistryStructDir, "packageregistry"},
		{&resolved.SBOMStructDir, "sbom"},
		{&resolved.VulnerabilityStructDir, "vulnerability"},
		{&resolved.CICDRunStructDir, "cicdrun"},
		{&resolved.SecretsIAMStructDir, "secretsiam"},
		{&resolved.WorkItemStructDir, "workitem"},
		{&resolved.SecurityAlertStructDir, "securityalert"},
		{&resolved.ObservabilityStructDir, "observability"},
		{&resolved.DocumentationStructDir, "documentation"},
		{&resolved.CodegraphStructDir, "codegraph"},
		{&resolved.CodedataflowStructDir, "codedataflow"},
		{&resolved.ServiceCatalogStructDir, "servicecatalog"},
		{&resolved.ReducerDerivedStructDir, "reducerderived"},
		{&resolved.CodeownersStructDir, "codeowners"},
		{&resolved.SubmoduleStructDir, "submodule"},
		{&resolved.RuntimeDeclarationStructDir, "runtimedeclaration"},
		{&resolved.ScannerWorkerStructDir, "scannerworker"},
		{&resolved.CloudflareStructDir, "cloudflare"},
		{&resolved.SecurityFindingStructDir, "securityfinding"},
	}
}
