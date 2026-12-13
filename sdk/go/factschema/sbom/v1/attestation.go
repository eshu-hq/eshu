// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package v1

// Statement is the schema-version-1 typed payload for the
// "attestation.statement" fact kind: one in-toto attestation statement
// observed on an artifact.
//
// StatementID is the only required field: the attestation runtime collector
// (runtime.attestationStatementEnvelope) always sets it — even on a
// parse-failure statement (attestationEnvelopes builds a malformed-status
// Statement before the parse error is known) — and it is the reducer's join
// key back to a statement's verification/warning evidence (index.documents,
// index.verifications, index.warnings all key by statement_id). A statement
// whose identifier is absent could never be attached to its verification
// evidence, matching the same accuracy contract Document.DocumentID protects
// for the SBOM side of this family.
type Statement struct {
	// StatementID is the collector-derived stable statement identifier.
	// Required — the reducer's sole index key for a statement.
	StatementID string `json:"statement_id"`

	// StatementDigest is the SHA-256 digest of the raw statement bytes.
	// Optional: always emitted.
	StatementDigest *string `json:"statement_digest,omitempty"`

	// PayloadDigest is the statement's payload digest, distinct from
	// StatementDigest when the collector separates envelope and payload
	// hashing. Optional.
	PayloadDigest *string `json:"payload_digest,omitempty"`

	// SubjectDigest is the single resolved subject digest when the statement
	// names exactly one subject. Optional: empty when the statement carries
	// zero or more than one subject (see SubjectDigests).
	SubjectDigest *string `json:"subject_digest,omitempty"`

	// SubjectDigests lists every subject digest the statement names.
	// Optional: more than one entry means the reducer cannot choose one
	// canonical image attachment (SBOMAttachmentAmbiguousSubject).
	SubjectDigests []string `json:"subject_digests,omitempty"`

	// SubjectKind classifies the subject this attestation statement describes
	// when a host, AMI, or explicit container-image subject is declared (for
	// example "ami", "host", "ec2", "ec2_instance", "vm_host", or
	// "container_image"). Optional: omitted by legacy container-digest
	// producers.
	SubjectKind *string `json:"subject_kind,omitempty"`

	// SubjectID identifies the non-digest subject when SubjectKind names a
	// host or AMI surface (for example an AMI id "ami-..." or EC2 instance id
	// "i-..."). Optional: omitted when the subject is identified solely by
	// content digest.
	SubjectID *string `json:"subject_id,omitempty"`

	// ParseStatus is the collector's parse outcome ("parsed", "malformed").
	// Optional: an absent value defaults to "parsed" on the reducer's read
	// side.
	ParseStatus *string `json:"parse_status,omitempty"`

	// VerificationStatus is a statement-level verification outcome the
	// collector observed inline, distinct from a separate
	// attestation.signature_verification fact. Optional: empty when
	// verification is reported only through the separate kind.
	VerificationStatus *string `json:"verification_status,omitempty"`

	// VerificationPolicy names the policy VerificationStatus was evaluated
	// against. Optional.
	VerificationPolicy *string `json:"verification_policy,omitempty"`

	// AttestationFormat is the attestation envelope format (always "in-toto"
	// on the current collector path). Optional.
	AttestationFormat *string `json:"attestation_format,omitempty"`

	// AttestationVersion is the in-toto statement's own "_type" field value.
	// Optional: empty on a malformed statement the collector could not
	// parse.
	AttestationVersion *string `json:"attestation_version,omitempty"`

	// PredicateType is the in-toto statement's "predicateType" (for example
	// "https://slsa.dev/provenance/v1"). Optional: empty on a malformed
	// statement.
	PredicateType *string `json:"predicate_type,omitempty"`

	// SourceFormat is the source attestation encoding ("json" today).
	// Optional.
	SourceFormat *string `json:"source_format,omitempty"`
}

