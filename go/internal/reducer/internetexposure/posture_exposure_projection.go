// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package internetexposure

import (
	"context"
	"fmt"
	"log/slog"
	"strings"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/reducer/cloudjoin"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/cloudposture"
	log "github.com/eshu-hq/eshu/go/pkg/log"
)

const defaultPostureExposureLookupBatchSize = 500

// Cypher reads of canonical exposure. exposure_tier and open_internet_ports are
// the canonical properties the EC2 direct and Phase 2 indirect writers
// synthesize on every upsert and retract (highest component rank), so the
// projection never re-derives tiers itself.
const (
	lookupExposureByResourceIDsCypher = `UNWIND $resource_ids AS target_rid
MATCH (r:CloudResource {resource_id: target_rid})
WHERE r.account_id = $account_id
RETURN r.uid AS uid,
       coalesce(r.arn, '') AS arn,
       coalesce(r.resource_id, '') AS resource_id,
       coalesce(r.region, '') AS region,
       coalesce(r.exposure_tier, '') AS exposure_tier,
       coalesce(r.open_internet_ports, []) AS open_internet_ports`

	lookupExposureByARNsCypher = `UNWIND $arns AS target_arn
MATCH (r:CloudResource {arn: target_arn})
WHERE r.account_id = $account_id
RETURN r.uid AS uid,
       coalesce(r.arn, '') AS arn,
       coalesce(r.resource_id, '') AS resource_id,
       coalesce(r.region, '') AS region,
       coalesce(r.exposure_tier, '') AS exposure_tier,
       coalesce(r.open_internet_ports, []) AS open_internet_ports`
)

// GraphQueryRunner executes read-only graph queries for
// [GraphPostureExposureProjector]. Declared locally so this package never
// imports storage/cypher directly.
type GraphQueryRunner interface {
	Run(ctx context.Context, cypher string, params map[string]any) ([]map[string]any, error)
}

// PostureExposureStore is the Postgres capability the projection needs:
// cloudposture.PostureStore satisfies it.
type PostureExposureStore interface {
	ReconcileExposure(ctx context.Context, accountID, region string, resolve cloudposture.ExposureResolver) (cloudposture.ExposureReconcileResult, error)
}

// PostureExposureProjector projects canonical graph exposure into the
// cloud_vulnerability_posture_current read model for one AWS account and
// region (#12549). Exposure writers call it after their graph commit so a
// posture row that arrived first picks up the new tier; the security finding
// reducer calls it after its posture write so exposure that arrived first
// reaches the new posture rows.
type PostureExposureProjector interface {
	ProjectPostureExposure(ctx context.Context, accountID, region string) (cloudposture.ExposureReconcileResult, error)
}

// GraphPostureExposureProjector reads canonical exposure_tier and
// open_internet_ports from :CloudResource nodes and reconciles them into
// Postgres through [PostureExposureStore]. The graph read runs inside the
// store's per-(account, region) advisory lock, so concurrent projections land
// in read order and never regress a fresher value.
type GraphPostureExposureProjector struct {
	Graph     GraphQueryRunner
	Store     PostureExposureStore
	BatchSize int
}

// ProjectPostureExposure reconciles every posture row in (accountID, region).
// A resource resolves only when exactly one in-region :CloudResource matches
// its resource_id or ARN and that node carries an in-enum tier. Unmatched,
// ambiguous, or out-of-enum resources project as unclassified (""), never as
// PRIVATE.
func (p GraphPostureExposureProjector) ProjectPostureExposure(ctx context.Context, accountID, region string) (cloudposture.ExposureReconcileResult, error) {
	if p.Graph == nil || p.Store == nil {
		return cloudposture.ExposureReconcileResult{}, fmt.Errorf("posture exposure projector requires a graph reader and a posture store")
	}
	res, err := p.Store.ReconcileExposure(ctx, accountID, region, func(ctx context.Context, acct string, keys []cloudposture.ExposureResourceKey) (map[cloudposture.ExposureResourceKey]cloudposture.ResourceExposure, error) {
		return p.resolve(ctx, acct, region, keys)
	})
	if err != nil {
		return cloudposture.ExposureReconcileResult{}, fmt.Errorf("reconcile posture exposure for account %q region %q: %w", accountID, region, err)
	}
	return res, nil
}

type exposureNodeRow struct {
	uid    string
	region string
	tier   string
	ports  []int32
}

func (p GraphPostureExposureProjector) resolve(ctx context.Context, accountID, region string, keys []cloudposture.ExposureResourceKey) (map[cloudposture.ExposureResourceKey]cloudposture.ResourceExposure, error) {
	ids := make([]string, 0, len(keys))
	arns := make([]string, 0, len(keys))
	seenID := make(map[string]struct{}, len(keys))
	seenARN := make(map[string]struct{}, len(keys))
	for _, k := range keys {
		if id := strings.TrimSpace(k.ResourceID); id != "" {
			if _, dup := seenID[id]; !dup {
				seenID[id] = struct{}{}
				ids = append(ids, id)
			}
		}
		if arn := strings.TrimSpace(k.ResourceARN); arn != "" {
			if _, dup := seenARN[arn]; !dup {
				seenARN[arn] = struct{}{}
				arns = append(arns, arn)
			}
		}
	}
	byID, err := p.lookup(ctx, lookupExposureByResourceIDsCypher, "resource_ids", "resource_id", accountID, ids)
	if err != nil {
		return nil, err
	}
	byARN, err := p.lookup(ctx, lookupExposureByARNsCypher, "arns", "arn", accountID, arns)
	if err != nil {
		return nil, err
	}

	out := make(map[cloudposture.ExposureResourceKey]cloudposture.ResourceExposure, len(keys))
	for _, k := range keys {
		matches := make(map[string]exposureNodeRow)
		for _, n := range byID[strings.TrimSpace(k.ResourceID)] {
			// resource_id is not globally unique: only an in-region node counts.
			if n.region == "" || n.region == region {
				matches[n.uid] = n
			}
		}
		if arn := strings.TrimSpace(k.ResourceARN); arn != "" {
			for _, n := range byARN[arn] {
				matches[n.uid] = n
			}
		}
		if len(matches) != 1 {
			continue // unresolved or ambiguous: fail closed.
		}
		for _, n := range matches {
			if ExposureTierRank(ExposureTier(n.tier)) == 0 {
				continue // no exposure derived, or an out-of-enum value.
			}
			out[k] = cloudposture.ResourceExposure{ExposureTier: n.tier, OpenInternetPorts: n.ports}
		}
	}
	return out, nil
}

