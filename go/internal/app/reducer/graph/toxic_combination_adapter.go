// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package graph

import (
	"context"

	toxiccombo "github.com/eshu-hq/eshu/go/internal/reducer/aws/risk/compound"
	awstoxic "github.com/eshu-hq/eshu/go/internal/storage/cypher/cloud/aws/security/toxic"
)

// ToxicCombinationReducerAdapter bridges the Cypher toxic combination writer to
// the reducer toxiccombo port.
type ToxicCombinationReducerAdapter struct {
	Writer *awstoxic.ToxicCombinationWriter
}

// ReadHostRiskSignals loads graph host risk signals for hostUIDs and converts
// them into reducer host risk inputs.
func (a ToxicCombinationReducerAdapter) ReadHostRiskSignals(ctx context.Context, hostUIDs []string) ([]toxiccombo.HostRiskInput, error) {
	signals, err := a.Writer.ReadHostRiskSignals(ctx, hostUIDs)
	if err != nil {
		return nil, err
	}
	out := make([]toxiccombo.HostRiskInput, 0, len(signals))
	for _, s := range signals {
		out = append(out, convertToxicSignals(s))
	}
	return out, nil
}

// WriteToxicCombinationFindings persists toxic combination findings for the
// given scope generation and evidence source.
func (a ToxicCombinationReducerAdapter) WriteToxicCombinationFindings(
	ctx context.Context, rows []map[string]any, scopeID, generationID, evidenceSource string,
) error {
	return a.Writer.WriteToxicCombinationFindings(ctx, rows, scopeID, generationID, evidenceSource)
}

// RetractToxicCombinationFindings retracts toxic combination findings for the
// given scopes, generation, and evidence source.
func (a ToxicCombinationReducerAdapter) RetractToxicCombinationFindings(
	ctx context.Context, scopeIDs []string, generationID, evidenceSource string,
) error {
	return a.Writer.RetractToxicCombinationFindings(ctx, scopeIDs, generationID, evidenceSource)
}

// RetractScopeToxicCombinationFindings retracts all toxic combination findings
// for the given scopes and evidence source.
func (a ToxicCombinationReducerAdapter) RetractScopeToxicCombinationFindings(
	ctx context.Context, scopeIDs []string, evidenceSource string,
) error {
	return a.Writer.RetractScopeToxicCombinationFindings(ctx, scopeIDs, evidenceSource)
}

func convertToxicSignals(s awstoxic.HostGraphSignals) toxiccombo.HostRiskInput {
	in := toxiccombo.HostRiskInput{
		UID: s.UID, ARN: s.ARN, ResourceID: s.ResourceID, Name: s.Name,
		AccountID: s.AccountID, Region: s.Region, Environment: s.Environment,
		IMDSv2Required: s.IMDSv2Required, IMDSHTTPEndpoint: s.IMDSHTTPEndpoint,
		IMDSHTTPPutHopLimit: s.IMDSHTTPPutHopLimit, PublicIPAssociated: s.PublicIPAssociated,
		IndirectlyExposed: s.IndirectlyExposed, IndirectWAFPosture: s.IndirectWAFPosture,
		IndirectOriginBypassRisk: s.IndirectOriginBypassRisk, IndirectEntryPointUID: s.IndirectEntryPointUID,
		InstanceProfileARN: s.InstanceProfileARN, LateralReachCount: s.LateralReachCount,
		LateralPeerUIDs: s.LateralPeerUIDs, LateralEvidenceIDs: s.LateralEvidenceIDs,
	}
	for _, e := range s.ExposureEdges {
		in.ExposureEdges = append(in.ExposureEdges, toxiccombo.ExposureEdge{
			EntryPointUID: e.EntryPointUID, EntryPointName: e.EntryPointName,
			ExposureMode: e.ExposureMode, WAFPosture: e.WAFPosture,
			OriginBypassRisk: e.OriginBypassRisk, SourceFactIDs: e.SourceFactIDs,
		})
	}
	for _, g := range s.BroadIAMGrants {
		in.BroadIAMGrants = append(in.BroadIAMGrants, toxiccombo.BroadIAMGrant{
			RoleUID: g.RoleUID, RoleARN: g.RoleARN, RoleName: g.RoleName,
			ScopeUID: g.ScopeUID, ScopeKind: g.ScopeKind, Service: g.Service,
			WildcardTier: g.WildcardTier, Actions: g.Actions,
			Conditioned: g.Conditioned, SourceFactIDs: g.SourceFactIDs,
		})
	}
	for _, r := range s.UnrestrictedEgress {
		in.UnrestrictedEgress = append(in.UnrestrictedEgress, toxiccombo.EgressRule{
			SGUID: r.SGUID, SGName: r.SGName, RuleUID: r.RuleUID,
			IPProtocol: r.IPProtocol, FromPort: r.FromPort, ToPort: r.ToPort,
			CIDR: r.CIDR, SourceFactID: r.SourceFactID,
		})
	}
	convertToxicInventorySignals(s, &in)
	return in
}

func convertToxicInventorySignals(s awstoxic.HostGraphSignals, in *toxiccombo.HostRiskInput) {
	for _, p := range s.SSMApplications {
		in.SSMApplications = append(in.SSMApplications, toxiccombo.SSMPackage{
			Name: p.Name, Version: p.Version, Release: p.Release,
			Architecture: p.Architecture, SourceFactID: p.SourceFactID,
		})
	}
	if s.SSMPlatform != nil {
		in.SSMPlatform = &toxiccombo.SSMPlatform{
			PlatformType: s.SSMPlatform.PlatformType, PlatformName: s.SSMPlatform.PlatformName,
			PlatformVersion: s.SSMPlatform.PlatformVersion, SourceFactID: s.SSMPlatform.SourceFactID,
		}
	}
	for _, rl := range s.RepoLinks {
		in.RepoLinks = append(in.RepoLinks, toxiccombo.RepoLink{
			RepoID: rl.RepoID, RepoName: rl.RepoName, LinkSource: rl.LinkSource,
		})
	}
	for _, ag := range s.AdvisoryGroups {
		in.AdvisoryGroups = append(in.AdvisoryGroups, toxiccombo.AdvisoryGroup{
			RepoID: ag.RepoID, AdvisoryGroupID: ag.AdvisoryGroupID, CVEIDs: ag.CVEIDs,
			AdvisoryIDs: ag.AdvisoryIDs, Ecosystem: ag.Ecosystem, PURL: ag.PURL,
		})
	}
	for _, rd := range s.RuntimeDeclarations {
		in.RuntimeDeclarations = append(in.RuntimeDeclarations, toxiccombo.RuntimeDecl{
			RepoID: rd.RepoID, Runtime: rd.Runtime, RawSpec: rd.RawSpec, SpecKind: rd.SpecKind,
			VersionMajor: rd.VersionMajor, VersionMinor: rd.VersionMinor, Distribution: rd.Distribution,
		})
	}
}
