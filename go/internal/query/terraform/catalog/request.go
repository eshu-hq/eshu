// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package catalog

import (
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"

	tfcatalogreducer "github.com/eshu-hq/eshu/go/internal/reducer/terraform/catalog"
	terraformcatalog "github.com/eshu-hq/eshu/go/internal/storage/postgres/terraform/catalog"
)

const (
	defaultLimit     = 50
	maxLimit         = 200
	maxFilterLength  = 512
	maxVersionDigits = 9
	maxVersionParts  = 3
)

type requestError string

func (e requestError) Error() string { return string(e) }

type providerRequest struct {
	providerSource string
	repoID         string
	sourceKind     string
	bounds         []int
	groupBy        string
	limit          int
	cursor         *terraformcatalog.ProviderCursor
}

func (r providerRequest) compares() bool { return len(r.bounds) > 0 }

func (r providerRequest) boundText() string { return formatVersionBounds(r.bounds) }

func (r providerRequest) echo() map[string]any {
	out := map[string]any{"group_by": r.groupBy}
	if r.providerSource != "" {
		out["provider_source"] = r.providerSource
	}
	if r.repoID != "" {
		out["repo_id"] = r.repoID
	}
	if r.sourceKind != "" {
		out["source_kind"] = r.sourceKind
	}
	if r.compares() {
		out["version_below"] = r.boundText()
	}
	return out
}

type moduleRequest struct {
	source     string
	sourceKind string
	bounds     []int
	repoID     string
	groupBy    string
	limit      int
	cursor     *terraformcatalog.ModuleCursor
}

func (r moduleRequest) compares() bool { return len(r.bounds) > 0 }

func (r moduleRequest) boundText() string { return formatVersionBounds(r.bounds) }

func (r moduleRequest) echo() map[string]any {
	out := map[string]any{"group_by": r.groupBy}
	if r.source != "" {
		out["source"] = r.source
	}
	if r.sourceKind != "" {
		out["source_kind"] = r.sourceKind
	}
	if r.repoID != "" {
		out["repo_id"] = r.repoID
	}
	if r.compares() {
		out["version_below"] = r.boundText()
	}
	return out
}

func parseProviderRequest(r *http.Request) (providerRequest, error) {
	q := r.URL.Query()
	req := providerRequest{
		repoID:     strings.TrimSpace(q.Get("repo_id")),
		sourceKind: strings.TrimSpace(q.Get("source_kind")),
		groupBy:    strings.TrimSpace(q.Get("group_by")),
		limit:      defaultLimit,
	}
	if rawSrc := strings.TrimSpace(q.Get("provider_source")); rawSrc != "" {
		if len(rawSrc) > maxFilterLength {
			return providerRequest{}, requestError("provider_source exceeds maximum length")
		}
		req.providerSource = tfcatalogreducer.NormalizeProviderSource(rawSrc, "")
	}
	if len(req.repoID) > maxFilterLength {
		return providerRequest{}, requestError("repo_id exceeds maximum length")
	}
	if req.sourceKind != "" {
		switch req.sourceKind {
		case terraformcatalog.ProviderSourceKindLockfile,
			terraformcatalog.ProviderSourceKindRequiredProviders,
			terraformcatalog.ProviderSourceKindProviderBlock,
			terraformcatalog.ProviderSourceKindAppliedState:
		default:
			return providerRequest{}, requestError("source_kind must be one of lockfile, required_providers, provider_block, applied_state")
		}
	}
	if req.groupBy == "" {
		req.groupBy = terraformcatalog.GroupByNone
	}
	switch req.groupBy {
	case terraformcatalog.GroupByNone,
		terraformcatalog.GroupByProviderSource,
		terraformcatalog.GroupByVersion,
		terraformcatalog.GroupByRepo:
	default:
		return providerRequest{}, requestError("group_by must be one of none, provider_source, version, repo")
	}

	bounds, err := parseVersionBoundsParams(q.Get("version_below"), q.Get("major_below"))
	if err != nil {
		return providerRequest{}, err
	}
	req.bounds = bounds

	limit, err := parseLimitParam(q.Get("limit"))
	if err != nil {
		return providerRequest{}, err
	}
	req.limit = limit

	if token := strings.TrimSpace(q.Get("cursor")); token != "" {
		c, err := decodeProviderCursor(token, req.groupBy)
		if err != nil {
			return providerRequest{}, err
		}
		req.cursor = c
	}
	return req, nil
}

