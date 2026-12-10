// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

import (
	"context"
	"errors"
	"fmt"
	"net"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	supplychain "github.com/eshu-hq/eshu/go/internal/query/supply/chain"
	"github.com/jackc/pgx/v5/pgconn"
)

func (h *Handler) fetchCVECorrelationCloudFindings(
	ctx context.Context,
	access querycontract.RepositoryAccessFilter,
	cveID string,
) ([]CloudSecurityFindingItem, error) {
	cypher, params := buildCVECorrelationCloudFindingsQuery(access, cveID)
	rows, err := h.Neo4j.Run(ctx, cypher, params)
	if err != nil {
		return nil, err
	}
	if uids := collectFindingUIDs(rows); len(uids) > 0 {
		edgeRows, err := h.Neo4j.Run(ctx, cloudSecurityFindingAffectedResourcesCypher, map[string]any{
			"finding_uids": uids,
		})
		if err != nil {
			return nil, err
		}
		attachHydratedAffectedResources(rows, edgeRows)
	}
	items := make([]CloudSecurityFindingItem, 0, len(rows))
	for _, row := range rows {
		items = append(items, decodeCloudSecurityFindingRow(row))
	}
	return items, nil
}

func (h *Handler) fetchCVECorrelationToxicHosts(
	ctx context.Context,
	access querycontract.RepositoryAccessFilter,
	affectedResourceUIDs []string,
) ([]CVEBlastRadiusHost, error) {
	cypher, params := buildCVECorrelationToxicHostsQuery(access, affectedResourceUIDs)
	rows, err := h.Neo4j.Run(ctx, cypher, params)
	if err != nil {
		return nil, err
	}
	hosts := make([]CVEBlastRadiusHost, 0, len(rows))
	for _, row := range rows {
		hosts = append(hosts, decodeToxicHostRow(row))
	}
	return hosts, nil
}

// fetchContainersAndSBOMs never fails the correlation: a failed container
// or SBOM leg degrades to an explicit missing bridge and the surviving
// leg's results are kept (#12439). Other legs keep their existing error
// behavior in their own callers.
func (h *Handler) fetchContainersAndSBOMs(
	ctx context.Context,
	access querycontract.RepositoryAccessFilter,
	digests []string,
	repoIDs []string,
) ([]CVEContainerImageItem, []CVESBOMAttachmentItem, []MissingBridge) {
	var grantIDs []string
	if access.Scoped() {
		grantIDs = access.RepositorySearchIDs()
	}

	images, bridges, err := h.fetchContainerImages(ctx, access, digests, repoIDs, grantIDs)
	if err != nil {
		bridges = append(bridges, h.legFailureBridge(ctx, "container image identity", err))
	}
	sboms, sbomBridges, err := h.fetchSBOMAttachments(ctx, digests, repoIDs, grantIDs)
	bridges = append(bridges, sbomBridges...)
	if err != nil {
		bridges = append(bridges, h.legFailureBridge(ctx, "SBOM attachment", err))
	}
	return images, sboms, bridges
}

func (h *Handler) legFailureBridge(ctx context.Context, leg string, err error) MissingBridge {
	code := "store_error"
	detail := leg + " store read failed; containers and SBOM results may be incomplete"
	if isStoreTimeout(ctx, err) {
		code = "store_timeout"
		detail = leg + " store read timed out; containers and SBOM results may be incomplete"
	}
	if h != nil && h.Logger != nil {
		h.Logger.WarnContext(ctx, "CVE correlation containers/SBOM leg degraded",
			"leg", leg, "bridge_code", code, "error", err)
	}
	return MissingBridge{Stage: "containers_and_sboms", Code: code, Detail: detail}
}

func isStoreTimeout(ctx context.Context, err error) bool {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return true
	}
	// A server-side Postgres statement_timeout surfaces as SQLSTATE 57014
	// through pgconn and wraps neither a context deadline nor a net
	// timeout; mirror isStatementTimeout in content_reader_search_snippets.
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "57014" {
		return true
	}
	var netErr net.Error
	return errors.As(err, &netErr) && netErr.Timeout()
}

// boundedBatchLimit scales the former per-anchor limit to one batched
// read, capped so a full anchor set stays inside store limits.
func boundedBatchLimit(perAnchor, anchors, maxLimit int) int {
	limit := perAnchor * anchors
	if limit > maxLimit {
		return maxLimit
	}
	if limit < 1 {
		return 1
	}
	return limit
}

