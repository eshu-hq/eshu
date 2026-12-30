// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package decode

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"go.opentelemetry.io/otel/metric"

	"github.com/eshu-hq/eshu-sdk/factschema"
	"github.com/eshu-hq/eshu/go/internal/facts"
	factenvelope "github.com/eshu-hq/eshu/go/internal/facts/envelope"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	log "github.com/eshu-hq/eshu/go/pkg/log"
)

// This file is the GENERIC, family-neutral projector-side counterpart to the
// reducer's factschema_decode.go quarantine apparatus (Contract System v1
// §3.2). It introduces the typed-decode seam into the projector's canonical
// extractors for the first time. It is deliberately NOT oci-specific: the
// terraform_state canonical extractor (and any future typed projector family)
// reuses PartitionFailures / recordQuarantinedFacts / factschemaEnvelope
// verbatim, so the per-fact fault-isolation contract is defined once.
//
// Why per-fact quarantine, not a whole-work-item fail: the projector's
// BuildMaterialization builds one repository generation's entire graph
// (files, entities, terraform, packages, oci) and returns no error per fact. A
// malformed oci fact must NOT fail that whole build — that would drop every
// valid file/entity/package for the repo, an accuracy regression far worse than
// the one malformed fact. Instead the extractor SKIPS the one bad fact
// (recording it as a visible input_invalid dead-letter) and keeps projecting
// every valid fact, OCI and non-OCI. This mirrors the reducer's proven
// per-fact model.

// Error wraps a classified *factschema.DecodeError so the
// projector's quarantine path can read the missing field and classification.
// Unlike the reducer's factDecodeError it is not wired into a durable
// queue-failure interface: a quarantined projector fact is recorded as a
// per-fact metric + structured log and skipped, never surfaced as a whole
// work-item failure_class (the projector's canonical build is not per-fact on
// the queue path). The classification value is byte-equal to
// FailureClassInputInvalid ("input_invalid") by the by-value contract Contract
// System v1 mandates (the contracts module cannot import go/internal, so the
// projector maps the classification by value).
type Error struct {
	// factKind is the fact kind that failed to decode, for the error message.
	factKind string
	// err is the underlying classified *factschema.DecodeError.
	err *factschema.DecodeError
}

// Error implements the error interface, naming the fact kind and the underlying
// classified decode failure.
func (e *Error) Error() string {
	return fmt.Sprintf("decode %s payload: %s", e.factKind, e.err.Error())
}

// Unwrap exposes the underlying *factschema.DecodeError so errors.As/errors.Is
// can reach it (and its ErrUnsupportedSchemaMajor sentinel).
func (e *Error) Unwrap() error {
	return e.err
}

// NewError wraps a decode error returned by a factschema Decode*
// function into the projector's classified decode failure. It expects a
// *factschema.DecodeError (the only error the Decode* seam returns); a
// different error is still wrapped with the input_invalid classification so the
// fact is quarantined rather than mistaken for a valid decode.
func NewError(factKind string, err error) *Error {
	var decodeErr *factschema.DecodeError
	if errors.As(err, &decodeErr) {
		return &Error{factKind: factKind, err: decodeErr}
	}
	return &Error{
		factKind: factKind,
		err: &factschema.DecodeError{
			FactKind:       factKind,
			Classification: factschema.ClassificationInputInvalid,
			Err:            err,
		},
	}
}

// QuarantinedFact records one fact a projector canonical extractor could not
// decode because its payload was missing a required field (an input_invalid
// decode failure). The extractor skips it (still projecting every valid fact in
// the batch) and returns it so the caller can emit a visible, per-fact
// dead-letter — a metric increment plus a structured error log naming the fact
// and field — rather than silently dropping the fact as the pre-typing
// extractor did.
type QuarantinedFact struct {
	// FactID is the durable fact identifier of the malformed fact, so an
	// operator can locate the exact fact in fact_records.
	FactID string
	// FactKind is the malformed fact's kind.
	FactKind string
	// Field is the required payload key that was absent or null.
	Field string
	// Classification is the decode classification (always input_invalid for a
	// quarantined fact; a non-input_invalid error is returned fatally by
	// PartitionFailures).
	Classification string
}

