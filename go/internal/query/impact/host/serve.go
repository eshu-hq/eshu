// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package host

import (
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/impact/ownership"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/tracing"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"go.opentelemetry.io/otel/attribute"
)

var queryHandlerTracer = tracing.HandlerTracer()

func validateRequest(req *Request) (QueryEcho, error) {
	req.InstanceID = strings.TrimSpace(req.InstanceID)
	req.ARN = strings.TrimSpace(req.ARN)
	req.Hostname = strings.TrimSpace(req.Hostname)
	req.UID = strings.TrimSpace(req.UID)

	for _, f := range []struct {
		name  string
		value string
	}{
		{"instance_id", req.InstanceID},
		{"arn", req.ARN},
		{"hostname", req.Hostname},
		{"uid", req.UID},
	} {
		if len(f.value) > maxSelectorLen {
			return QueryEcho{}, fmt.Errorf("%s must not exceed %d characters", f.name, maxSelectorLen)
		}
		for i := 0; i < len(f.value); i++ {
			if f.value[i] < 0x20 || f.value[i] == 0x7f {
				return QueryEcho{}, fmt.Errorf("%s contains invalid control characters", f.name)
			}
		}
	}

	if req.UID == "" && req.ARN == "" && req.InstanceID == "" && req.Hostname == "" {
		return QueryEcho{}, fmt.Errorf("one of instance_id, arn, hostname, or uid is required")
	}

	limit := DefaultLimit
	if req.Limit != nil {
		if *req.Limit < 1 || *req.Limit > MaxLimit {
			return QueryEcho{}, fmt.Errorf("limit must be between 1 and %d", MaxLimit)
		}
		limit = *req.Limit
	}
	offset := 0
	if req.Offset != nil {
		if *req.Offset < 0 || *req.Offset > MaxOffset {
			return QueryEcho{}, fmt.Errorf("offset must be between 0 and %d", MaxOffset)
		}
		offset = *req.Offset
	}

	return QueryEcho{
		InstanceID: req.InstanceID,
		ARN:        req.ARN,
		Hostname:   req.Hostname,
		UID:        req.UID,
		Limit:      limit,
		Offset:     offset,
	}, nil
}

// Serve handles POST /api/v0/impact/host-blast-radius.
func Serve(w http.ResponseWriter, r *http.Request, deps Dependencies) {
	start := time.Now()
	r, span := tracing.StartHandlerSpanWith(
		queryHandlerTracer,
		r,
		telemetry.SpanQueryHostBlastRadius,
		Route,
		Capability,
	)
	defer span.End()

	finishErr := func(outcome string) {
		recordQueryDuration(r.Context(), start, outcome)
		recordQueryError(r.Context(), outcome)
		span.SetAttributes(attribute.String("eshu.outcome", outcome))
	}

	profile := querycontract.NormalizeQueryProfile(string(deps.Profile))
	if querycontract.CapabilityUnsupported(profile, Capability) {
		finishErr("unsupported_capability")
		querycontract.WriteContractError(
			w,
			r,
			http.StatusNotImplemented,
			"host blast radius requires authoritative graph truth",
			querycontract.ErrorCodeUnsupportedCapability,
			Capability,
			profile,
			querycontract.RequiredProfile(Capability),
		)
		return
	}

	var req Request
	if err := querycontract.ReadJSON(r, &req); err != nil {
		finishErr("invalid_request")
		querycontract.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	echo, err := validateRequest(&req)
	if err != nil {
		finishErr("invalid_request")
		querycontract.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}

	access := querycontract.RepositoryAccessFilterFromContext(r.Context())
	if access.Empty() {
		recordQueryDuration(r.Context(), start, "empty_grant")
		span.SetAttributes(attribute.String("eshu.outcome", "empty_grant"))
		resp := emptyNotObservedResponse(echo, true)
		truth := querycontract.BuildTruthEnvelope(
			profile,
			Capability,
			querycontract.TruthBasisNoBackendRead,
			querycontract.ReasonEmptyGrantNoBackendRead,
		)
		querycontract.WriteSuccess(w, r, http.StatusOK, resp, truth)
		return
	}

	if deps.Neo4j == nil {
		finishErr("backend_unavailable")
		querycontract.WriteError(w, http.StatusServiceUnavailable, "graph backend is unavailable")
		return
	}

	checker := ownership.Checker{
		Graph:       deps.Neo4j,
		Instruments: deps.Instruments,
		Logger:      deps.Logger,
		Route:       Route,
	}
	grantIDs := ownership.GrantIDs(access)

	cand, candTruncated, err := resolveHostCandidate(r.Context(), deps, req, access, checker, grantIDs)
	if err != nil {
		finishErr("query_error")
		if tracing.WriteGraphReadError(w, r, err, Capability) {
			return
		}
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, "host blast radius resolution failed")
		return
	}
	if cand == nil {
		recordQueryDuration(r.Context(), start, "not_found")
		span.SetAttributes(attribute.String("eshu.outcome", "not_found"))
		resp := emptyNotObservedResponse(echo, access.Scoped())
		truth := querycontract.BuildTruthEnvelope(
			profile,
			Capability,
			querycontract.TruthBasisAuthoritativeGraph,
			"host not found or outside caller authorization grant",
		)
		truth.Omissions = buildNotObservedOmissions(resp)
		truth.Truncated = candTruncated
		querycontract.WriteSuccess(w, r, http.StatusOK, resp, truth)
		return
	}

	resp, sectionsTruncated, ok := readHostDossierSections(w, r, deps, cand, sectionReadEcho(echo), access, checker, grantIDs, finishErr)
	if !ok {
		return
	}
	resp.Query = echo
	pageDossier(&resp, echo.Offset, echo.Limit, sectionsTruncated)
	span.SetAttributes(attribute.Int("eshu.query.offset", echo.Offset), attribute.Bool("eshu.has_more", resp.Pagination.HasMore))

	truth := querycontract.BuildTruthEnvelope(
		profile,
		Capability,
		querycontract.TruthBasisAuthoritativeGraph,
		"evaluated bounded seven-domain host blast radius dossier from Neo4j",
	)
	truth.Truncated = candTruncated || sectionsTruncated
	resp, truth = enforceResponseBudget(resp, truth)

	recordQueryDuration(r.Context(), start, "ok")
	span.SetAttributes(
		attribute.String("eshu.outcome", "ok"),
		attribute.Bool("eshu.found", true),
		attribute.Bool("eshu.scoped", access.Scoped()),
	)
	querycontract.WriteSuccess(w, r, http.StatusOK, resp, truth)
}

