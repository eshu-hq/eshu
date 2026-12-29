// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloud

import (
	"context"
	"fmt"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

// GraphInfrastructurePlatformLookup loads already-materialized infrastructure
// platform ownership from the canonical graph.
type GraphInfrastructurePlatformLookup struct {
	Graph reducercontract.GraphQueryRunner
}

// ListProvisionedPlatforms returns PROVISIONS_PLATFORM rows grouped by
// infrastructure repository ID.
func (l GraphInfrastructurePlatformLookup) ListProvisionedPlatforms(
	ctx context.Context,
	repoIDs []string,
) (map[string][]InfrastructurePlatformRow, error) {
	if len(repoIDs) == 0 {
		return nil, nil
	}
	if l.Graph == nil {
		return nil, fmt.Errorf("graph infrastructure platform lookup requires graph query runner")
	}

	result := make(map[string][]InfrastructurePlatformRow, len(repoIDs))
	for _, repoID := range repoIDs {
		repoID = strings.TrimSpace(repoID)
		if repoID == "" {
			continue
		}
		rows, err := l.Graph.Run(ctx, provisionedInfrastructurePlatformsCypher, map[string]any{
			"repo_id": repoID,
		})
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			platformRepoID := payloadcore.AnyToString(row["repo_id"])
			platformID := payloadcore.AnyToString(row["platform_id"])
			platformKind := payloadcore.AnyToString(row["platform_kind"])
			if platformRepoID == "" || platformID == "" || platformKind == "" {
				continue
			}
			result[platformRepoID] = append(result[platformRepoID], InfrastructurePlatformRow{
				RepoID:           platformRepoID,
				PlatformID:       platformID,
				PlatformName:     payloadcore.AnyToString(row["platform_name"]),
				PlatformKind:     platformKind,
				PlatformProvider: payloadcore.AnyToString(row["platform_provider"]),
				PlatformRegion:   payloadcore.AnyToString(row["platform_region"]),
				PlatformLocator:  payloadcore.AnyToString(row["platform_locator"]),
			})
		}
	}
	return result, nil
}

const provisionedInfrastructurePlatformsCypher = `MATCH (repo:Repository {id: $repo_id})-[:PROVISIONS_PLATFORM]->(p:Platform)
RETURN repo.id AS repo_id,
       p.id AS platform_id,
       p.name AS platform_name,
       p.kind AS platform_kind,
       p.provider AS platform_provider,
       p.region AS platform_region,
       p.locator AS platform_locator`
