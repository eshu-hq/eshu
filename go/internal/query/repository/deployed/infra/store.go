// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package infra

import (
	"context"
	"slices"
	"sort"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

const (
	// KindCloudResource identifies live cloud resources in deployed-infrastructure responses.
	KindCloudResource = "cloud_resource"
	// KindTerraformStateResource identifies live Terraform state resources.
	KindTerraformStateResource = "terraform_state_resource"
	// KindDNSRecord identifies live DNS records attached via ROUTES_TO/IN_ZONE or owning_repo_id.
	KindDNSRecord = "dns_record"
)

// RepoRef identifies the canonical repository target of the trace.
type RepoRef struct {
	ID   string
	Name string
}

// TraceResult holds a full filtered, deduplicated page of deployed infrastructure
// plus summary counts across the matched result set.
type TraceResult struct {
	Repo           RepoRef
	Items          []map[string]any
	Summary        map[string]any
	NextCursor     string
	Truncated      bool
	PartialReasons []string
}

type itemBuilder struct {
	kind       string
	uid        string
	fields     map[string]any
	hops       map[string]struct{}
	envs       []string
	paths      []map[string]any
	pathKeys   map[string]struct{}
	dnsHandles []map[string]any
	dnsKeys    map[string]struct{}
}

func newItemBuilder(kind, uid string) *itemBuilder {
	return &itemBuilder{
		kind:     kind,
		uid:      uid,
		fields:   map[string]any{"kind": kind, "uid": uid, "id": uid},
		hops:     make(map[string]struct{}),
		pathKeys: make(map[string]struct{}),
		dnsKeys:  make(map[string]struct{}),
	}
}

func (b *itemBuilder) setIfNonEmpty(key, val string) {
	val = strings.TrimSpace(val)
	if val == "" {
		return
	}
	if existing, ok := b.fields[key].(string); !ok || existing == "" {
		b.fields[key] = val
	}
}

func (b *itemBuilder) addEnv(env string) {
	env = strings.TrimSpace(env)
	if env == "" || slices.Contains(b.envs, env) {
		return
	}
	b.envs = append(b.envs, env)
}

func (b *itemBuilder) addHop(hop string) {
	if hop != "" {
		b.hops[hop] = struct{}{}
	}
}

func (b *itemBuilder) addPath(pathKey string, entry map[string]any) {
	if pathKey == "" {
		return
	}
	if _, seen := b.pathKeys[pathKey]; seen {
		return
	}
	b.pathKeys[pathKey] = struct{}{}
	b.paths = append(b.paths, entry)
}

func (b *itemBuilder) addDNSHandle(uid string, handle map[string]any) {
	if uid == "" {
		return
	}
	if _, seen := b.dnsKeys[uid]; seen {
		return
	}
	b.dnsKeys[uid] = struct{}{}
	b.dnsHandles = append(b.dnsHandles, handle)
}

func (b *itemBuilder) build() map[string]any {
	out := querycontract.CopyMap(b.fields)
	if len(b.envs) > 0 {
		envs := append([]string(nil), b.envs...)
		sort.Strings(envs)
		out["environments"] = envs
		if env := strings.TrimSpace(querycontract.StringVal(out, "environment")); env == "" {
			out["environment"] = envs[0]
		}
	}
	hops := make([]string, 0, len(b.hops))
	for h := range b.hops {
		hops = append(hops, h)
	}
	sort.Strings(hops)
	out["provenance_hops"] = hops
	if len(b.paths) > 0 {
		sort.Slice(b.paths, func(i, j int) bool {
			li := querycontract.StringVal(b.paths[i], "hop_type") + ":" + querycontract.StringVal(b.paths[i], "id")
			lj := querycontract.StringVal(b.paths[j], "hop_type") + ":" + querycontract.StringVal(b.paths[j], "id")
			return li < lj
		})
		out["paths"] = b.paths
	}
	if len(b.dnsHandles) > 0 {
		sort.Slice(b.dnsHandles, func(i, j int) bool {
			return querycontract.StringVal(b.dnsHandles[i], "uid") < querycontract.StringVal(b.dnsHandles[j], "uid")
		})
		out["dns_records"] = b.dnsHandles
	}
	return out
}

// collectDeployedInfrastructure executes all bounded graph legs for repoID, merges
// multi-hop provenance into canonical items, filters according to Filter, and
// returns the ordered result set + page slice.
func collectDeployedInfrastructure(
	ctx context.Context,
	graph querycontract.GraphQuery,
	repo RepoRef,
	filter Filter,
	access querycontract.RepositoryAccessFilter,
) (TraceResult, error) {
	params := map[string]any{
		"repo_id":          repo.ID,
		"scoped":           access.Scoped(),
		"granted_repo_ids": access.GrantedRepositoryIDs(),
		"limit":            MaxCandidateRowsPerLeg + 1,
	}

	itemsByKey := make(map[string]*itemBuilder)
	cloudBuilders := make(map[string]*itemBuilder)
	var candidateCapReached bool

	ensureBuilder := func(kind, uid string) *itemBuilder {
		key := kind + ":" + uid
		if b, ok := itemsByKey[key]; ok {
			return b
		}
		b := newItemBuilder(kind, uid)
		itemsByKey[key] = b
		if kind == KindCloudResource {
			cloudBuilders[uid] = b
		}
		return b
	}

	readLeg := func(cypher string) ([]map[string]any, error) {
		rows, err := graph.Run(ctx, cypher, params)
		if err != nil {
			return nil, err
		}
		if len(rows) > MaxCandidateRowsPerLeg {
			candidateCapReached = true
			rows = rows[:MaxCandidateRowsPerLeg]
		}
		return rows, nil
	}

	// Leg 1: IaC config & backend -> TerraformStateResource -> CloudResource.
	iacRows, err := readLeg(RepoIaCDeployedInfraCypher)
	if err != nil {
		return TraceResult{}, err
	}
	for _, row := range iacRows {
		if !rowAllowedForAccess(access, row, "cloud_owner_repo", "owning_repo_id") {
			continue
		}
		ingestIaCRow(ensureBuilder, row)
	}

	// Leg 2: CloudResource.owning_repo_id direct ownership.
	directRows, err := readLeg(RepoDirectCloudResourcesCypher)
	if err != nil {
		return TraceResult{}, err
	}
	for _, row := range directRows {
		if !rowAllowedForAccess(access, row, "cloud_owner_repo", "owning_repo_id") {
			continue
		}
		if cb := upsertCloudFromRow(ensureBuilder, row); cb != nil {
			cb.addHop("cloud_resource_owner")
			cb.addPath("cloud_owner:"+cb.uid, map[string]any{
				"hop_type":       "cloud_resource_owner",
				"id":             cb.uid,
				"owning_repo_id": querycontract.StringVal(row, "cloud_owner_repo"),
			})
		}
	}

	// Leg 3: Image build provenance -> CloudResource or WorkloadInstance -> CloudResource.
	imageRows, err := readLeg(RepoImageDeployedInfraCypher)
	if err != nil {
		return TraceResult{}, err
	}
	for _, row := range imageRows {
		if !rowAllowedForAccess(access, row, "cloud_owner_repo", "owning_repo_id", "instance_repo_id") {
			continue
		}
		ingestImageRow(ensureBuilder, row)
	}

	// Leg 4: Repository -> Workload -> WorkloadInstance -> CloudResource.
	workloadRows, err := readLeg(RepoWorkloadDeployedInfraCypher)
	if err != nil {
		return TraceResult{}, err
	}
	for _, row := range workloadRows {
		if !rowAllowedForAccess(access, row, "cloud_owner_repo", "owning_repo_id", "instance_repo_id") {
			continue
		}
		ingestWorkloadRow(ensureBuilder, row)
	}

	// Leg 5: DNS hops (ROUTES_TO / IN_ZONE / owning_repo_id) when include_dns=true.
	if filter.IncludeDNS {
		cloudUIDs := make([]string, 0, len(cloudBuilders))
		for uid := range cloudBuilders {
			cloudUIDs = append(cloudUIDs, uid)
		}
		sort.Strings(cloudUIDs)
		dnsParams := querycontract.CopyMap(params)
		dnsParams["cloud_uids"] = cloudUIDs
		dnsRows, err := graph.Run(ctx, RepoDNSRecordsCypher, dnsParams)
		if err != nil {
			return TraceResult{}, err
		}
		if len(dnsRows) > MaxCandidateRowsPerLeg {
			candidateCapReached = true
			dnsRows = dnsRows[:MaxCandidateRowsPerLeg]
		}
		for _, row := range dnsRows {
			if !rowAllowedForAccess(access, row, "dns_owner_repo", "owning_repo_id") {
				continue
			}
			hopType := querycontract.StringVal(row, "hop_type")
			if access.Scoped() && (hopType == "dns_in_zone" || hopType == "dns_owner") {
				owner := strings.TrimSpace(querycontract.FirstNonEmptyString(
					querycontract.StringVal(row, "dns_owner_repo"),
					querycontract.StringVal(row, "owning_repo_id"),
				))
				if owner == "" || !access.AllowsRepositoryID(owner) {
					continue
				}
			}
			ingestDNSRow(ensureBuilder, cloudBuilders, row)
		}
	}

	return paginateAndSummarizeDeployedInfra(repo, filter, itemsByKey, candidateCapReached)
}

func paginateAndSummarizeDeployedInfra(
	repo RepoRef,
	filter Filter,
	itemsByKey map[string]*itemBuilder,
	candidateCapReached bool,
) (TraceResult, error) {
	allItems := make([]map[string]any, 0, len(itemsByKey))
	var cloudCount, tfStateCount, dnsCount int
	for _, b := range itemsByKey {
		item := b.build()
		if !matchesFilter(item, filter) {
			continue
		}
		allItems = append(allItems, item)
		switch querycontract.StringVal(item, "kind") {
		case KindCloudResource:
			cloudCount++
		case KindTerraformStateResource:
			tfStateCount++
		case KindDNSRecord:
			dnsCount++
		}
	}

	sort.Slice(allItems, func(i, j int) bool {
		return compareItemOrder(allItems[i], allItems[j]) < 0
	})

	startIdx := 0
	if filter.HasCursor && filter.Cursor != nil {
		cursorRow := map[string]any{
			"kind":          filter.Cursor.Kind,
			"resource_type": filter.Cursor.ResourceType,
			"name":          filter.Cursor.Name,
			"uid":           filter.Cursor.UID,
		}
		for idx, item := range allItems {
			if compareItemOrder(item, cursorRow) > 0 {
				startIdx = idx
				break
			}
			if idx == len(allItems)-1 {
				startIdx = len(allItems)
			}
		}
	}

	endIdx := startIdx + filter.Limit
	if endIdx > len(allItems) {
		endIdx = len(allItems)
	}
	page := allItems[startIdx:endIdx]
	hasMore := endIdx < len(allItems)
	nextCursor := ""
	if hasMore && len(page) > 0 {
		last := page[len(page)-1]
		var err error
		nextCursor, err = encodeCursor(CursorKey{
			Version:      cursorVersion,
			RepoID:       repo.ID,
			FilterDigest: filter.digest(repo.ID),
			Kind:         querycontract.StringVal(last, "kind"),
			ResourceType: querycontract.StringVal(last, "resource_type"),
			Name:         querycontract.StringVal(last, "name"),
			UID:          querycontract.StringVal(last, "uid"),
		})
		if err != nil {
			return TraceResult{}, err
		}
	}

	var partialReasons []string
	if candidateCapReached {
		partialReasons = append(partialReasons, "candidate_cap_reached")
	}

	summary := map[string]any{
		"total_items":                    len(allItems),
		"cloud_resource_count":           cloudCount,
		"terraform_state_resource_count": tfStateCount,
		"dns_record_count":               dnsCount,
		"truncated":                      hasMore || candidateCapReached,
	}

	return TraceResult{
		Repo:           repo,
		Items:          page,
		Summary:        summary,
		NextCursor:     nextCursor,
		Truncated:      hasMore || candidateCapReached,
		PartialReasons: partialReasons,
	}, nil
}