func readHostDossierSections(
	w http.ResponseWriter,
	r *http.Request,
	deps Dependencies,
	cand *hostCandidate,
	echo QueryEcho,
	access querycontract.RepositoryAccessFilter,
	checker ownership.Checker,
	grantIDs []string,
	finishErr func(string),
) (Response, bool, bool) {
	failRead := func(err error, msg string) (Response, bool, bool) {
		finishErr("query_error")
		if tracing.WriteGraphReadError(w, r, err, Capability) {
			return Response{}, false, false
		}
		tracing.WriteServerFailure(w, r, err, http.StatusInternalServerError, msg)
		return Response{}, false, false
	}

	ingressSec, epUIDs, tIngress, err := readIngressEdgeSection(r.Context(), deps, cand, echo.Limit)
	if err != nil {
		return failRead(err, "host blast radius ingress read failed")
	}
	codeSec, repoIDs, tCode, err := readCodeAndIaCSection(r.Context(), deps, cand, echo.Limit, access, checker, grantIDs)
	if err != nil {
		return failRead(err, "host blast radius code and iac read failed")
	}
	postureSec, withheldToxic, withheldImgCVEs, tPosture, err := readHostPostureSection(r.Context(), deps, cand, repoIDs, echo.Limit, access, grantIDs)
	if err != nil {
		return failRead(err, "host blast radius posture read failed")
	}
	iamSec, tIAM, err := readIAMBlastRadiusSection(r.Context(), deps, cand.Identity.UID, echo.Limit)
	if err != nil {
		return failRead(err, "host blast radius iam read failed")
	}
	lateralSec, tLateral, err := readVPCLateralSection(r.Context(), deps, cand.Identity.UID, echo.Limit, access, checker, grantIDs)
	if err != nil {
		return failRead(err, "host blast radius lateral read failed")
	}
	logSec, tLogs, err := readForensicLogSection(r.Context(), deps, cand.Identity.UID, epUIDs, echo.Limit)
	if err != nil {
		return failRead(err, "host blast radius log read failed")
	}
	findingsSec, withheldFindings, tFindings, err := readHostActiveSecurityFindingsSection(r.Context(), deps, cand, iamSec, echo.Limit, access, grantIDs)
	if err != nil {
		return failRead(err, "host blast radius active security findings read failed")
	}

	hostIdentity := cand.Identity
	resp := Response{
		Found:                  true,
		Query:                  echo,
		Host:                   &hostIdentity,
		IngressEdge:            ingressSec,
		HostPostureAndCVEs:     postureSec,
		IAMBlastRadius:         iamSec,
		VPCLateralReachability: lateralSec,
		CodeAndIaCOwnership:    codeSec,
		ForensicLogLocations:   logSec,
		ActiveSecurityFindings: findingsSec,
	}
	if access.Scoped() {
		resp.Scoped = true
		resp.WithheldSections = []string{withheldLateralAndCodePeers, withheldUnownedHostSignals}
		if withheldToxic {
			resp.WithheldSections = append(resp.WithheldSections, withheldToxicCombinations)
		}
		if withheldFindings || withheldImgCVEs {
			resp.WithheldSections = append(resp.WithheldSections, withheldActiveSecurityFindings)
		}
	}
	truncated := tIngress || tCode || tPosture || tIAM || tLateral || tLogs || tFindings
	return resp, truncated, true
}
