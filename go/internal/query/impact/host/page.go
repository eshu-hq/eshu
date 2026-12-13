// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package host

import "github.com/eshu-hq/eshu/go/internal/query/pagination"

// MaxOffset is the inclusive upper bound on the host dossier offset. It keeps
// the section read window (offset+limit) at or below scopedSectionFetchCap
// even at MaxLimit. An unscoped section read probes window+1 rows; a scoped
// read fetches scopedFetchLimit(window) rows, at most 5x the window, before
// the grant filter trims them.
const MaxOffset = scopedSectionFetchCap - MaxLimit

// sectionPage cuts the same [offset, offset+limit) window from every section
// list of the dossier, so one continuation offset advances all sections
// together. returned is the longest section page, which equals limit
// whenever a section has rows past the page.
type sectionPage struct {
	offset   int
	limit    int
	returned int
	hasMore  bool
}

// pageList returns one list's window and records whether rows remain past it.
func pageList[T any](p *sectionPage, items []T) []T {
	end := p.offset + p.limit
	if len(items) > end {
		p.hasMore = true
	}
	if len(items) == 0 {
		return items
	}
	if p.offset >= len(items) {
		return make([]T, 0)
	}
	if end > len(items) {
		end = len(items)
	}
	page := items[p.offset:end]
	p.returned = max(p.returned, len(page))
	return page
}

// pageDossier cuts the offset page from every top-level section list of a
// dossier read with sectionReadEcho, then attaches next_offset and the
// canonical pagination block. saturated reports that a section read hit its
// probe, so rows may exist past the page even when no list is longer than it.
// Nested per-row slices (CVEs, via_uids, ports) stay bounded by their own caps.
func pageDossier(resp *Response, offset, limit int, saturated bool) {
	p := &sectionPage{offset: offset, limit: limit, hasMore: saturated}
	resp.IngressEdge.EntryPoints = pageList(p, resp.IngressEdge.EntryPoints)
	posture := &resp.HostPostureAndCVEs
	posture.Applications = pageList(p, posture.Applications)
	posture.EOLFindings = pageList(p, posture.EOLFindings)
	posture.Advisories = pageList(p, posture.Advisories)
	posture.RunningContainerImages = pageList(p, posture.RunningContainerImages)
	posture.ToxicCombinations = pageList(p, posture.ToxicCombinations)
	iam := &resp.IAMBlastRadius
	iam.Roles = pageList(p, iam.Roles)
	iam.AssumableRoles = pageList(p, iam.AssumableRoles)
	iam.EscalationTargets = pageList(p, iam.EscalationTargets)
	iam.BroadWildcardGrants = pageList(p, iam.BroadWildcardGrants)
	iam.EffectivePermissions = pageList(p, iam.EffectivePermissions)
	lateral := &resp.VPCLateralReachability
	lateral.LateralPeers = pageList(p, lateral.LateralPeers)
	lateral.UnrestrictedEgressRules = pageList(p, lateral.UnrestrictedEgressRules)
	code := &resp.CodeAndIaCOwnership
	code.TerraformHCLHandles = pageList(p, code.TerraformHCLHandles)
	code.DeploymentPipelines = pageList(p, code.DeploymentPipelines)
	code.Authoritative.Workloads = pageList(p, code.Authoritative.Workloads)
	code.Authoritative.TerraformState = pageList(p, code.Authoritative.TerraformState)
	code.Authoritative.Repositories = pageList(p, code.Authoritative.Repositories)
	code.HeuristicTagCandidates = pageList(p, code.HeuristicTagCandidates)
	resp.ForensicLogLocations.Sinks = pageList(p, resp.ForensicLogLocations.Sinks)
	resp.ActiveSecurityFindings.Findings = pageList(p, resp.ActiveSecurityFindings.Findings)
	attachPage(resp, p.returned, offset, limit, p.hasMore)
}

// attachPage writes next_offset and the canonical offset pagination block.
// Totals are lower bounds because the dossier runs no count reads. A
// continuation past MaxOffset is withheld (has_more stays true) so no
// response names an offset validateRequest would reject.
func attachPage(resp *Response, returned, offset, limit int, hasMore bool) {
	resp.NextOffset = nil
	resp.Pagination = pagination.OffsetLowerBound(returned, limit, offset, hasMore, "")
	next := offset + returned
	if next > MaxOffset {
		resp.Pagination.NextArgs = nil
		return
	}
	if hasMore && returned > 0 {
		resp.NextOffset = &next
	}
}

// sectionReadEcho is the echo the section reads run with: each section reads
// offset+limit rows so the page cut afterwards is exact.
func sectionReadEcho(echo QueryEcho) QueryEcho {
	echo.Limit = echo.Offset + echo.Limit
	return echo
}