func (h *Handler) fetchContainerImages(
	ctx context.Context,
	access querycontract.RepositoryAccessFilter,
	digests, repoIDs, grantIDs []string,
) ([]CVEContainerImageItem, []MissingBridge, error) {
	var (
		images   []CVEContainerImageItem
		bridges  []MissingBridge
		seenImg  = map[string]struct{}{}
		firstErr error
	)
	appendRows := func(rows []supplychain.ContainerImageIdentityRow) {
		for _, r := range rows {
			key := r.IdentityID + "|" + r.Digest
			if _, dup := seenImg[key]; dup {
				continue
			}
			seenImg[key] = struct{}{}
			images = append(images, toContainerImageItem(r))
		}
	}
	if h.ContainerImageIdentities != nil {
		if len(digests) > 0 {
			rows, err := h.ContainerImageIdentities.ListContainerImageIdentities(ctx, supplychain.ContainerImageIdentityFilter{
				Digests:                    digests,
				Limit:                      boundedBatchLimit(10, len(digests), 100),
				AllowedSourceRepositoryIDs: grantIDs,
			})
			if err != nil {
				firstErr = err
			} else {
				appendRows(rows)
			}
		}
		if len(repoIDs) > 0 {
			rows, err := h.ContainerImageIdentities.ListContainerImageIdentities(ctx, supplychain.ContainerImageIdentityFilter{
				SourceRepositoryIDs:        repoIDs,
				Limit:                      boundedBatchLimit(5, len(repoIDs), 50),
				AllowedSourceRepositoryIDs: grantIDs,
			})
			if err != nil && firstErr == nil {
				firstErr = err
			} else if err == nil {
				appendRows(rows)
			}
		}
	} else {
		bridges = append(bridges, MissingBridge{
			Stage:  "containers_and_sboms",
			Code:   "store_unavailable",
			Detail: "container image identity store is not configured",
		})
	}

	if h.Neo4j != nil && len(digests) > 0 && !access.Scoped() {
		rows, err := h.Neo4j.Run(ctx, cveCorrelationContainerImageCypher, map[string]any{
			"digests": digests,
			"limit":   20,
		})
		if err != nil {
			if firstErr == nil {
				// Wrap so the degrade log names the graph backend instead
				// of attributing this failure to the Postgres store read.
				firstErr = fmt.Errorf("container image graph read: %w", err)
			}
			return images, bridges, firstErr
		}
		for _, row := range rows {
			d := stringValue(row["digest"])
			if d == "" {
				continue
			}
			dup := false
			for _, existing := range images {
				if existing.Digest == d {
					dup = true
					break
				}
			}
			if !dup {
				images = append(images, CVEContainerImageItem{
					Digest:       d,
					ImageRef:     stringValue(row["image_ref"]),
					RepositoryID: stringValue(row["repository_id"]),
				})
			}
		}
	}
	return images, bridges, firstErr
}

func (h *Handler) fetchSBOMAttachments(
	ctx context.Context,
	digests, repoIDs, grantIDs []string,
) ([]CVESBOMAttachmentItem, []MissingBridge, error) {
	if h.SBOMAttachments == nil {
		return nil, []MissingBridge{{
			Stage:  "containers_and_sboms",
			Code:   "store_unavailable",
			Detail: "SBOM attachment store is not configured",
		}}, nil
	}
	var (
		sboms    []CVESBOMAttachmentItem
		seenSBOM = map[string]struct{}{}
		firstErr error
	)
	appendPage := func(page supplychain.SBOMAttestationAttachmentPage) {
		for _, a := range page.Attachments {
			if _, dup := seenSBOM[a.AttachmentID]; dup {
				continue
			}
			seenSBOM[a.AttachmentID] = struct{}{}
			sboms = append(sboms, toSBOMAttachmentItem(a))
		}
	}
	// Correlation never reads Page.MissingEvidence, so SkipMissingEvidence
	// keeps the missing-evidence probe off every batched read (#12439).
	if len(digests) > 0 {
		page, err := h.SBOMAttachments.ListSBOMAttestationAttachments(ctx, supplychain.SBOMAttestationAttachmentFilter{
			SubjectDigests:             digests,
			Limit:                      boundedBatchLimit(10, len(digests), 100),
			AllowedSourceRepositoryIDs: grantIDs,
			SkipMissingEvidence:        true,
		})
		if err != nil {
			firstErr = err
		} else {
			appendPage(page)
		}
	}
	if len(repoIDs) > 0 {
		page, err := h.SBOMAttachments.ListSBOMAttestationAttachments(ctx, supplychain.SBOMAttestationAttachmentFilter{
			RepositoryIDs:              repoIDs,
			Limit:                      boundedBatchLimit(5, len(repoIDs), 50),
			AllowedSourceRepositoryIDs: grantIDs,
			SkipMissingEvidence:        true,
		})
		if err != nil && firstErr == nil {
			firstErr = err
		} else if err == nil {
			appendPage(page)
		}
	}
	return sboms, nil, firstErr
}
