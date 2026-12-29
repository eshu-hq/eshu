// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evidence

import (
	"context"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/advisory"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evaluate"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/factload"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/cpe"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/ssm"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychainmodel"

	ssmhostfacts "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/ssmhost"
)

// SsmHostFactLoader loads admitted SSM host envelopes cross-scope, keyed by
// EC2 instance ID.
type SsmHostFactLoader interface {
	ListSSMHostFactEnvelopes(
		ctx context.Context,
		instanceIDs []string,
		limit int,
	) (envelopes []facts.Envelope, skipped int, truncated bool, err error)
}

// SsmHostApplicationFactLoader loads last-capture aws_ssm_host_application facts
// cross-scope for candidate CPE application names and name prefixes.
type SsmHostApplicationFactLoader interface {
	ListActiveSSMHostApplicationFacts(
		ctx context.Context,
		filter ssmhostfacts.PackageFilter,
	) (envelopes []facts.Envelope, truncated bool, err error)
}

// LoadSupplyChainImpactSSMHostFacts handles this operation in the evidence package.
func (h EvidenceLoader) LoadSupplyChainImpactSSMHostFacts(
	ctx context.Context,
	envelopes []facts.Envelope,
	budget *SupplyChainImpactEvidenceBudget,
) ([]facts.Envelope, bool, error) {
	loaded, _, truncated, err := h.LoadSupplyChainImpactSSMHostFactsWithStats(ctx, envelopes, budget)
	return loaded, truncated, err
}

// LoadSupplyChainImpactSSMHostFactsWithStats handles this operation in the evidence package.
func (h EvidenceLoader) LoadSupplyChainImpactSSMHostFactsWithStats(
	ctx context.Context,
	envelopes []facts.Envelope,
	budget *SupplyChainImpactEvidenceBudget,
) ([]facts.Envelope, int, bool, error) {
	appLoader, hasAppLoader := h.FactLoader.(SsmHostApplicationFactLoader)
	hostLoader, hasHostLoader := h.FactLoader.(SsmHostFactLoader)
	if !hasAppLoader && !hasHostLoader {
		return nil, 0, false, nil
	}

	var (
		out         []facts.Envelope
		skipped     int
		truncated   bool
		appInstance []string
	)
	if hasAppLoader && !budget.Exhausted() {
		var products []supplychainmodel.AffectedProduct
		for _, env := range envelopes {
			if env.FactKind != chain.VulnerabilityAffectedProductFactKind || env.IsTombstone {
				continue
			}
			if product, err := advisory.SupplyChainAffectedProductFromEnvelope(env); err == nil {
				products = append(products, product)
			}
		}
		names := cpe.CandidateHostApplicationNames(products)
		prefixes := cpe.CandidateHostApplicationNamePrefixes(products)
		if len(names) > 0 || len(prefixes) > 0 {
			appEnvs, appTruncated, err := appLoader.ListActiveSSMHostApplicationFacts(ctx, ssmhostfacts.PackageFilter{
				Names:                names,
				NamePrefixes:         prefixes,
				CaseInsensitiveNames: true,
				Limit:                budget.remaining(),
			})
			if err != nil {
				return nil, 0, false, factload.ClassifyFactLoadError(err)
			}
			if !budget.Charge(len(appEnvs)) {
				appTruncated = true
			}
			truncated = truncated || appTruncated
			appInstance = ssm.InstanceIDsFromEnvelopes(appEnvs)
			out = AppendUniqueSupplyChainImpactFacts(out, appEnvs...)
		}
	}

	targets := payloadcore.UniqueSortedStrings(append(supplyChainImpactSSMHostTargets(envelopes), appInstance...))
	if len(targets) == 0 || !hasHostLoader {
		return out, skipped, truncated, nil
	}
	if budget.Exhausted() {
		return out, skipped, true, nil
	}
	loaded, hostSkipped, hostTruncated, err := hostLoader.ListSSMHostFactEnvelopes(ctx, targets, budget.remaining())
	if err != nil {
		return nil, 0, false, factload.ClassifyFactLoadError(err)
	}
	skipped += hostSkipped
	if !budget.Charge(len(loaded)) {
		hostTruncated = true
	}
	truncated = truncated || hostTruncated
	for _, envelope := range loaded {
		if !admittedSSMHostEnvelope(envelope) {
			skipped++
			continue
		}
		out = AppendUniqueSupplyChainImpactFacts(out, envelope)
	}
	return out, skipped, truncated, nil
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
		if evaluate.SsmSchemaMajor(payloadcore.PayloadStr(envelope.Payload, "schema_version")) != "1" {
			return false
		}
	default:
		return false
	}
	return strings.TrimSpace(payloadcore.PayloadStr(envelope.Payload, "instance_id")) != ""
}

// supplyChainImpactSSMHostTargets derives the EC2 instance IDs one impact
// pass may anchor host findings against.
func supplyChainImpactSSMHostTargets(envelopes []facts.Envelope) []string {
	var targets []string
	for _, envelope := range envelopes {
		switch envelope.FactKind {
		case chain.SBOMDocumentFactKind, chain.AttestationStatementFactKind,
			reducercontract.SBOMAttestationAttachmentFactKind:
			if !isHostSubjectKind(payloadcore.PayloadStr(envelope.Payload, "subject_kind")) {
				continue
			}
			for _, candidate := range []string{
				payloadcore.PayloadStr(envelope.Payload, "subject_digest"),
				payloadcore.PayloadStr(envelope.Payload, "subject_id"),
			} {
				if trimmed := strings.TrimSpace(candidate); trimmed != "" {
					targets = append(targets, trimmed)
				}
			}
			for _, hostID := range payloadcore.PayloadStrings(envelope.Payload, "", "host_instance_ids") {
				if trimmed := strings.TrimSpace(hostID); trimmed != "" {
					targets = append(targets, trimmed)
				}
			}
		default:
			continue
		}
	}
	return payloadcore.UniqueSortedStrings(targets)
}

// isHostSubjectKind reports whether a raw subject_kind value declares a host
// surface.
func isHostSubjectKind(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "ami", "host", "ec2", "ec2_instance", "vm_host":
		return true
	default:
		return false
	}
}