func parseModuleRequest(r *http.Request) (moduleRequest, error) {
	q := r.URL.Query()
	rawSource := strings.TrimSpace(q.Get("source"))
	req := moduleRequest{
		sourceKind: strings.TrimSpace(q.Get("source_kind")),
		repoID:     strings.TrimSpace(q.Get("repo_id")),
		groupBy:    strings.TrimSpace(q.Get("group_by")),
		limit:      defaultLimit,
	}
	if len(rawSource) > maxFilterLength || len(req.repoID) > maxFilterLength {
		return moduleRequest{}, requestError("source and repo_id must be at most 512 characters")
	}
	if rawSource != "" {
		norm, _, _ := tfcatalogreducer.ClassifyModuleSource(rawSource)
		req.source = norm
	}
	if req.sourceKind != "" {
		switch req.sourceKind {
		case terraformcatalog.ModuleSourceKindRegistry,
			terraformcatalog.ModuleSourceKindGit,
			terraformcatalog.ModuleSourceKindLocal:
		default:
			return moduleRequest{}, requestError("source_kind must be one of registry, git, local")
		}
	}
	if req.groupBy == "" {
		req.groupBy = terraformcatalog.GroupByNone
	}
	switch req.groupBy {
	case terraformcatalog.GroupByNone,
		terraformcatalog.GroupBySource,
		terraformcatalog.GroupBySourceVersion,
		terraformcatalog.GroupByRepo:
	default:
		return moduleRequest{}, requestError("group_by must be one of none, source, source_version, repo")
	}

	bounds, err := parseVersionBoundsParams(q.Get("version_below"), "")
	if err != nil {
		return moduleRequest{}, err
	}
	req.bounds = bounds

	limit, err := parseLimitParam(q.Get("limit"))
	if err != nil {
		return moduleRequest{}, err
	}
	req.limit = limit

	if token := strings.TrimSpace(q.Get("cursor")); token != "" {
		c, err := decodeModuleCursor(token, req.groupBy)
		if err != nil {
			return moduleRequest{}, err
		}
		req.cursor = c
	}
	return req, nil
}

func parseLimitParam(raw string) (int, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return defaultLimit, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 || n > maxLimit {
		return 0, requestError(fmt.Sprintf("limit must be an integer between 1 and %d", maxLimit))
	}
	return n, nil
}

func parseVersionBoundsParams(versionBelowRaw, majorBelowRaw string) ([]int, error) {
	versionBelow := strings.TrimSpace(versionBelowRaw)
	majorBelow := strings.TrimSpace(majorBelowRaw)
	switch {
	case versionBelow != "" && majorBelow != "":
		return nil, requestError("send major_below or version_below, not both")
	case majorBelow != "":
		if len(majorBelow) > maxVersionDigits || strings.TrimLeft(majorBelow, "0123456789") != "" {
			return nil, requestError("major_below must be a non-negative integer")
		}
		val, err := strconv.Atoi(majorBelow)
		if err != nil || val < 0 || val > math.MaxInt32 {
			return nil, requestError("major_below must be a non-negative integer")
		}
		return []int{val}, nil
	case versionBelow != "":
		return parseVersionBelow(versionBelow)
	default:
		return nil, nil
	}
}

func parseVersionBelow(text string) ([]int, error) {
	parts := strings.Split(text, ".")
	if len(parts) > maxVersionParts {
		return nil, requestError("version_below takes at most major.minor.patch")
	}
	bounds := make([]int, len(parts))
	for i, part := range parts {
		if part == "" || len(part) > maxVersionDigits || strings.TrimLeft(part, "0123456789") != "" {
			return nil, requestError("version_below must be digits separated by dots, such as 5, 5.10, or 5.10.3")
		}
		v, err := strconv.Atoi(part)
		if err != nil {
			return nil, requestError("version_below must be digits separated by dots, such as 5, 5.10, or 5.10.3")
		}
		bounds[i] = v
	}
	return bounds, nil
}

func formatVersionBounds(bounds []int) string {
	parts := make([]string, len(bounds))
	for i, b := range bounds {
		parts[i] = strconv.Itoa(b)
	}
	return strings.Join(parts, ".")
}
