// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"context"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// catalogLookupCapability is the repository catalog lookup behind the
// repository-scoped reindex and the repository retirement routes.
const catalogLookupCapability = "operator.repository_catalog.lookup"

// catalogHitScope is a git default-branch repository scope, the one shape both
// routes accept for a resolved selector.
const catalogHitScope = scope.GitRepositoryScopePrefix + "github.com/eshu/r"

// catalogMatchFragment identifies ContentReader.MatchRepositories, the one
// statement catalogHitRows answers. Every other statement, including each one
// the recording *sql.DB sends, answers empty.
const catalogMatchFragment = "payload->>'local_path' = $1"

// catalogHitRows answers the catalog match with one git default-branch
// repository row, so the route walks past the lookup to its writes.
func catalogHitRows(sql string) db.Rows {
	if strings.Contains(sql, "FROM ingestion_scopes") && strings.Contains(sql, catalogMatchFragment) {
		return audit.StaticRows([]any{canonicalProbeRepo, "r", "", "", "", "", false, catalogHitScope})
	}
	return nil
}

// probeIdempotencyKey is the Idempotency-Key a keyed probe sends.
var probeIdempotencyKey = map[string]string{"Idempotency-Key": "probe-key"}

// adminCatalogHandlerProbes drives both routes that serve
// operator.repository_catalog.lookup. The reindex route runs with scope
// repository (catalog miss and hit) and scope workspace, each keyless and with
// an Idempotency-Key, since the keyed branch reads the replay ledger. The
// retirement route runs with a catalog miss and a hit. recordingDB answers
// every write empty, so the reads behind a successful write (the retirement
// fence and purge, the post-upsert steps) are not reached (the README's "Not
// covered"). A retirement hit reads one statement past its write: the mark's
// insert writes nothing on a conflict, so an empty answer sends it to the
// open-row read of repository_retirements, which answers empty too and ends
// the request.
func adminCatalogHandlerProbes() []handlerProbe {
	const (
		reindex      = "/api/v0/admin/reindex"
		retire       = "/api/v0/admin/repository-retirements"
		repositoryRq = `{"scope":"repository","repositories":["` + canonicalProbeRepo + `"]}`
		workspaceRq  = `{"scope":"workspace"}`
		retireRq     = `{"repositories":["` + canonicalProbeRepo + `"],"reason":"probe","idempotency_key":"probe-key"}`
	)
	reindexProbe := func(variant, body string, hit, keyed bool) handlerProbe {
		return handlerProbe{catalogLookupCapability, variant, func(ctx context.Context, sql *audit.Recorder, graph *audit.GraphRecorder) mounter {
			if hit {
				sql.Rows = catalogHitRows
			}
			if keyed {
				ctx = withProbeHeaders(ctx, probeIdempotencyKey)
			}
			return serve(ctx, wiredAdminReindexHandler(sql, graph), reindex, body)
		}}
	}
	retireProbe := func(variant string, hit bool) handlerProbe {
		return handlerProbe{catalogLookupCapability, variant, func(ctx context.Context, sql *audit.Recorder, _ *audit.GraphRecorder) mounter {
			if hit {
				sql.Rows = catalogHitRows
			}
			return serve(ctx, wiredAdminRetirementHandler(sql), retire, retireRq)
		}}
	}
	return []handlerProbe{
		reindexProbe("reindex, repository scope, catalog miss", repositoryRq, false, false),
		reindexProbe("reindex, repository scope, catalog miss, keyed", repositoryRq, false, true),
		reindexProbe("reindex, repository scope, catalog hit", repositoryRq, true, false),
		reindexProbe("reindex, repository scope, catalog hit, keyed", repositoryRq, true, true),
		reindexProbe("reindex, workspace scope", workspaceRq, false, false),
		reindexProbe("reindex, workspace scope, keyed", workspaceRq, false, true),
		retireProbe("retirement, catalog miss", false),
		retireProbe("retirement, catalog hit", true),
	}
}
