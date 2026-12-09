// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

import (
	"context"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	supplychain "github.com/eshu-hq/eshu/go/internal/query/supply/chain"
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

func (h *Handler) fetchContainersAndSBOMs(
	ctx context.Context,
	access querycontract.RepositoryAccessFilter,
	digests []string,
	repoIDs []string,
) ([]CVEContainerImageItem, []CVESBOMAttachmentItem, []MissingBridge, error) {
	var grantIDs []string
	if access.Scoped() {
		grantIDs = access.RepositorySearchIDs()
	}

	images, imgBridges, err := h.fetchContainerImages(ctx, access, digests, repoIDs, grantIDs)
	if err != nil {
		return nil, nil, nil, err
	}
	sboms, sbomBridges, err := h.fetchSBOMAttachments(ctx, digests, repoIDs, grantIDs)
	if err != nil {
		return nil, nil, nil, err
	}
	bridges := append(imgBridges, sbomBridges...)
	return images, sboms, bridges, nil
}

func (h *Handler) fetchContainerImages(
	ctx context.Context,
	access querycontract.RepositoryAccessFilter,
	digests, repoIDs, grantIDs []string,
) ([]CVEContainerImageItem, []MissingBridge, error) {
	var (
		images  []CVEContainerImageItem
		bridges []MissingBridge
		seenImg = map[string]struct{}{}
	)
	if h.ContainerImageIdentities != nil {
		for _, digest := range digests {
			rows, err := h.ContainerImageIdentities.ListContainerImageIdentities(ctx, supplychain.ContainerImageIdentityFilter{
				Digest:                     digest,
				Limit:                      10,
				AllowedSourceRepositoryIDs: grantIDs,
			})
			if err != nil {
				return nil, nil, err
			}
			for _, r := range rows {
				key := r.IdentityID + "|" + r.Digest
				if _, dup := seenImg[key]; dup {
					continue
				}
				seenImg[key] = struct{}{}
				images = append(images, toContainerImageItem(r))
			}
		}
		if len(images) == 0 {
			for _, repoID := range repoIDs {
				rows, err := h.ContainerImageIdentities.ListContainerImageIdentities(ctx, supplychain.ContainerImageIdentityFilter{
					SourceRepositoryID:         repoID,
					Limit:                      5,
					AllowedSourceRepositoryIDs: grantIDs,
				})
				if err != nil {
					return nil, nil, err
				}
				for _, r := range rows {
					key := r.IdentityID + "|" + r.Digest
					if _, dup := seenImg[key]; dup {
						continue
					}
					seenImg[key] = struct{}{}
					images = append(images, toContainerImageItem(r))
				}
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
			return nil, nil, err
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
	return images, bridges, nil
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
	)
	for _, digest := range digests {
		page, err := h.SBOMAttachments.ListSBOMAttestationAttachments(ctx, supplychain.SBOMAttestationAttachmentFilter{
			SubjectDigest:              digest,
			Limit:                      10,
			AllowedSourceRepositoryIDs: grantIDs,
		})
		if err != nil {
			return nil, nil, err
		}
		for _, a := range page.Attachments {
			if _, dup := seenSBOM[a.AttachmentID]; dup {
				continue
			}
			seenSBOM[a.AttachmentID] = struct{}{}
			sboms = append(sboms, toSBOMAttachmentItem(a))
		}
	}
	if len(sboms) == 0 {
		for _, repoID := range repoIDs {
			page, err := h.SBOMAttachments.ListSBOMAttestationAttachments(ctx, supplychain.SBOMAttestationAttachmentFilter{
				RepositoryID:               repoID,
				Limit:                      5,
				AllowedSourceRepositoryIDs: grantIDs,
			})
			if err != nil {
				return nil, nil, err
			}
			for _, a := range page.Attachments {
				if _, dup := seenSBOM[a.AttachmentID]; dup {
					continue
				}
				seenSBOM[a.AttachmentID] = struct{}{}
				sboms = append(sboms, toSBOMAttachmentItem(a))
			}
		}
	}
	return sboms, nil, nil
}
