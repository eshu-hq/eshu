// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package graphmodel

import (
	"context"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

// Node labels this package owns (#12258). Every node is MERGEd on id alone,
// backed by a unique id constraint in internal/graph.
const (
	LabelSBOMDocument  = "SBOMDocument"
	LabelAttestation   = "Attestation"
	LabelCIRun         = "CIRun"
	LabelCIDeployment  = "CIDeployment"
	LabelSecurityAlert = "SecurityAlert"
)

// Anchor labels other writers own. The graph writer only MATCHes them.
const (
	AnchorContainerImage = "ContainerImage"
	AnchorPackage        = "Package"
	AnchorPackageVersion = "PackageVersion"
	AnchorRepository     = "Repository"
	AnchorEnvironment    = "Environment"
	AnchorAdvisoryGroup  = "AdvisoryGroup"
)

// Relationship types this package's nodes own (#12258).
const (
	RelHasSBOM               = "HAS_SBOM"
	RelHasAttestation        = "HAS_ATTESTATION"
	RelContainsComponent     = "CONTAINS_COMPONENT"
	RelRunsPipeline          = "RUNS_PIPELINE"
	RelProducesImage         = "PRODUCES_IMAGE"
	RelDeployedToEnvironment = "DEPLOYED_TO_ENVIRONMENT"
	RelFlagsRepository       = "FLAGS_REPOSITORY"
	RelReferencesAdvisory    = "REFERENCES_ADVISORY"
)

// Families name the three graph ports, one per hosting reducer domain. Each
// is also the evidence-source suffix stamped on its nodes and edges.
const (
	FamilySBOMAttestation = "sbom_attestation_graph"
	FamilyCICD            = "cicd_graph"
	FamilySecurityAlert   = "security_alert_graph"
)

// Fence orders writes for one node id (#12769). Token is the fact's lease
// fencing token, monotonic only within one generation's work item (it
// restarts at 1 every generation), so the order depends on the generation:
//
//   - Same GenerationID: the higher Token wins, then the later ObservedAt, so
//     a generation's own lease retry outranks its stale lease even under
//     clock skew.
//   - Different GenerationID: the later ObservedAt wins, then the higher
//     Token, then the bytewise greater GenerationID, so a newer generation
//     on its first lease outranks an older generation that retried, a late
//     retry of the older generation never regresses the newer one, and of
//     two generations with the same (ObservedAt, Token) exactly one wins in
//     either order.
//
// It is the same rule the #12257 read models use. The writer treats an empty
// GenerationID as the write's own generation.
type Fence struct {
	GenerationID string
	Token        int64
	ObservedAt   time.Time
}

// After reports whether f is strictly newer than other.
func (f Fence) After(other Fence) bool {
	if f.GenerationID == other.GenerationID {
		if f.Token != other.Token {
			return f.Token > other.Token
		}
		return f.ObservedAt.After(other.ObservedAt)
	}
	if !f.ObservedAt.Equal(other.ObservedAt) {
		return f.ObservedAt.After(other.ObservedAt)
	}
	if f.Token != other.Token {
		return f.Token > other.Token
	}
	return f.GenerationID > other.GenerationID
}

// Equal reports whether f and other are the same fence: the same
// GenerationID, the same Token, and the same ObservedAt instant. It compares instants with time.Time.Equal, so
// one instant in two locations (time.UTC and a zero-offset zone, or a
// monotonic and a stripped reading) is one fence. Never compare Fence values
// with ==, which also compares the location and monotonic reading.
func (f Fence) Equal(other Fence) bool {
	return f.GenerationID == other.GenerationID && f.Token == other.Token && f.ObservedAt.Equal(other.ObservedAt)
}

// FenceOf returns the envelope's fence.
func FenceOf(env facts.Envelope) Fence {
	return Fence{GenerationID: env.GenerationID, Token: env.FencingToken, ObservedAt: env.ObservedAt}
}

// Edge is one desired edge a node owns. TargetLabel and TargetKey name the
// anchor by its exact identity property (digest, id, uid, or name; see the
// writer vocabulary). TargetVersion narrows a PackageVersion anchor.
// ViaDigest names the ContainerImage a CONTAINS_COMPONENT edge starts from.
type Edge struct {
	Type          string
	TargetLabel   string
	TargetKey     string
	TargetVersion string
	ViaDigest     string
}

// Node is one entity node and the full desired set of edges it owns.
// Properties must use only the label's declared keys; the writer rejects any
// other key, which is the metadata-only fence for SecurityAlert.
type Node struct {
	Label      string
	ID         string
	Fence      Fence
	Properties map[string]any
	Edges      []Edge
	// ComponentsComplete reports that Edges lists every CONTAINS_COMPONENT
	// edge the SBOM document owns, so stale ones may be retracted. False
	// when a component fact of the document failed to decode.
	ComponentsComplete bool
}

// Deletion is positive evidence (a tombstoned fact) that one node no longer
// exists. The writer deletes the node and its edges only when Fence is not
// older than the stored node's fence.
type Deletion struct {
	Label string
	ID    string
	Fence Fence
}

// Write is one scope generation's graph projection for one family.
type Write struct {
	Family       string
	ScopeID      string
	GenerationID string
	Nodes        []Node
	Deletions    []Deletion
}

// EvidenceSource is the evidence_source the writer stamps for the family.
func (w Write) EvidenceSource() string {
	return "reducer/supply-chain-graph/" + w.Family
}

// WriteStats counts what one write changed, summed from the driver result
// summaries of every statement it executed.
type WriteStats struct {
	NodesCreated  int
	NodesDeleted  int
	EdgesCreated  int
	EdgesDeleted  int
	PropertiesSet int
	// FenceRejected counts node updates and node deletions the stored node's
	// fence outranked, so the write left the node unchanged (#12769). The
	// writer reports it only when its executor supports counted writes;
	// otherwise it stays 0.
	FenceRejected int
}

// Writer persists the supply-chain graph families. The storage/cypher
// supplychain writer implements it.
type Writer interface {
	WriteSBOMAttestationGraph(ctx context.Context, write Write) (WriteStats, error)
	WriteCICDGraph(ctx context.Context, write Write) (WriteStats, error)
	WriteSecurityAlertGraph(ctx context.Context, write Write) (WriteStats, error)
}

// BuildStats reports what a builder decided before any write.
type BuildStats struct {
	// Edges counts desired edges.
	Edges int
	// AmbiguousSkipped counts edges or nodes withheld because the evidence
	// disagreed (conflicting subjects, repositories, or advisory sets).
	AmbiguousSkipped int
	// UndecodableSkipped counts own facts that failed decode. The hosting
	// handler's read-model projector already quarantines them.
	UndecodableSkipped int
	// UnresolvedSkipped counts decoded evidence that names no exact anchor
	// identity, so no edge is guessed: an SBOM component with no package_id
	// and no parseable purl, or a security alert whose provider repository
	// resolves to no canonical repository.
	UnresolvedSkipped int
}

func ownEnvelopes(envelopes []facts.Envelope, scopeID, generationID string, kinds ...string) []facts.Envelope {
	out := make([]facts.Envelope, 0, len(envelopes))
	for _, env := range envelopes {
		if env.ScopeID != scopeID || env.GenerationID != generationID {
			continue
		}
		for _, kind := range kinds {
			if env.FactKind == kind {
				out = append(out, env)
				break
			}
		}
	}
	return out
}
