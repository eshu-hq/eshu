// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package sbomattest

import (
	"context"
	"fmt"
	"sort"

	"go.opentelemetry.io/otel/metric"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
	"github.com/eshu-hq/eshu/go/internal/reducer/factload"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/graphmodel"
	supplyreadmodel "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/readmodel"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// SBOMAttachmentStatus names the reducer decision for one SBOM or attestation
// document attachment.
type SBOMAttachmentStatus string

const (
	// SBOMAttachmentAttachedVerified means subject digest matched and
	// verification passed under a named or reported policy.
	SBOMAttachmentAttachedVerified SBOMAttachmentStatus = "attached_verified"
	// SBOMAttachmentAttachedUnverified means the subject matched but
	// verification failed or explicitly reported unverified.
	SBOMAttachmentAttachedUnverified SBOMAttachmentStatus = "attached_unverified"
	// SBOMAttachmentAttachedParseOnly means the subject matched and parsing
	// succeeded, but verification material was absent or unsupported.
	SBOMAttachmentAttachedParseOnly SBOMAttachmentStatus = "attached_parse_only"
	// SBOMAttachmentSubjectMismatch means referrer and document subjects
	// disagree, so the document is not attached.
	SBOMAttachmentSubjectMismatch SBOMAttachmentStatus = "subject_mismatch"
	// SBOMAttachmentAmbiguousSubject means the document reports multiple
	// distinct subjects, so Eshu cannot choose one canonical image attachment.
	SBOMAttachmentAmbiguousSubject SBOMAttachmentStatus = "ambiguous_subject"
	// SBOMAttachmentUnknownSubject means the document parsed but had no digest
	// subject that Eshu can attach to an image.
	SBOMAttachmentUnknownSubject SBOMAttachmentStatus = "unknown_subject"
	// SBOMAttachmentUnparseable means the source document could not be parsed
	// into stable facts.
	SBOMAttachmentUnparseable SBOMAttachmentStatus = "unparseable"
)

// SBOMAttestationAttachmentDecision records one reducer attachment decision.
type SBOMAttestationAttachmentDecision struct {
	DocumentID     string
	DocumentDigest string
	SubjectDigest  string
	// SubjectKind is the normalized subject_kind the document reported
	// ("container_image", "ami", "ec2_instance", "vm_host", "host", "ec2").
	SubjectKind string
	// SubjectID carries the normalized non-digest subject identifier when
	// present (for example "ami-0abc...", "i-0def...", or image digest).
	SubjectID string
	// HostInstanceIDs carries the SSM host platform instance IDs anchoring
	// an AMI/EC2 host subject; empty when unanchored.
	HostInstanceIDs    []string
	AttachmentStatus   SBOMAttachmentStatus
	ParseStatus        string
	VerificationStatus string
	VerificationPolicy string
	ArtifactKind       string
	Format             string
	SpecVersion        string
	Reason             string
	AttachmentScope    string
	CanonicalWrites    int
	// ComponentCount is the full distinct component tuple count before the
	// component evidence write-time cap, so callers can detect truncation.
	ComponentCount int
	// ComponentEvidence is the bounded, deduplicated, deterministically sorted
	// component evidence persisted with this decision.
	ComponentEvidence []map[string]string
	// DependencyRelationshipCount is the full distinct-tuple count of
	// sbom.dependency_relationship evidence for this document, computed
	// BEFORE the write-time cap (maxSBOMAttachmentDependencyRelationshipRows)
	// so a caller can detect truncation even though
	// DependencyRelationshipEvidence is bounded.
	DependencyRelationshipCount int
	// DependencyRelationshipEvidence is the bounded, deduplicated, and
	// deterministically sorted set of dependency relationship rows for this
	// document (see dependencyRelationshipEvidenceRows).
	DependencyRelationshipEvidence []map[string]string
	// ExternalReferenceCount is the full distinct-tuple count of
	// sbom.external_reference evidence for this document, computed BEFORE
	// the write-time cap (maxSBOMAttachmentExternalReferenceRows).
	ExternalReferenceCount int
	// ExternalReferenceEvidence is the bounded, deduplicated, and
	// deterministically sorted set of external reference rows for this
	// document (see externalReferenceEvidenceRows).
	ExternalReferenceEvidence []map[string]string
	// SLSAProvenancePredicateType and SLSAProvenanceBuilderID carry the
	// joined attestation.slsa_provenance evidence for this statement, keyed
	// by statement_id in sbomAttachmentIndex.slsaProvenance. Presence is
	// equivalent to SLSAProvenancePredicateType != "": a statement with no
	// joined SLSA provenance fact leaves both fields empty rather than
	// reporting a count or a truncated array, since at most one provenance
	// predicate is ever expected per statement.
	SLSAProvenancePredicateType string
	SLSAProvenanceBuilderID     string
	// SLSAProvenanceMaterials is the bounded, write-time capped set of the
	// joined attestation.slsa_provenance fact's materials (#5456), each row
	// carrying "uri" and, when reported, "digest" (map[string]string).
	// SLSAProvenanceMaterialCount is the full count computed BEFORE the cap;
	// SLSAProvenanceMaterialsTruncated is true when the count exceeds the
	// number of persisted rows. All three are zero-value/empty when no SLSA
	// provenance fact joined this statement_id or it reported no materials.
	SLSAProvenanceMaterials          []map[string]any
	SLSAProvenanceMaterialCount      int
	SLSAProvenanceMaterialsTruncated bool
	// SLSAProvenanceConfigSourceURI, SLSAProvenanceConfigSourceEntryPoint,
	// and SLSAProvenanceConfigSourceDigest surface the joined
	// attestation.slsa_provenance fact's config_source (#5456). There is no
	// count/truncation pair here: at most one config source is ever expected
	// per statement, matching the existing predicate-type/builder-id
	// singleton fields above.
	SLSAProvenanceConfigSourceURI        string
	SLSAProvenanceConfigSourceEntryPoint string
	SLSAProvenanceConfigSourceDigest     map[string]string
	RepositoryIDs                        []string
	WorkloadIDs                          []string
	ServiceIDs                           []string
	WarningSummaries                     []string
	WarningSummaryCount                  int
	EvidenceFactIDs                      []string
	MissingEvidence                      []string
	SourceLayerKinds                     []string
}

// SBOMAttestationAttachmentWrite carries decisions for durable publication.
type SBOMAttestationAttachmentWrite struct {
	IntentID     string
	ScopeID      string
	GenerationID string
	SourceSystem string
	Cause        string
	Decisions    []SBOMAttestationAttachmentDecision
}

// SBOMAttestationAttachmentWriteResult summarizes durable publication.
type SBOMAttestationAttachmentWriteResult struct {
	CanonicalWrites int
	FactsWritten    int
	EvidenceSummary string
}

// SBOMAttestationAttachmentWriter persists reducer-owned attachment facts.
type SBOMAttestationAttachmentWriter interface {
	WriteSBOMAttestationAttachments(
		context.Context,
		SBOMAttestationAttachmentWrite,
	) (SBOMAttestationAttachmentWriteResult, error)
}

type activeSBOMAttestationAttachmentFactLoader interface {
	ListActiveSBOMAttestationAttachmentFacts(ctx context.Context, digests []string) ([]facts.Envelope, error)
}

// SBOMAttestationAttachmentHandler attaches SBOM and attestation documents to
// image digests and AMI/EC2 host subjects only when subject evidence is
// explicit: container images through OCI referrers and image identity,
// hosts through SSM host platform anchors loaded cross-scope by instance.

type SBOMAttestationAttachmentHandler struct {
	FactLoader  factload.FactLoader
	Writer      SBOMAttestationAttachmentWriter
	Instruments *telemetry.Instruments
	// ComponentProjector, when set, also projects the generation's
	// sbom.component facts into sbom_components_current after the
	// attachment write. Nil skips it.
	ComponentProjector SBOMComponentProjector
	// GraphProjector, when set, also projects the generation's documents and
	// statements into the Neo4j supply-chain graph after the read model. Nil
	// skips it.
	GraphProjector SBOMGraphProjector
}

// Handle executes one SBOM/attestation attachment reducer intent.
func (h SBOMAttestationAttachmentHandler) Handle(ctx context.Context, intent reducercontract.Intent) (reducercontract.Result, error) {
	if intent.Domain != reducercontract.DomainSBOMAttestationAttachment {
		return reducercontract.Result{}, fmt.Errorf("sbom_attestation_attachment handler does not accept domain %q", intent.Domain)
	}
	if h.FactLoader == nil {
		return reducercontract.Result{}, fmt.Errorf("sbom attestation attachment fact loader is required")
	}
	if h.Writer == nil {
		return reducercontract.Result{}, fmt.Errorf("sbom attestation attachment writer is required")
	}

	envelopes, err := factload.LoadFactsForKinds(
		ctx,
		h.FactLoader,
		intent.ScopeID,
		intent.GenerationID,
		sbomAttestationAttachmentFactKinds(),
	)
	if err != nil {
		return reducercontract.Result{}, fmt.Errorf("load sbom attestation attachment facts: %w", err)
	}
	// The generation's own facts, before cross-scope evidence is appended.
	ownFacts := envelopes
	envelopes, err = h.loadActiveSBOMAttestationAttachmentFactsUntilStable(ctx, envelopes)
	if err != nil {
		return reducercontract.Result{}, fmt.Errorf("load active sbom attachment evidence facts: %w", err)
	}
	hostEnvelopes, hostSkipped, hostTruncated, err := h.loadSSMHostPlatformFacts(ctx, envelopes)
	if err != nil {
		return reducercontract.Result{}, fmt.Errorf("load cross-scope SSM host facts: %w", err)
	}
	envelopes = appendUniqueFactEnvelopes(envelopes, hostEnvelopes...)

	decisions, quarantinedFacts, err := buildSBOMAttestationAttachmentDecisionsWithQuarantine(envelopes)
	if err != nil {
		// A non-decode error (a fatal condition partitionDecodeFailures did
		// NOT quarantine) fails the whole intent so the durable queue
		// triages it correctly.
		return reducercontract.Result{}, fmt.Errorf("build sbom attestation attachment decisions: %w", err)
	}
	// Per-fact isolation: a malformed sbom/attestation fact (a missing
	// required document_id/statement_id identity field) is quarantined as a
	// visible input_invalid dead-letter — counter + structured error log —
	// while every valid document/statement still produces an attachment
	// decision below.
	counts := sbomAttestationAttachmentCounts(decisions)
	writeResult, err := h.Writer.WriteSBOMAttestationAttachments(ctx, SBOMAttestationAttachmentWrite{
		IntentID:     intent.IntentID,
		ScopeID:      intent.ScopeID,
		GenerationID: intent.GenerationID,
		SourceSystem: intent.SourceSystem,
		Cause:        intent.Cause,
		Decisions:    decisions,
	})
	if err != nil {
		return reducercontract.Result{}, fmt.Errorf("write sbom attestation attachments: %w", err)
	}
	if h.ComponentProjector != nil {
		projected, err := h.ComponentProjector.ProjectSBOMComponents(ctx, supplyreadmodel.SBOMRequest{
			ScopeID: intent.ScopeID, GenerationID: intent.GenerationID, Envelopes: ownFacts,
			Documents: sbomDocumentContexts(decisions),
		})
		if err != nil {
			return reducercontract.Result{}, fmt.Errorf("project sbom component read model: %w", err)
		}
		quarantinedFacts = factdecode.DedupeQuarantined(quarantinedFacts, projected.Quarantined)
	}
	if h.GraphProjector != nil {
		if _, err := h.GraphProjector.ProjectSBOMAttestation(ctx, graphmodel.SBOMInput{
			ScopeID: intent.ScopeID, GenerationID: intent.GenerationID, Envelopes: ownFacts,
			Attachments: sbomGraphAttachments(decisions),
		}); err != nil {
			return reducercontract.Result{}, fmt.Errorf("project sbom attestation graph: %w", err)
		}
	}
	inputInvalidCount := factdecode.RecordQuarantinedFacts(ctx, h.Instruments, reducercontract.DomainSBOMAttestationAttachment, intent.ScopeID, intent.GenerationID, quarantinedFacts)
	h.emitCounters(ctx, counts)

	return reducercontract.Result{
		IntentID:        intent.IntentID,
		Domain:          reducercontract.DomainSBOMAttestationAttachment,
		Status:          reducercontract.ResultStatusSucceeded,
		EvidenceSummary: sbomAttestationAttachmentSummary(len(decisions), counts, writeResult.CanonicalWrites),
		CanonicalWrites: writeResult.CanonicalWrites,
		SubSignals:      sbomAttachmentResultSubSignals(inputInvalidCount, hostSkipped, hostTruncated),
	}, nil
}

func (h SBOMAttestationAttachmentHandler) loadActiveSBOMAttestationAttachmentFacts(
	ctx context.Context,
	digests []string,
) ([]facts.Envelope, error) {
	loader, ok := h.FactLoader.(activeSBOMAttestationAttachmentFactLoader)
	if !ok || len(digests) == 0 {
		return nil, nil
	}
	envelopes, err := loader.ListActiveSBOMAttestationAttachmentFacts(ctx, digests)
	if err != nil {
		return nil, factload.ClassifyFactLoadError(err)
	}
	return envelopes, nil
}

const maxSBOMAttestationAttachmentActiveEvidenceLoads = 4

func (h SBOMAttestationAttachmentHandler) loadActiveSBOMAttestationAttachmentFactsUntilStable(
	ctx context.Context,
	envelopes []facts.Envelope,
) ([]facts.Envelope, error) {
	requested := []string{}
	next := sbomAttachmentActiveKeys(envelopes)
	for loads := 0; len(next) > 0; loads++ {
		if loads >= maxSBOMAttestationAttachmentActiveEvidenceLoads {
			return nil, fmt.Errorf(
				"active sbom attachment evidence expansion exceeded %d bounded loads",
				maxSBOMAttestationAttachmentActiveEvidenceLoads,
			)
		}
		active, err := h.loadActiveSBOMAttestationAttachmentFacts(ctx, next)
		if err != nil {
			return nil, err
		}
		requested = payloadcore.UniqueSortedStrings(append(requested, next...))
		envelopes = appendUniqueFactEnvelopes(envelopes, active...)
		next = payloadcore.MissingStrings(sbomAttachmentActiveKeys(envelopes), requested)
	}
	return envelopes, nil
}

func (h SBOMAttestationAttachmentHandler) emitCounters(
	ctx context.Context,
	counts map[SBOMAttachmentStatus]int,
) {
	if h.Instruments == nil {
		return
	}
	for _, status := range sbomAttachmentStatuses() {
		if counts[status] == 0 {
			continue
		}
		h.Instruments.SBOMAttestationAttachments.Add(ctx, int64(counts[status]), metric.WithAttributes(
			telemetry.AttrDomain(string(reducercontract.DomainSBOMAttestationAttachment)),
			telemetry.AttrOutcome(string(status)),
		))
	}
}

// BuildSBOMAttestationAttachmentDecisions classifies documents without turning
// parse validity or vulnerability component evidence into trust.
//
// This keeps its pre-typing signature (no error, no quarantine count) because
// it is the public entry point every existing table test and the black-box
// runtime-attachment test exercise directly. A fact whose required identity
// field (document_id / statement_id) is absent from the payload is silently
// excluded from the returned decisions here, matching the pre-typing
// behavior where such a fact indexed under an empty key and produced no
// usable decision. Handle calls
// buildSBOMAttestationAttachmentDecisionsWithQuarantine directly instead of
// this function so the reducer intent path can report the quarantine as a
// visible input_invalid dead-letter (counter + structured log +
// Result.SubSignals) rather than a silent drop.
func BuildSBOMAttestationAttachmentDecisions(envelopes []facts.Envelope) []SBOMAttestationAttachmentDecision {
	decisions, _, err := buildSBOMAttestationAttachmentDecisionsWithQuarantine(envelopes)
	if err != nil {
		// A non-decode fatal error here can only originate from a
		// programming bug in buildSBOMAttachmentIndex's dispatch (every
		// branch either quarantines or is unconditionally safe); callers of
		// this pre-typing-compatible entry point have no error return to
		// propagate it through, so surfacing zero decisions is the
		// pre-typing-equivalent degrade rather than a panic.
		return nil
	}
	return decisions
}

// buildSBOMAttestationAttachmentDecisionsWithQuarantine is the
// quarantine-aware variant Handle calls directly: it returns the same
// decisions BuildSBOMAttestationAttachmentDecisions does, plus the
// []factdecode.QuarantinedFact any malformed sbom/attestation fact produced, so the
// reducer intent path can record each as a visible input_invalid dead-letter.
// A non-decode fatal error (never expected on the production path — every
// buildSBOMAttachmentIndex branch either quarantines a classified decode
// failure or performs no decode) is propagated so the handler fails the whole
// intent for durable triage rather than silently degrading.
func buildSBOMAttestationAttachmentDecisionsWithQuarantine(
	envelopes []facts.Envelope,
) ([]SBOMAttestationAttachmentDecision, []factdecode.QuarantinedFact, error) {
	index, quarantined, err := buildSBOMAttachmentIndex(envelopes)
	if err != nil {
		return nil, nil, err
	}
	decisions := make([]SBOMAttestationAttachmentDecision, 0, len(index.documents))
	for _, doc := range index.documents {
		decisions = append(decisions, classifySBOMAttachmentDocument(doc, index))
	}
	sort.SliceStable(decisions, func(i, j int) bool {
		return decisions[i].DocumentID < decisions[j].DocumentID
	})
	return decisions, quarantined, nil
}

func sbomAttestationAttachmentFactKinds() []string {
	return []string{
		chain.SBOMDocumentFactKind,
		chain.SBOMComponentFactKind,
		chain.SBOMDependencyRelationshipFactKind,
		chain.SBOMExternalReferenceFactKind,
		chain.AttestationStatementFactKind,
		chain.AttestationSLSAProvenanceFactKind,
		chain.AttestationSignatureVerificationFactKind,
		chain.SBOMWarningFactKind,
		chain.OCIImageReferrerFactKind,
		reducercontract.ContainerImageIdentityFactKind,
		cloud.SSMHostPlatformFactKind,
	}
}

func sbomAttachmentActiveKeys(envelopes []facts.Envelope) []string {
	var keys []string
	for _, envelope := range envelopes {
		switch envelope.FactKind {
		case chain.SBOMDocumentFactKind:
			keys = append(
				keys,
				payloadcore.PayloadString(envelope.Payload, "subject_digest"),
				payloadcore.PayloadString(envelope.Payload, "subject_id"),
				payloadcore.PayloadString(envelope.Payload, "document_digest"),
				payloadcore.PayloadString(envelope.Payload, "document_id"),
			)
		case chain.SBOMComponentFactKind:
			keys = append(keys, payloadcore.PayloadString(envelope.Payload, "document_id"))
		case chain.SBOMDependencyRelationshipFactKind:
			keys = append(keys, payloadcore.PayloadString(envelope.Payload, "document_id"))
		case chain.SBOMExternalReferenceFactKind:
			keys = append(keys, payloadcore.PayloadString(envelope.Payload, "document_id"))
		case chain.AttestationStatementFactKind:
			keys = append(keys, PayloadStrings(envelope.Payload, "subject_digest", "subject_digests")...)
			keys = append(
				keys,
				payloadcore.PayloadString(envelope.Payload, "statement_digest"),
				payloadcore.PayloadString(envelope.Payload, "payload_digest"),
				payloadcore.PayloadString(envelope.Payload, "statement_id"),
			)
		case chain.AttestationSignatureVerificationFactKind:
			keys = append(
				keys,
				payloadcore.PayloadString(envelope.Payload, "statement_id"),
				payloadcore.PayloadString(envelope.Payload, "document_id"),
			)
		case chain.AttestationSLSAProvenanceFactKind:
			keys = append(keys, payloadcore.PayloadString(envelope.Payload, "statement_id"))
		case chain.SBOMWarningFactKind:
			keys = append(
				keys,
				payloadcore.PayloadString(envelope.Payload, "document_id"),
				payloadcore.PayloadString(envelope.Payload, "statement_id"),
			)
		case chain.OCIImageReferrerFactKind:
			keys = append(
				keys,
				payloadcore.PayloadString(envelope.Payload, "subject_digest"),
				payloadcore.PayloadString(envelope.Payload, "referrer_digest"),
			)
		case reducercontract.ContainerImageIdentityFactKind:
			keys = append(keys, payloadcore.PayloadString(envelope.Payload, "digest"))
		}
	}
	return payloadcore.UniqueSortedStrings(keys)
}

func appendUniqueFactEnvelopes(envelopes []facts.Envelope, active ...facts.Envelope) []facts.Envelope {
	if len(active) == 0 {
		return envelopes
	}
	seen := make(map[string]struct{}, len(envelopes)+len(active))
	for _, envelope := range envelopes {
		if envelope.FactID == "" {
			continue
		}
		seen[envelope.FactID] = struct{}{}
	}
	for _, envelope := range active {
		if envelope.FactID == "" {
			envelopes = append(envelopes, envelope)
			continue
		}
		if _, ok := seen[envelope.FactID]; ok {
			continue
		}
		seen[envelope.FactID] = struct{}{}
		envelopes = append(envelopes, envelope)
	}
	return envelopes
}

// NormalizedVerificationStatus lives in
// sbom_attestation_attachment_classify.go (moved out to keep this file under
// the package's 500-line cap).
