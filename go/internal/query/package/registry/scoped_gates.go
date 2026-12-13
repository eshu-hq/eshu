// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package registry

import (
	"net/http"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

// packageRegistryPackagesGateResult carries the outcome of
// packageRegistryPackagesGate back to listPackages.
type packageRegistryPackagesGateResult struct {
	// packageID is the caller-supplied package_id. It is set ONLY for the
	// package_id-anchored branch; the name+ecosystem branch never collapses
	// to a single id (see nameAnchorRedactByID) because normalized_name is
	// not a unique package identity within an ecosystem.
	packageID string
	// redactSourcePath reports whether source_path must be blanked on served
	// rows for the package_id-anchored and ecosystem-browse branches (see
	// packageRegistryAnchorGate.redactSourcePath). The name+ecosystem branch
	// uses nameAnchorRedactByID for its well-formed candidate rows instead,
	// since they can carry a per-row mix of public and
	// correlation-granted-private redaction; it still sets redactSourcePath
	// true as a fail-closed default for any row that fails identity
	// extraction entirely (no package_id to look up in the map).
	redactSourcePath bool
	// useScopedEcosystemCypher reports whether listPackages must use
	// packageRegistryPackagesScopedEcosystemCypher instead of
	// packageRegistryPackagesCypher (the ecosystem-only browse branch for a
	// scoped caller).
	useScopedEcosystemCypher bool
	// nameAnchorRedactByID is non-nil only for the name+ecosystem branch. It
	// maps every package_id the caller is allowed to see (public, or
	// correlation-granted private) to whether that row's source_path must be
	// redacted. nameAnchorAllowedIDs carries the same granted package IDs in
	// deterministic order so listPackages pushes `p.uid IN $allowed_package_ids`
	// directly into Cypher BEFORE ORDER BY / LIMIT, ensuring ungranted rows
	// never advance the cursor or trigger truncation.
	nameAnchorRedactByID map[string]bool
	nameAnchorAllowedIDs []string
	// nameAnchorCandidatesTruncated reports whether more than
	// packageRegistryNameAnchorCandidateLimit packages matched the
	// name+ecosystem anchor (packageRegistryNameAnchorCandidates detected the
	// limit+1 row). listPackages MUST fold this into the response's
	// truncated flag so a caller cannot mistake a capped candidate set for a
	// complete one -- the same silent-drop shape this fix closes, just past a
	// higher and rarer threshold instead of always.
	nameAnchorCandidatesTruncated bool
}

// packageRegistryPackagesGate performs the empty-grant short-circuit, the
// backend-availability check, and the scoped anchor/ecosystem-browse gating
// for listPackages, writing the response itself whenever the handler must
// not proceed to its normal graph read. handled reports that outcome: when
// true, listPackages must return immediately.
func packageRegistryPackagesGate(
	w http.ResponseWriter,
	r *http.Request,
	h *Handler,
	span trace.Span,
	packageID, ecosystem, name string,
	limit int,
) (result packageRegistryPackagesGateResult, handled bool) {
	result.packageID = packageID
	access := querycontract.RepositoryAccessFilterFromContext(r.Context())
	if access.Empty() {
		writeEmptyPackageRegistryPackagesPage(w, r, h, limit)
		return result, true
	}
	if h.Neo4j == nil {
		querycontract.WriteContractError(
			w,
			r,
			http.StatusServiceUnavailable,
			"package registry queries require the authoritative graph",
			querycontract.ErrorCodeBackendUnavailable,
			packageRegistryPackagesCapability,
			h.profile(),
			querycontract.RequiredProfile(packageRegistryPackagesCapability),
		)
		return result, true
	}
	if !access.Scoped() {
		return result, false
	}
	switch {
	case packageID != "":
		gate, err := resolvePackageRegistryAnchorGate(r.Context(), span, h.Neo4j, h.Correlations, packageID, access)
		if err != nil {
			writeRegistryReadFailure(w, r, err, packageRegistryPackagesCapability, packageRegistryPackagesAccessCheckFailedMessage)
			return result, true
		}
		if !gate.proceed {
			writeEmptyPackageRegistryPackagesPage(w, r, h, limit)
			return result, true
		}
		result.redactSourcePath = gate.redactSourcePath
	case name != "":
		// normalized_name is not a unique package identity within an
		// ecosystem (distinct registries or namespaces can share it), so
		// EVERY matching candidate must be resolved and gated individually
		// -- collapsing to a single resolved id here would silently drop
		// other legitimate public or grant-accessible packages sharing the
		// name (see packageRegistryNameAnchorCandidates's doc comment).
		candidates, candidatesTruncated, err := packageRegistryNameAnchorCandidates(r.Context(), h.Neo4j, ecosystem, name)
		if err != nil {
			writeRegistryReadFailure(w, r, err, packageRegistryPackagesCapability, packageRegistryPackagesNameLookupFailedMessage)
			return result, true
		}
		if candidatesTruncated {
			// Operator-facing signal: more than packageRegistryNameAnchorCandidateLimit
			// packages share this {ecosystem, normalized_name} anchor. Not
			// expected in practice; if it fires, the cap may need raising.
			span.SetAttributes(attribute.Bool("pkgreg.name_anchor_candidates_truncated", true))
		}
		if len(candidates) == 0 {
			// Name did not resolve. Issue the same correlation probe a
			// resolving-but-gated package would (against the sentinel anchor),
			// discard its result, and write the empty page -- so a nonexistent
			// name is indistinguishable from an existing-but-ungranted one by
			// store round-trip count and latency (no existence oracle). A
			// probe failure answers the same fixed access-check body the
			// batch probe below answers, for the same reason.
			if _, probeErr := packageRegistryGateForVisibility(r.Context(), span, h.Correlations, packageRegistryNonexistentAnchorSentinel, "", access); probeErr != nil {
				writeRegistryReadFailure(w, r, probeErr, packageRegistryPackagesCapability, packageRegistryPackagesAccessCheckFailedMessage)
				return result, true
			}
			writeEmptyPackageRegistryPackagesPage(w, r, h, limit)
			return result, true
		}
		candidateGates, err := packageRegistryGateForVisibilityBatch(r.Context(), span, h.Correlations, candidates, access)
		if err != nil {
			writeRegistryReadFailure(w, r, err, packageRegistryPackagesCapability, packageRegistryPackagesAccessCheckFailedMessage)
			return result, true
		}
		redactByID := make(map[string]bool, len(candidates))
		allowedIDs := make([]string, 0, len(candidates))
		for _, candidate := range candidates {
			if gate := candidateGates[candidate.PackageID]; gate.proceed {
				redactByID[candidate.PackageID] = gate.redactSourcePath
				allowedIDs = append(allowedIDs, candidate.PackageID)
			}
		}
		if len(redactByID) == 0 {
			// Every candidate was denied. Write the same empty page a
			// nonexistent name produces -- do NOT set
			// nameAnchorCandidatesTruncated here even if candidatesTruncated
			// is true: a fully-denied caller must not learn "many packages
			// share this name" from a response shape it cannot otherwise
			// distinguish from "the name does not exist" (no existence
			// oracle). The truncation signal is only meaningful once at
			// least one row is actually being returned to the caller.
			writeEmptyPackageRegistryPackagesPage(w, r, h, limit)
			return result, true
		}
		result.nameAnchorRedactByID = redactByID
		result.nameAnchorAllowedIDs = allowedIDs
		result.nameAnchorCandidatesTruncated = candidatesTruncated
		// Fail-closed default for a row that fails identity extraction
		// (packageRegistryPackageResultFromRow returns an issue instead of a
		// PackageResult, so it has no package_id to look up in
		// nameAnchorRedactByID and its grant status cannot be determined).
		// listPackages uses this bool, not the per-id map, for the
		// identity-issue path.
		result.redactSourcePath = true
	default:
		// Ecosystem-only browse: no per-package anchor exists, so scoped
		// callers get the visibility='public'-filtered query shape instead
		// of a per-row gate. Correlation-augmented private-package inclusion
		// in scoped browse is deferred (see the F-6/W5b decision doc); every
		// row this branch returns is public.
		result.useScopedEcosystemCypher = true
		result.redactSourcePath = true
	}
	return result, false
}

// packageRegistryVersionsGate performs the empty-grant short-circuit, the
// backend-availability check, and the scoped anchor gating for listVersions.
// It returns true when it has already written the response and listVersions
// must return immediately.
func packageRegistryVersionsGate(
	w http.ResponseWriter,
	r *http.Request,
	h *Handler,
	span trace.Span,
	packageID string,
	limit int,
) bool {
	access := querycontract.RepositoryAccessFilterFromContext(r.Context())
	if access.Empty() {
		writeEmptyPackageRegistryVersionsPage(w, r, h, limit)
		return true
	}
	if h.Neo4j == nil {
		querycontract.WriteContractError(
			w,
			r,
			http.StatusServiceUnavailable,
			"package registry version queries require the authoritative graph",
			querycontract.ErrorCodeBackendUnavailable,
			packageRegistryVersionsCapability,
			h.profile(),
			querycontract.RequiredProfile(packageRegistryVersionsCapability),
		)
		return true
	}
	if !access.Scoped() {
		return false
	}
	gate, err := resolvePackageRegistryAnchorGate(r.Context(), span, h.Neo4j, h.Correlations, packageID, access)
	if err != nil {
		writeRegistryReadFailure(w, r, err, packageRegistryVersionsCapability, packageRegistryVersionsAccessCheckFailedMessage)
		return true
	}
	if !gate.proceed {
		writeEmptyPackageRegistryVersionsPage(w, r, h, limit)
		return true
	}
	return false
}

// packageRegistryDependenciesGate performs the empty-grant short-circuit,
// the backend-availability check, and the scoped anchor gating for
// listDependencies -- resolving the version_id anchor to its owning
// package_id first when the caller supplied version_id but not package_id.
// It returns true when it has already written the response and
// listDependencies must return immediately.
func packageRegistryDependenciesGate(
	w http.ResponseWriter,
	r *http.Request,
	h *Handler,
	span trace.Span,
	packageID, versionID string,
	limit int,
) bool {
	access := querycontract.RepositoryAccessFilterFromContext(r.Context())
	if access.Empty() {
		writeEmptyPackageRegistryDependenciesPage(w, r, h, limit)
		return true
	}
	if h.Neo4j == nil {
		querycontract.WriteContractError(
			w,
			r,
			http.StatusServiceUnavailable,
			"package registry dependency queries require the authoritative graph",
			querycontract.ErrorCodeBackendUnavailable,
			packageRegistryDependenciesCapability,
			h.profile(),
			querycontract.RequiredProfile(packageRegistryDependenciesCapability),
		)
		return true
	}
	if !access.Scoped() {
		return false
	}
	anchorPackageID := packageID
	if anchorPackageID == "" {
		resolvedID, err := packageRegistryVersionAnchorPackageID(r.Context(), h.Neo4j, versionID)
		if err != nil {
			writeRegistryReadFailure(w, r, err, packageRegistryDependenciesCapability, packageRegistryDependenciesVersionLookupFailedMessage)
			return true
		}
		if resolvedID == "" {
			// version_id did not resolve. Run the same visibility-lookup +
			// correlation-probe gate a resolving-but-gated package would
			// (against the sentinel anchor), discard its result, and write the
			// empty page -- so a nonexistent version_id is indistinguishable
			// from an existing-but-ungranted one by store round-trip count and
			// latency (no existence oracle). This keeps the total round-trips
			// (version anchor + visibility + probe) equal to the resolving
			// path. A probe failure answers the same fixed access-check body
			// the resolving path's gate answers, for the same reason.
			if _, probeErr := resolvePackageRegistryAnchorGate(r.Context(), span, h.Neo4j, h.Correlations, packageRegistryNonexistentAnchorSentinel, access); probeErr != nil {
				writeRegistryReadFailure(w, r, probeErr, packageRegistryDependenciesCapability, packageRegistryDependenciesAccessCheckFailedMessage)
				return true
			}
			writeEmptyPackageRegistryDependenciesPage(w, r, h, limit)
			return true
		}
		anchorPackageID = resolvedID
	}
	gate, err := resolvePackageRegistryAnchorGate(r.Context(), span, h.Neo4j, h.Correlations, anchorPackageID, access)
	if err != nil {
		writeRegistryReadFailure(w, r, err, packageRegistryDependenciesCapability, packageRegistryDependenciesAccessCheckFailedMessage)
		return true
	}
	if !gate.proceed {
		writeEmptyPackageRegistryDependenciesPage(w, r, h, limit)
		return true
	}
	return false
}