// Stage labels for the canonical extractors. Each is the bounded value the
// extractor reports as the stage dimension on
// eshu_dp_projector_input_invalid_facts_total, and the value
// [QuarantinedFactStage] maps a quarantined fact's kind onto. The set is
// bounded on purpose: an unbounded stage dimension would make the metric
// unusable at repo scale.
//
// They live here rather than with their extractors because the quarantine path
// maps fact kinds onto them, and a label owned by the canonical package would
// make decode depend on canonical while canonical already depends on decode.
const (
	// CodegraphCanonicalStage labels the source-local codegraph extractor.
	CodegraphCanonicalStage = "codegraph_canonical"
	// OCIRegistryCanonicalStage labels the OCI registry extractor.
	OCIRegistryCanonicalStage = "oci_registry_canonical"
	// PackageRegistryCanonicalStage labels the package registry extractor.
	PackageRegistryCanonicalStage = "package_registry_canonical"
	// TerraformStateCanonicalStage labels the terraform_state extractor.
	TerraformStateCanonicalStage = "terraform_state_canonical"
)

// PartitionFailures is the single classifier every projector canonical
// extractor routes a decode error through. It enforces the projector fault-
// isolation contract, mirroring the reducer's partitionDecodeFailures:
//
//   - A *Error with ClassificationInputInvalid (a missing/null
//     required field) is QUARANTINABLE: it returns a QuarantinedFact and true,
//     so the extractor skips that one fact and keeps projecting the rest. The
//     fact is non-retryable — replaying it unchanged can never succeed — so
//     dropping it and recording it as a visible dead-letter is correct, not a
//     silent swallow.
//   - ANY OTHER error (including an unsupported schema major, which is version
//     skew rather than a malformed individual payload) is FATAL: it returns
//     (zero, false, err), so the caller propagates it. An unsupported schema
//     major must fail loudly rather than be quarantined per-fact, because it can
//     succeed once the projector supports the major.
//
// Routing every decode error through this ONE helper stops a future family
// migration from inline `if err != nil { skip }` swallowing a real error — the
// swallowed-error failure the root AGENTS.md accuracy-first rule forbids.
func PartitionFailures(env facts.Envelope, err error) (QuarantinedFact, bool, error) {
	var decodeErr *Error
	if errors.As(err, &decodeErr) &&
		decodeErr.err.Classification == factschema.ClassificationInputInvalid &&
		!errors.Is(err, factschema.ErrUnsupportedSchemaMajor) {
		return QuarantinedFact{
			FactID:         env.FactID,
			FactKind:       env.FactKind,
			Field:          decodeErr.err.Field,
			Classification: decodeErr.err.Classification,
		}, true, nil
	}
	return QuarantinedFact{}, false, err
}

// RecordQuarantinedFacts emits the visible, operator-diagnosable
// dead-letter for each fact a projector canonical extractor quarantined during
// decode: it increments the eshu_dp_projector_input_invalid_facts_total counter
// (labeled by stage and fact_kind) and logs one structured error per fact
// naming the fact id and the missing required field, then returns the count.
// This is the difference from the pre-typing silent skip — a quarantined fact
// is a first-class, dashboard-visible, log-searchable event.
//
// It is safe to call with a nil instruments pointer (the counter is skipped,
// the logs still emit) and with an empty slice (a no-op returning 0). stage is
// the bounded projector extractor label (for example "oci_registry_canonical").
func RecordQuarantinedFacts(
	ctx context.Context,
	instruments *telemetry.Instruments,
	stage string,
	scopeID, generationID string,
	quarantined []QuarantinedFact,
) int {
	for _, q := range quarantined {
		if instruments != nil && instruments.ProjectorInputInvalidFacts != nil {
			instruments.ProjectorInputInvalidFacts.Add(ctx, 1, metric.WithAttributes(
				telemetry.AttrStage(stage),
				telemetry.AttrFactKind(q.FactKind),
			))
		}
		slog.ErrorContext(
			ctx, "projector input_invalid fact quarantined",
			slog.String("stage", stage),
			log.ScopeID(scopeID),
			log.GenerationID(generationID),
			slog.String("fact_id", q.FactID),
			slog.String("fact_kind", q.FactKind),
			slog.String("missing_field", q.Field),
			slog.String("failure_class", q.Classification),
		)
	}
	return len(quarantined)
}