// SignatureVerification is the schema-version-1 typed payload for the
// "attestation.signature_verification" fact kind: one signature or provenance
// verification result for an attestation statement or SBOM document.
//
// StatementID is the only required field: the attestation runtime collector
// (runtime.attestationVerificationEnvelope) always sets it, and it is the
// reducer's join key back to the statement it verifies (index.verifications
// keyed by firstNonBlank(statement_id, document_id)). DocumentID is optional
// because a verification fact can also be reported for an SBOM document
// directly (the reducer's key resolution accepts either), not only for an
// attestation statement.
type SignatureVerification struct {
	// StatementID is the verified attestation statement's identifier.
	// Required — the reducer's primary join key for a verification result.
	StatementID string `json:"statement_id"`

	// DocumentID is the verified SBOM document's identifier, when the
	// verification targets a document rather than a statement. Optional:
	// the reducer's index falls back to this key when StatementID resolves
	// to no known statement.
	DocumentID *string `json:"document_id,omitempty"`

	// StatementDigest is the SHA-256 digest of the verified statement.
	// Optional: always emitted by the current runtime verifier.
	StatementDigest *string `json:"statement_digest,omitempty"`

	// VerificationResult is the raw provider-reported verification outcome
	// (before the reducer's normalizedVerificationStatus mapping). Optional.
	VerificationResult *string `json:"verification_result,omitempty"`

	// VerificationStatus mirrors VerificationResult on the current collector
	// path (attestationVerificationEnvelope sets both to the same value).
	// Optional.
	VerificationStatus *string `json:"verification_status,omitempty"`

	// VerificationPolicy names the policy the verification was evaluated
	// against. Optional.
	VerificationPolicy *string `json:"verification_policy,omitempty"`

	// VerificationSubject is the subject digest the verification targeted,
	// when the collector reports it separately from the statement's own
	// subject fields. Optional.
	VerificationSubject *string `json:"verification_subject,omitempty"`

	// The fields below were added by eshu-sdk#110 for DSSE envelope and
	// Cosign/Sigstore keyless verification evidence. All are optional, so a
	// payload from an older collector still decodes. They record what the
	// verifier checked; they never carry the signature, certificate, or
	// envelope bytes.

	// DSSEEnvelopeVerified reports whether the DSSE envelope signature over
	// the statement payload verified. Optional: nil means the collector did
	// not attempt envelope verification.
	DSSEEnvelopeVerified *bool `json:"dsse_envelope_verified,omitempty"`

	// VerifierIdentity is the signer identity the verifier accepted (for
	// Sigstore keyless signing, the certificate identity such as a workflow
	// URI). Optional.
	VerifierIdentity *string `json:"verifier_identity,omitempty"`

	// Issuer is the OIDC issuer bound into the signing certificate (for
	// example "https://token.actions.githubusercontent.com"). Optional.
	Issuer *string `json:"issuer,omitempty"`

	// SubjectAlternativeName is the signing certificate's subject
	// alternative name. Optional.
	SubjectAlternativeName *string `json:"subject_alternative_name,omitempty"`

	// RekorLogIndex is the transparency log index of the signature's Rekor
	// entry. Optional pointer so nil (no entry) stays distinct from index 0.
	RekorLogIndex *int64 `json:"rekor_log_index,omitempty"`

	// RekorLogID is the Rekor log identifier (the log's public key hash).
	// Optional.
	RekorLogID *string `json:"rekor_log_id,omitempty"`

	// RekorIntegratedTime is the time Rekor integrated the entry (RFC 3339).
	// Optional.
	RekorIntegratedTime *string `json:"rekor_integrated_time,omitempty"`

	// TransparencyLogVerified reports whether the Rekor inclusion proof or
	// signed entry timestamp verified. Optional: nil means the collector did
	// not check the transparency log.
	TransparencyLogVerified *bool `json:"transparency_log_verified,omitempty"`
}

// SLSAProvenance is the schema-version-1 typed payload for the
// "attestation.slsa_provenance" fact kind: one SLSA provenance predicate
// extracted from an in-toto attestation statement.
//
// The SBOM runtime collector emits this kind
// (runtime.attestationSLSAProvenanceEnvelopes) for a statement whose
// predicateType is in the closed set of known SLSA provenance URIs
// (https://slsa.dev/provenance/{v1,v0.2,v0.1}); PredicateType and BuilderID
// are decoded from the predicate at the field path each version defines (v1:
// runDetails.builder.id; v0.2/v0.1: builder.id). Materials and ConfigSource
// (#5456) extend this same version-aware decode: v1 sources them from
// buildDefinition.resolvedDependencies[]/externalParameters.configSource,
// v0.2/v0.1 from predicate.materials[]/invocation.configSource. The reducer's
// buildSBOMAttachmentIndex decodes and joins this kind onto its owning
// statement's attachment decision by StatementID, surfacing
// SLSAProvenancePredicateType/SLSAProvenanceBuilderID (and, since #5456, the
// materials/config source evidence) on the attachments read surface.
// StatementID is required, matching the join-key discipline every other kind
// in this family uses.
type SLSAProvenance struct {
	// StatementID is the owning attestation statement's identifier.
	// Required — matches the join-key convention Statement and
	// SignatureVerification already use in this family.
	StatementID string `json:"statement_id"`

	// PredicateType is the SLSA predicate type URI. Optional.
	PredicateType *string `json:"predicate_type,omitempty"`

	// BuilderID is the SLSA provenance builder identity, when reported.
	// Optional.
	BuilderID *string `json:"builder_id,omitempty"`

	// Materials lists the build's resolved input artifacts (v1:
	// buildDefinition.resolvedDependencies[]; v0.2/v0.1: predicate.materials[]).
	// Optional: empty when the predicate reports no materials.
	Materials []SLSAMaterial `json:"materials,omitempty"`

	// ConfigSource is the build definition's config/source-of-truth reference
	// (v1: buildDefinition.externalParameters.configSource; v0.2/v0.1:
	// predicate.invocation.configSource). Optional: nil when the predicate
	// reports no config source.
	ConfigSource *SLSAConfigSource `json:"config_source,omitempty"`
}

// SLSAMaterial is one build input artifact from a SLSA provenance predicate's
// materials (v0.2/v0.1) or resolved dependencies (v1) list.
type SLSAMaterial struct {
	// URI identifies the material artifact (for example a git+https source
	// URL). Optional.
	URI *string `json:"uri,omitempty"`

	// Digest maps each reported digest algorithm (e.g. "sha1", "gitCommit")
	// to its hex value. Optional: empty when the predicate reports no digest
	// for this material.
	Digest map[string]string `json:"digest,omitempty"`
}

// SLSAConfigSource is a SLSA provenance predicate's build definition config
// source (v1: buildDefinition.externalParameters.configSource; v0.2/v0.1:
// predicate.invocation.configSource) — the source-of-truth repository, ref,
// and entry point the build was invoked from.
type SLSAConfigSource struct {
	// URI identifies the config source repository (for example a
	// git+https URL with a ref suffix). Optional.
	URI *string `json:"uri,omitempty"`

	// Digest maps each reported digest algorithm (e.g. "sha1", "gitCommit")
	// to its hex value, typically the resolved commit. Optional.
	Digest map[string]string `json:"digest,omitempty"`

	// EntryPoint names the build definition entry point (for example a
	// workflow file path) within the config source. Optional.
	EntryPoint *string `json:"entry_point,omitempty"`
}
