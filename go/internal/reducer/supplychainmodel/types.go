// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package supplychainmodel

import (
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

// ImpactCVE is the reducer's internal projection of one vulnerability
// advisory fact (a CVE/GHSA/OSV record) used to classify supply-chain-impact
// findings.
type ImpactCVE struct {
	FactID     string
	CVEID      string
	AdvisoryID string
	Source     string
	// ScopeID names the scope that holds this copy of the advisory. Copies
	// of one advisory in several scopes (per-window generations, the
	// active-facts second hop) share their (Source, AdvisoryID) but never
	// their scope, so the newest-copy rule pairs and reduces by it.
	ScopeID string
	// GenerationID names the generation that holds this copy of the
	// advisory, qualifying ScopeID the way the loader scopes facts.
	GenerationID    string
	CVSSScore       float64
	CVSSVector      string
	SeverityLabel   string
	PublishedAt     string
	SourceUpdatedAt string
	WithdrawnAt     string
	// Status is the source-reported advisory lifecycle status, verbatim (for
	// example "Rejected" or "withdrawn"). Empty when the source reported none.
	Status string
	// ReplacedBy lists the CVE ids the source names as replacing this advisory,
	// in source order. Empty unless the source stated a replacement.
	ReplacedBy []string
	// Upstream lists the advisory ids the source says this record repackages
	// (an OSV distro record naming the CVEs it covers), in the producer's
	// order. It is a directed identity edge the OS advisory grouping pass
	// reads; it never selects CVEID and is never an alias (#9914).
	Upstream []string
	// UpstreamCopy marks an observation the grouping pass filed under a CVE id
	// only because the record's upstream list names it. The record's own cve_id
	// is not such a copy. The product path reads native observations only, so a
	// distro record cannot name, score, or lift the retraction of an NVD product
	// finding (#9914).
	UpstreamCopy bool
	// Aliases lists the advisory ids the source says name this same advisory,
	// trimmed, blank-free, de-duplicated, and sorted. Empty unless the source
	// stated aliases. It is the symmetric identity edge the advisory-group
	// pass unions over (#10407); it never selects CVEID and is never an
	// upstream or related edge.
	Aliases []string
}

// AffectedPackage is the reducer's internal projection of one
// advisory-to-package affected-range record: the package identity, version
// ranges, and fixed-version evidence one advisory names for one ecosystem.
type AffectedPackage struct {
	FactID     string
	CVEID      string
	Source     string
	AdvisoryID string
	// ScopeID names the scope that holds this package fact. It pairs the
	// fact with the advisory copy recorded in the same scope and
	// generation, so the newest-copy rule drops a superseded copy whole
	// instead of pairing its package with another copy's CVE fact.
	ScopeID string
	// GenerationID names the generation that holds this package fact,
	// qualifying ScopeID the way the loader scopes facts.
	GenerationID     string
	PackageID        string
	Ecosystem        string
	Name             string
	PURL             string
	AffectedVersions []string
	AffectedRanges   []AffectedRange
	AffectedRangeRaw string
	FixedVersions    []string
	// ReleaseLine is the host release line ("debian:12") the OS join verified
	// the fact against: either every range of a tagged OSV fact named its
	// release lines and one named the host's, and the join narrowed
	// AffectedRanges and FixedVersions to it (#9806 PR-2b), or a vendor
	// fact's purl distro qualifier equals the host's line (#9945). It is the
	// only release evidence on the OS path: a fact without it never yields
	// affected_exact or not_affected_known_fixed, rpm lists included (the
	// host-line table has no rpm row). Empty when the fact was not verified.
	ReleaseLine string
	// ReleaseUnlisted marks a fact whose ranges all name their release lines
	// and none names the host's line. The fact keeps every range.
	ReleaseUnlisted bool
	// UpstreamCopy marks a fact the grouping pass filed under a CVE id only
	// because the record's upstream list names it. A group whose packages are all
	// copies still emits its product findings (#9914).
	UpstreamCopy bool
	// JoinRepresentative marks the one fact of a (cve, package_id) group that
	// names the finding once the group is narrowed to the facts that join an
	// installed row, because the source-order winner cannot join or joins with a
	// blank ecosystem beside a fact that cannot (#9990). The reducer sets it on its
	// own slice of the joining facts; no fact payload decodes into it.
	JoinRepresentative bool
}

// AffectedRange is one typed version-range event group inside an
// [AffectedPackage]'s affected-range evidence.
type AffectedRange struct {
	Kind   string
	Events []AffectedRangeEvent
	// Releases lists the vendor-qualified release lines ("debian:12",
	// "alpine:3.18", "ubuntu:22.04") whose source entries published this
	// range. Nil when the source did not tag the range (#9806 PR-2b).
	Releases []string
}

// AffectedRangeEvent is one introduced/fixed/last-affected/limit boundary
// inside an [AffectedRange].
type AffectedRangeEvent struct {
	Introduced   string
	Fixed        string
	LastAffected string
	Limit        string
}

// AffectedProduct is the reducer's internal projection of one CPE-based
// affected-product match record for an advisory.
//
// The four logic fields carry the NVD applicability-tree context the
// collector keeps on every match. Facts carry no node id, so the reducer can
// not rebuild AND semantics: the operators are retained for operators and a
// future node-id contract, and only the negate flags change a result (see
// Negated).
type AffectedProduct struct {
	FactID string
	CVEID  string
	// ScopeID names the scope that holds this product fact. It pairs the
	// fact with the advisory copy recorded in the same scope and
	// generation, so the newest-copy rule admits a product only when its
	// own scope holds an admitted NVD copy of the advisory, and drops an
	// orphan whose scope holds none.
	ScopeID string
	// GenerationID names the generation that holds this product fact,
	// qualifying ScopeID the way the loader scopes facts.
	GenerationID    string
	Criteria        string
	MatchCriteriaID string
	Vulnerable      bool

	// ConfigurationOperator is the NVD configuration-level operator ("AND"
	// or "OR"), or "" when the fact did not carry one.
	ConfigurationOperator string
	// ConfigurationNegate reports that the whole NVD configuration holding
	// this match is negated.
	ConfigurationNegate bool
	// NodeOperator is the NVD node-level operator ("AND" or "OR"), or ""
	// when the fact did not carry one.
	NodeOperator string
	// NodeNegate reports that the NVD node holding this match is negated.
	NodeNegate bool

	// VersionStartIncluding, VersionStartExcluding, VersionEndIncluding, and
	// VersionEndExcluding carry NVD's optional version-range bounds for
	// wildcard CPE match criteria (#11098).
	VersionStartIncluding string
	VersionStartExcluding string
	VersionEndIncluding   string
	VersionEndExcluding   string
}

// Negated reports whether NVD negates the configuration or the node that holds
// this match. A negated match inverts the vulnerability claim, so a reducer
// must never report it as an affected product. This is the conservative
// downgrade: it refuses an affected result without trying to evaluate the
// inverted boolean expression, which needs node ids the facts do not carry.
func (p AffectedProduct) Negated() bool {
	return p.ConfigurationNegate || p.NodeNegate
}

// PackageConsumption is the reducer's internal projection of one
// package-consumption correlation record: the manifest/lockfile evidence that
// anchors a repository's observed version, dependency path, and dependency
// scope for a package.
type PackageConsumption struct {
	FactID                    string
	EvidenceKind              string
	PackageID                 string
	RepositoryID              string
	DependencyRange           string
	ObservedVersion           string
	RequestedRange            string
	InstalledVersion          string
	DependencyPath            []string
	DependencyDepth           int
	DirectDependency          *bool
	DependencyScope           string
	VersionEvidence           string
	UnresolvedMSBuildProperty string
	AmbiguousMSBuildProperty  string
	PackageAPIPackages        []string
	PackageAPIIdentitySource  string
	DependencyResolutionState string
	SourceSet                 string
	GeneratedCode             *bool
	PartialEvidence           bool
	Lockfile                  bool
}

// SBOMComponent is the reducer's internal projection of one SBOM component
// record: the package identity an SBOM document names for a container image.
type SBOMComponent struct {
	FactID     string
	DocumentID string
	PURL       string
	CPE        string
	PackageID  string
	Version    string
	// PayloadVersion and PURLVersion retain independent SBOM version evidence.
	PayloadVersion string
	PURLVersion    string
}

// OSPackage is the reducer's internal projection of one OS-package
// vulnerability-scan record: the distro package identity and installed
// version an image scanner observed for one scan target (ScopeID +
// GenerationID).
type OSPackage struct {
	FactID               string
	ScopeID              string
	GenerationID         string
	PackageID            string
	PURL                 string
	Distro               string
	DistroVersion        string
	PackageManager       string
	Name                 string
	Arch                 string
	InstalledVersion     string
	RepositoryClass      string
	VendorAdvisorySource string
	// SourcePackage is the installed database's Source field verbatim (the
	// source package the binary was built from, for example "openssl" for
	// "libssl3"). Empty when the fact carries no source_package key, as all
	// rows written before eshu-hq/eshu#9859 do. Name stays the installed
	// binary key and is never rewritten to this value.
	SourcePackage string
}

// ScannerAnalysis is the reducer's internal projection of one
// scanner_worker.analysis envelope: the sibling fact that carries the real,
// content-addressed image digest/reference for the image a scanner_worker
// analyzer (including the OS-package analyzer) inspected. OSPackage facts
// only carry an opaque ScopeID (a scan-target locator, never a sha256), so the
// reducer joins an OSPackage to its sibling analysis by ScopeID+GenerationID
// ([ScopeGenerationKey]) to anchor the finding's subject digest on a real
// image digest instead of the scope ID.
type ScannerAnalysis struct {
	FactID         string
	ScopeID        string
	GenerationID   string
	ImageDigest    string
	ImageReference string
}

// ScopeGenerationKey returns the composite key (ScopeID+GenerationID) that
// [ScannerAnalysis] evidence is indexed by, and the same key an OSPackage's
// sibling scanner_worker.analysis is looked up by. It defers to
// facts.Envelope's own ScopeGenerationKey formatting so this join key stays
// byte-identical to the durable scope-generation boundary the rest of the
// platform uses, rather than re-deriving an equivalent format locally.
func ScopeGenerationKey(scopeID, generationID string) string {
	return facts.Envelope{ScopeID: scopeID, GenerationID: generationID}.ScopeGenerationKey()
}

// Attachment is the reducer's internal projection of one SBOM-attestation
// attachment record: the subject digest, optional non-digest host/AMI subject
// identity (subject_kind, subject_id), and verification status an attestation
// names for a document.
type Attachment struct {
	FactID        string
	DocumentID    string
	SubjectDigest string
	SubjectKind   string
	SubjectID     string
	Status        string
}

// EOLRisk captures the lifecycle/end-of-life evaluation for a runtime,
// framework, servlet container, or coordinate associated with a finding.
type EOLRisk struct {
	Status            string `json:"status"`
	Cycle             string `json:"cycle,omitempty"`
	EOLDate           string `json:"eol_date,omitempty"`
	SupportDate       string `json:"support_date,omitempty"`
	MaintenanceStatus string `json:"maintenance_status,omitempty"`
	Product           string `json:"product,omitempty"`
	Vendor            string `json:"vendor,omitempty"`
	Reason            string `json:"reason,omitempty"`
	SnapshotDate      string `json:"snapshot_date,omitempty"`
	SnapshotAgeDays   int    `json:"snapshot_age_days,omitempty"`
	Stale             bool   `json:"stale,omitempty"`
}

// HostApplication is the reducer's internal projection of one SSM host
// inventory observation: the application name and version an EC2 managed
// node reported, with the instance that reported it. It anchors a CPE
// product match to a real installation the way an os_package row does,
// without claiming SBOM, image, or repository provenance.
type HostApplication struct {
	FactID     string
	InstanceID string
	Name       string
	Version    string
	PackageID  string
}

// HostInstance is the reducer's internal projection of one SSM host
// platform observation: the EC2 managed node identity (instance ID) proved
// by inventory or DescribeInstanceInformation. It anchors an AMI-baked SBOM
// attachment the way a container image identity anchors a registry SBOM,
// without claiming repository provenance.
type HostInstance struct {
	FactID     string
	InstanceID string
}

// DeploymentContext is the reducer's internal projection of one
// deploy-event/deployment-declaration record used to anchor a
// supply-chain-impact finding to a runtime environment.
type DeploymentContext struct {
	FactID         string
	ArtifactDigest string
	ImageRef       string
	RepositoryID   string
	Environment    string
	// EnvironmentEvidence is the #5425 corroboration state normalized by the
	// reducer's environment-evidence normalizer: "deploy_event" or
	// "declared".
	EnvironmentEvidence string
	Outcome             string
	ProvenanceOnly      bool
}

// DeploymentLaneContext is the reducer's internal projection of one
// repository's deployment-lane membership: the deployment IDs a repository
// participates in.
type DeploymentLaneContext struct {
	FactID        string
	RepositoryID  string
	DeploymentIDs []string
}

// WorkloadContext is the reducer's internal projection of one
// repository-to-workload correlation used to anchor a supply-chain-impact
// finding to a runtime workload.
type WorkloadContext struct {
	FactID       string
	RepositoryID string
	WorkloadID   string
}

// ServiceContext is the reducer's internal projection of one
// repository-to-service-catalog correlation used to anchor a
// supply-chain-impact finding to a cataloged service.
type ServiceContext struct {
	FactID         string
	RepositoryID   string
	ServiceID      string
	WorkloadID     string
	EntityRef      string
	OwnerRef       string
	Outcome        string
	DriftStatus    string
	ProvenanceOnly bool
}

// RiskSignals is the reducer's internal projection of one advisory's
// exploit-prediction (EPSS) and known-exploited-vulnerability (KEV) evidence.
type RiskSignals struct {
	EPSSFactID       string
	EPSSProbability  string
	EPSSPercentile   string
	EPSSScoreDate    string
	EPSSModelVersion string
	EPSSObservedAt   time.Time
	EPSSSelected     bool
	KEVFactID        string
	KnownExploited   bool
}