// factschemaEnvelope adapts a go/internal/facts.Envelope to the contracts-module
// factschema.Envelope the Decode* seam accepts through the generated shared
// adapter. Keeping this wrapper preserves the projector-local call sites while
// making factenvelope the single source for field mapping and version-less
// schema normalization.
func factschemaEnvelope(env facts.Envelope) factschema.Envelope {
	return factenvelope.FactSchemaFromInternal(env)
}

// GroupQuarantinedFactsByStage partitions a MERGED QuarantinedFact slice — as
// BuildMaterialization returns, appending across every typed
// canonical extractor — by each fact's own originating stage label
// (QuarantinedFactStage), so a caller recording the visible input_invalid
// dead-letter attributes each fact to the extractor that actually quarantined
// it rather than a single hardcoded stage borrowed from whichever family
// happened to be migrated first. Grouping (rather than tagging QuarantinedFact
// with a stage field) keeps the fact-kind-to-stage mapping in one place instead
// of every extractor call site.
func GroupQuarantinedFactsByStage(quarantined []QuarantinedFact) map[string][]QuarantinedFact {
	if len(quarantined) == 0 {
		return nil
	}
	grouped := make(map[string][]QuarantinedFact, 3)
	for _, q := range quarantined {
		stage := QuarantinedFactStage(q.FactKind)
		grouped[stage] = append(grouped[stage], q)
	}
	return grouped
}

// unknownCanonicalStage is the bounded fallback telemetry stage label
// QuarantinedFactStage returns when a fact kind matches no known prefix. It is
// a deliberate, distinct label rather than borrowing any one family's stage:
// an unrecognized kind reaching the quarantine path means a NEW typed family
// was wired into BuildMaterialization without a matching
// quarantinedFactStagePrefixes entry, and attributing its dead-letters to an
// unrelated family (oci_registry, say) would mislead an operator. The label is
// bounded (one constant), so it does not inflate metric cardinality.
const unknownCanonicalStage = "unknown_canonical"

// stagePrefix pairs a fact-kind PREFIX with the bounded telemetry stage label
// of the canonical extractor that decodes it.
type stagePrefix struct {
	prefix string
	stage  string
}

// quarantinedFactStagePrefixes is the ORDERED (longest-prefix-first)
// prefix→stage table QuarantinedFactStage matches against. Order is explicit
// rather than relying on Go map iteration (which is randomized): the three
// prefixes are mutually exclusive today, but a randomized map made the routing
// non-deterministic against a future overlapping prefix, so the ordered slice
// removes that latent hazard entirely. Longest-prefix-first means a more
// specific prefix always wins over a shorter one that is its proper prefix. A
// new typed family adds one entry here instead of another if/else branch.
var quarantinedFactStagePrefixes = []stagePrefix{
	{prefix: "package_registry.", stage: PackageRegistryCanonicalStage},
	{prefix: "terraform_state", stage: TerraformStateCanonicalStage},
	{prefix: "oci_registry.", stage: OCIRegistryCanonicalStage},
	{prefix: "repository", stage: CodegraphCanonicalStage},
	{prefix: "file", stage: CodegraphCanonicalStage},
}

// QuarantinedFactStage returns the bounded telemetry stage label for the
// canonical extractor that owns factKind, matching quarantinedFactStagePrefixes
// in order. An unrecognized kind returns unknownCanonicalStage — a distinct,
// operator-honest label — rather than silently borrowing another family's
// stage.
func QuarantinedFactStage(factKind string) string {
	for _, entry := range quarantinedFactStagePrefixes {
		if strings.HasPrefix(factKind, entry.prefix) {
			return entry.stage
		}
	}
	return unknownCanonicalStage
}
