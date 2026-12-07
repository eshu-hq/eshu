// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package core

import (
	"context"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/factload"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
)

// ssmHostFactLoader loads admitted SSM host envelopes cross-scope, keyed by
// EC2 instance ID. The interface is declared with only leaf types
// (context.Context, []string, int, []facts.Envelope) rather than the
// postgres store type, because internal/reducer cannot import
// internal/storage/postgres: the production postgres.FactStore
// method (ListSSMHostFactEnvelopes) satisfies this signature, and a
// compile-time assertion in the core_test package pins that (the handler
// reaches the reader through a runtime type assertion, and a drifted
// signature would skip the stage silently and leave every host-anchored
// finding unformed).
//
// The read is narrowed to instance IDs because the finding set of one impact
// intent depends only on hosts its own scope's evidence names (SBOM
// attachment subjects); an unkeyed fleet-wide host read would be unbounded.
// An intent with no host-kind subject reads nothing and is not partial: a
// host-anchored finding always names its instance, so no named instance
// means no host finding is possible.
type ssmHostFactLoader interface {
	ListSSMHostFactEnvelopes(
		ctx context.Context,
		instanceIDs []string,
		limit int,
	) (envelopes []facts.Envelope, skipped int, truncated bool, err error)
}

// loadSupplyChainImpactSSMHostFacts loads SSM host inventory evidence for
// one supply-chain-impact intent through the cross-scope instance reader,
// narrowed to the EC2 instances the intent's own SBOM evidence names
// (supplyChainImpactSSMHostTargets). Before this stage existed, the pass
// indexed aws_ssm_host_* facts only from its own scope load
// (supplyChainImpactFactKinds), which never carries them in production: SSM
// facts live in AWS collector scopes, and no supply-chain intent fires
// there. The index stayed empty and every host-anchored match silently never
// happened.
//
// Quarantine policy: the stage admits only rows naming a usable instance
// identity (and, for application rows, the supported schema major); anything
// else is dropped and counted, never triaged as the pass's input_invalid,
// because the owning ssm-host materialization pass owns that family's
// validation and a corrupt AWS row must not veto an unrelated supply-chain
// pass. A read error fails the intent closed like every other expansion
// stage, so a down reader degrades to no finding rather than a finding the
// pass cannot defend.
func (h SupplyChainImpactHandler) loadSupplyChainImpactSSMHostFacts(
	ctx context.Context,
	envelopes []facts.Envelope,
	budget *supplyChainImpactEvidenceBudget,
) ([]facts.Envelope, int, error) {
	loader, ok := h.FactLoader.(ssmHostFactLoader)
	if !ok {
		return nil, 0, nil
	}
	targets := supplyChainImpactSSMHostTargets(envelopes)
	if len(targets) == 0 {
		return nil, 0, nil
	}
	loaded, skipped, _, err := loader.ListSSMHostFactEnvelopes(ctx, targets, budget.remaining())
	if err != nil {
		return nil, 0, factload.ClassifyFactLoadError(err)
	}
	budget.charge(len(loaded))
	out := make([]facts.Envelope, 0, len(loaded))
	for _, envelope := range loaded {
		if !admittedSSMHostEnvelope(envelope) {
			skipped++
			continue
		}
		out = append(out, envelope)
	}
	return out, skipped, nil
}

// admittedSSMHostEnvelope reports whether a cross-scope SSM host envelope
// carries the identity the impact joins need: a known inventory kind, a
// non-blank instance ID, and — for application rows, which carry a versioned
// contract — the supported schema major. Platform rows carry no
// schema_version key, so they pass on kind and identity alone.
func admittedSSMHostEnvelope(envelope facts.Envelope) bool {
	switch envelope.FactKind {
	case cloud.SSMHostPlatformFactKind:
	case cloud.SSMHostApplicationFactKind:
		if ssmSchemaMajor(payloadcore.PayloadStr(envelope.Payload, "schema_version")) != "1" {
			return false
		}
	default:
		return false
	}
	return strings.TrimSpace(payloadcore.PayloadStr(envelope.Payload, "instance_id")) != ""
}

// supplyChainImpactSSMHostTargets derives the EC2 instance IDs one impact
// pass may anchor host findings against: the subjects of in-scope SBOM
// documents, attestation statements, and attestation attachments that
// declare a host surface (subject_kind "ami", "host", or "ec2"). Image
// subjects never qualify, even when shaped like an instance ID: only an
// explicit host surface keys a cross-scope host read, so a collector that
// mislabels a subject fails closed instead of joining a stranger's host.
func supplyChainImpactSSMHostTargets(envelopes []facts.Envelope) []string {
	var targets []string
	for _, envelope := range envelopes {
		var subject string
		switch envelope.FactKind {
		case chain.SBOMDocumentFactKind, chain.AttestationStatementFactKind,
			reducercontract.SBOMAttestationAttachmentFactKind:
			if !isHostSubjectKind(payloadcore.PayloadStr(envelope.Payload, "subject_kind")) {
				continue
			}
			subject = payloadcore.PayloadStr(envelope.Payload, "subject_digest")
		default:
			continue
		}
		if strings.TrimSpace(subject) == "" {
			continue
		}
		targets = append(targets, subject)
	}
	return payloadcore.UniqueSortedStrings(targets)
}

// isHostSubjectKind reports whether a raw subject_kind value declares a host
// surface. It mirrors the sbomattest classifier's vocabulary without
// importing that family: both read the same additive collector key.
func isHostSubjectKind(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "ami", "host", "ec2":
		return true
	default:
		return false
	}
}