func (p GraphPostureExposureProjector) lookup(ctx context.Context, cypher, param, field, accountID string, values []string) (map[string][]exposureNodeRow, error) {
	out := make(map[string][]exposureNodeRow)
	batch := p.BatchSize
	if batch <= 0 {
		batch = defaultPostureExposureLookupBatchSize
	}
	for start := 0; start < len(values); start += batch {
		end := min(start+batch, len(values))
		rows, err := p.Graph.Run(ctx, cypher, map[string]any{
			param:        values[start:end],
			"account_id": accountID,
		})
		if err != nil {
			return nil, fmt.Errorf("read canonical exposure by %s: %w", field, err)
		}
		seen := make(map[string]struct{}, len(rows))
		for _, row := range rows {
			uid := strings.TrimSpace(stringField(row, "uid"))
			key := strings.TrimSpace(stringField(row, field))
			if uid == "" || key == "" {
				continue
			}
			if _, dup := seen[key+"|"+uid]; dup {
				continue
			}
			seen[key+"|"+uid] = struct{}{}
			out[key] = append(out[key], exposureNodeRow{
				uid:    uid,
				region: strings.TrimSpace(stringField(row, "region")),
				tier:   strings.TrimSpace(stringField(row, "exposure_tier")),
				ports:  graphPortsToInt32(row["open_internet_ports"]),
			})
		}
	}
	return out, nil
}

func stringField(row map[string]any, key string) string {
	s, _ := row[key].(string)
	return s
}

func graphPortsToInt32(raw any) []int32 {
	items, _ := raw.([]any)
	ports := make([]int, 0, len(items))
	for _, item := range items {
		switch v := item.(type) {
		case int64:
			ports = append(ports, int(v))
		case int:
			ports = append(ports, v)
		case int32:
			ports = append(ports, int(v))
		case float64:
			if v == float64(int(v)) {
				ports = append(ports, int(v))
			}
		}
	}
	normalized := NormalizeOpenInternetPorts(ports)
	out := make([]int32, len(normalized))
	for i, port := range normalized {
		out[i] = int32(port) // #nosec G115 -- NormalizeOpenInternetPorts bounds ports to [1, 65535].
	}
	return out
}

// projectPostureExposureForScope runs projector for the (account, region) of
// an AWS collector scope after a graph exposure commit. A nil projector or a
// scope that is not a canonical AWS scope is a no-op. A projection failure is
// returned wrapped so the reducer work item retries; the reconcile is
// idempotent.
func projectPostureExposureForScope(ctx context.Context, projector PostureExposureProjector, trigger, scopeID string) error {
	if projector == nil {
		return nil
	}
	accountID, region, _, ok := cloudjoin.ParseAWSScopeID(scopeID)
	if !ok {
		return nil
	}
	res, err := projector.ProjectPostureExposure(ctx, accountID, region)
	if err != nil {
		return fmt.Errorf("project %s exposure into cloud vulnerability posture: %w", trigger, err)
	}
	trace.SpanFromContext(ctx).SetAttributes(
		attribute.Int("posture_exposure.candidates", res.Candidates),
		attribute.Int("posture_exposure.classified", res.Classified),
		attribute.Int64("posture_exposure.updated", res.Updated),
	)
	slog.InfoContext(
		ctx, "cloud posture exposure projected",
		log.ScopeID(scopeID),
		slog.String("trigger", trigger),
		slog.String("account_id", accountID),
		slog.String("region", region),
		slog.Int("candidates", res.Candidates),
		slog.Int("classified", res.Classified),
		slog.Int64("updated", res.Updated),
	)
	return nil
}

// postureProjectingIndirectExposureWriter decorates an IndirectExposureWriter
// so [CommitIndirectExposure] projects canonical exposure into Postgres after
// the Phase 2 graph commit.
type postureProjectingIndirectExposureWriter struct {
	IndirectExposureWriter
	projector PostureExposureProjector
}

func (w postureProjectingIndirectExposureWriter) postureExposureProjector() PostureExposureProjector {
	return w.projector
}

type postureExposureProjecting interface {
	postureExposureProjector() PostureExposureProjector
}

// WithPostureExposureProjection returns writer decorated so
// [CommitIndirectExposure] reconciles the scope's posture exposure after every
// successful Phase 2 commit. A nil projector or nil writer returns writer
// unchanged.
func WithPostureExposureProjection(writer IndirectExposureWriter, projector PostureExposureProjector) IndirectExposureWriter {
	if writer == nil || projector == nil {
		return writer
	}
	return postureProjectingIndirectExposureWriter{IndirectExposureWriter: writer, projector: projector}
}
