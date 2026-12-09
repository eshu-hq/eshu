// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package infra

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

const (
	// DefaultLimit is the default deployed-infrastructure page size.
	DefaultLimit = 50
	// MaxLimit is the upper bound on deployed-infrastructure page size.
	MaxLimit        = 200
	maxFilterLength = 128
)

// Filter holds the validated filter, inclusion, and paging arguments for
// GET /api/v0/repositories/{repo_id}/deployed-infrastructure.
type Filter struct {
	Provider                string
	AccountID               string
	Region                  string
	ResourceType            string
	Environment             string
	IncludeDNS              bool
	IncludeSecurityFindings bool
	Limit                   int
	RawCursor               string
	HasCursor               bool
	Cursor                  *CursorKey
}

func parseFilter(w http.ResponseWriter, r *http.Request) (Filter, bool) {
	filter := Filter{
		Provider:     strings.TrimSpace(querycontract.QueryParam(r, "provider")),
		AccountID:    strings.TrimSpace(querycontract.QueryParam(r, "account_id")),
		Region:       strings.TrimSpace(querycontract.QueryParam(r, "region")),
		ResourceType: strings.TrimSpace(querycontract.QueryParam(r, "resource_type")),
		Environment:  strings.TrimSpace(querycontract.QueryParam(r, "environment")),
		IncludeDNS:   true,
		Limit:        DefaultLimit,
	}
	for _, field := range []struct {
		name  string
		value string
	}{
		{name: "provider", value: filter.Provider},
		{name: "account_id", value: filter.AccountID},
		{name: "region", value: filter.Region},
		{name: "resource_type", value: filter.ResourceType},
		{name: "environment", value: filter.Environment},
	} {
		if len(field.value) > maxFilterLength {
			querycontract.WriteError(w, http.StatusBadRequest, fmt.Sprintf("%s must not exceed %d characters", field.name, maxFilterLength))
			return Filter{}, false
		}
	}

	if r.URL.Query().Has("include_dns") {
		rawDNS := strings.TrimSpace(querycontract.QueryParam(r, "include_dns"))
		parsedDNS, err := strconv.ParseBool(rawDNS)
		if err != nil {
			querycontract.WriteError(w, http.StatusBadRequest, "include_dns must be true or false")
			return Filter{}, false
		}
		filter.IncludeDNS = parsedDNS
	}

	if r.URL.Query().Has("include_security_findings") {
		rawSec := strings.TrimSpace(querycontract.QueryParam(r, "include_security_findings"))
		parsedSec, err := strconv.ParseBool(rawSec)
		if err != nil {
			querycontract.WriteError(w, http.StatusBadRequest, "include_security_findings must be true or false")
			return Filter{}, false
		}
		filter.IncludeSecurityFindings = parsedSec
	}

	if r.URL.Query().Has("limit") {
		rawLimit := strings.TrimSpace(querycontract.QueryParam(r, "limit"))
		limit, err := strconv.Atoi(rawLimit)
		if err != nil || limit < 1 || limit > MaxLimit {
			querycontract.WriteError(w, http.StatusBadRequest, fmt.Sprintf("limit must be an integer between 1 and %d", MaxLimit))
			return Filter{}, false
		}
		filter.Limit = limit
	}

	if r.URL.Query().Has("cursor") {
		rawCursor := strings.TrimSpace(querycontract.QueryParam(r, "cursor"))
		if rawCursor == "" || rawCursor == "{}" {
			querycontract.WriteError(w, http.StatusBadRequest, errBadCursor.Error())
			return Filter{}, false
		}
		key, err := decodeCursor(rawCursor)
		if err != nil {
			querycontract.WriteError(w, http.StatusBadRequest, errBadCursor.Error())
			return Filter{}, false
		}
		filter.HasCursor = true
		filter.RawCursor = rawCursor
		filter.Cursor = &key
	}

	return filter, true
}

func (f Filter) digest(repoID string) string {
	payload, _ := json.Marshal(struct {
		RepoID       string `json:"repo_id"`
		Provider     string `json:"provider"`
		AccountID    string `json:"account_id"`
		Region       string `json:"region"`
		ResourceType string `json:"resource_type"`
		Environment  string `json:"environment"`
		IncludeDNS   bool   `json:"include_dns"`
	}{
		RepoID:       repoID,
		Provider:     strings.ToLower(f.Provider),
		AccountID:    f.AccountID,
		Region:       f.Region,
		ResourceType: f.ResourceType,
		Environment:  f.Environment,
		IncludeDNS:   f.IncludeDNS,
	})
	sum := sha256.Sum256(payload)
	return hex.EncodeToString(sum[:8])
}
