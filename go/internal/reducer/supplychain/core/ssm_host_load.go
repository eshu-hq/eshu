// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package core

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/eshu-hq/eshu-sdk/factschema"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
	"github.com/eshu-hq/eshu/go/internal/reducer/factload"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/cpe"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/lifecycle"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/ssm"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychainmodel"
	ssmhostfacts "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/ssmhost"
)

// ssmHostFactLoader loads admitted SSM host envelopes cross-scope, keyed by
// EC2 instance ID.
type ssmHostFactLoader interface {
	ListSSMHostFactEnvelopes(
		ctx context.Context,
		instanceIDs []string,
		limit int,
	) (envelopes []facts.Envelope, skipped int, truncated bool, err error)
}

// ssmHostApplicationFactLoader loads last-capture aws_ssm_host_application facts
// cross-scope for candidate CPE application names and name prefixes.
type ssmHostApplicationFactLoader interface {
	ListActiveSSMHostApplicationFacts(
		ctx context.Context,
		filter ssmhostfacts.PackageFilter,
	) (envelopes []facts.Envelope, truncated bool, err error)
}

func (h SupplyChainImpactHandler) loadSupplyChainImpactSSMHostFacts(
	ctx context.Context,
	envelopes []facts.Envelope,
	budget *supplyChainImpactEvidenceBudget,
) ([]facts.Envelope, bool, error) {
	loaded, _, truncated, err := h.loadSupplyChainImpactSSMHostFactsWithStats(ctx, envelopes, budget)
	return loaded, truncated, err
}

func (h SupplyChainImpactHandler) loadSupplyChainImpactSSMHostFactsWithStats(
	ctx context.Context,
	envelopes []facts.Envelope,
	budget *supplyChainImpactEvidenceBudget,
) ([]facts.Envelope, int, bool, error) {
	appLoader, hasAppLoader := h.FactLoader.(ssmHostApplicationFactLoader)
	hostLoader, hasHostLoader := h.FactLoader.(ssmHostFactLoader)
	if !hasAppLoader && !hasHostLoader {
		return nil, 0, false, nil
	}

	var (
		out         []facts.Envelope
		skipped     int
		truncated   bool
		appInstance []string
	)
	if hasAppLoader && !budget.exhausted() {
		var products []supplychainmodel.AffectedProduct
		for _, env := range envelopes {
			if env.FactKind != chain.VulnerabilityAffectedProductFactKind || env.IsTombstone {
				continue
			}
			if product, err := supplyChainAffectedProductFromEnvelope(env); err == nil {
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
			if !budget.charge(len(appEnvs)) {
				appTruncated = true
			}
			truncated = truncated || appTruncated
			appInstance = ssm.InstanceIDsFromEnvelopes(appEnvs)
			out = appendUniqueSupplyChainImpactFacts(out, appEnvs...)
		}
	}

	targets := payloadcore.UniqueSortedStrings(append(supplyChainImpactSSMHostTargets(envelopes), appInstance...))
	if len(targets) == 0 || !hasHostLoader {
		return out, skipped, truncated, nil
	}
	if budget.exhausted() {
		return out, skipped, true, nil
	}
	loaded, hostSkipped, hostTruncated, err := hostLoader.ListSSMHostFactEnvelopes(ctx, targets, budget.remaining())
	if err != nil {
		return nil, 0, false, factload.ClassifyFactLoadError(err)
	}
	skipped += hostSkipped
	if !budget.charge(len(loaded)) {
		hostTruncated = true
	}
	truncated = truncated || hostTruncated
	for _, envelope := range loaded {
		if !admittedSSMHostEnvelope(envelope) {
			skipped++
			continue
		}
		out = appendUniqueSupplyChainImpactFacts(out, envelope)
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
		if ssmSchemaMajor(payloadcore.PayloadStr(envelope.Payload, "schema_version")) != "1" {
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

// supplyChainHostAppFromEnvelope decodes one aws_ssm_host_application
// envelope into a HostApplication while keeping supply_chain_impact's
// input_invalid quarantine contract without importing ssmhost decode logic.
func supplyChainHostAppFromEnvelope(envelope facts.Envelope) (supplychainmodel.HostApplication, error) {
	const kind = cloud.SSMHostApplicationFactKind
	payload := envelope.Payload
	inputErr := func(field string, err error) error {
		return factdecode.NewFactDecodeError(kind, &factschema.DecodeError{
			FactKind:       kind,
			Classification: factschema.ClassificationInputInvalid,
			Field:          field,
			Err:            err,
		})
	}
	for _, key := range []string{"partition", "account_id", "region", "instance_id", "resource_type", "source_type", "schema_version", "capture_time"} {
		if strings.TrimSpace(payloadcore.PayloadStr(payload, key)) == "" {
			return supplychainmodel.HostApplication{}, inputErr(key, fmt.Errorf("ssm host application is missing required field %q", key))
		}
	}
	if resourceType := payloadcore.PayloadStr(payload, "resource_type"); resourceType != "AWS::EC2::Instance" {
		return supplychainmodel.HostApplication{}, inputErr("resource_type", fmt.Errorf("ssm host application resource type %q is not EC2", resourceType))
	}
	if sourceType := payloadcore.PayloadStr(payload, "source_type"); sourceType != "AWS:Application" {
		return supplychainmodel.HostApplication{}, inputErr("source_type", fmt.Errorf("ssm host application source type %q is not allowlisted", sourceType))
	}
	if major := ssmSchemaMajor(payloadcore.PayloadStr(payload, "schema_version")); major != "1" {
		return supplychainmodel.HostApplication{}, inputErr("schema_version", fmt.Errorf("%w: ssm host application schema %q", factschema.ErrUnsupportedSchemaMajor, payloadcore.PayloadStr(payload, "schema_version")))
	}
	return supplychainmodel.HostApplication{
		FactID:     envelope.FactID,
		InstanceID: payloadcore.PayloadStr(payload, "instance_id"),
		Name:       payloadcore.PayloadStr(payload, "name"),
		Version:    payloadcore.PayloadStr(payload, "version"),
		PackageID:  payloadcore.PayloadStr(payload, "package_id"),
	}, nil
}

// ssmSchemaMajor returns the major component of a dotted schema version.
func ssmSchemaMajor(version string) string {
	if cut := strings.Index(version, "."); cut >= 0 {
		return version[:cut]
	}
	return version
}

func collectSSMEOLSpecs(apps []ssm.HostApplicationRecord, asOf time.Time) []lifecycle.StandaloneSpec {
	var specs []lifecycle.StandaloneSpec
	for _, app := range apps {
		risk, ok := lifecycle.ResolveArtifact("ssm", app.PackageName, "", app.Version, asOf)
		if !ok || !lifecycle.IsActionableEOL(risk) {
			continue
		}
		spec := newStandaloneEOLSpec(
			risk, "ssm", app.PackageID, app.PackageName, "", app.Version, ssm.RuntimeReachabilitySSMHost,
			append(slices.Clone(app.EvidencePath), "eol_catalog"), app.EvidenceFacts,
		)
		spec.SubjectKind = app.SubjectKind
		spec.SubjectID = app.SubjectID
		spec.HostInstanceID = app.HostInstanceID
		specs = append(specs, spec)
	}
	return specs
}
