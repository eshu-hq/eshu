// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package config

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	pgdeployconfig "github.com/eshu-hq/eshu/go/internal/storage/postgres/deploy/config"
)

const (
	maxRequestBytes = 1 << 20
	maxSelectorLen  = 512
	maxProviderLen  = 128
)

type queryRequest struct {
	RepoID      string `json:"repo_id"`
	ServiceID   string `json:"service_id"`
	ServiceName string `json:"service_name"`
	ConfigKind  string `json:"config_kind"`
	Provider    string `json:"provider"`
	JNDIName    string `json:"jndi_name"`
	Host        string `json:"host"`
	Limit       *int   `json:"limit"`
	Cursor      string `json:"cursor"`
}

type validatedRequest struct {
	repoID      string
	serviceID   string
	serviceName string
	configKind  string
	provider    string
	jndiName    string
	host        string
	limit       int
	cursor      *pgdeployconfig.Cursor
}

func (r validatedRequest) filtersEcho() map[string]any {
	out := make(map[string]any)
	if r.repoID != "" {
		out["repo_id"] = r.repoID
	}
	if r.serviceID != "" {
		out["service_id"] = r.serviceID
	}
	if r.serviceName != "" {
		out["service_name"] = r.serviceName
	}
	if r.configKind != "" {
		out["config_kind"] = r.configKind
	}
	if r.provider != "" {
		out["provider"] = r.provider
	}
	if r.jndiName != "" {
		out["jndi_name"] = r.jndiName
	}
	if r.host != "" {
		out["host"] = r.host
	}
	return out
}

type requestError string

func (e requestError) Error() string { return string(e) }

func parseRequest(w http.ResponseWriter, r *http.Request) (validatedRequest, error) {
	if r.Body == nil {
		return validatedRequest{}, requestError("request body is required")
	}
	var body queryRequest
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRequestBytes))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&body); err != nil {
		if errors.Is(err, io.EOF) {
			return validatedRequest{}, requestError("request body is required")
		}
		return validatedRequest{}, requestError("invalid JSON request body")
	}
	if decoder.Decode(&struct{}{}) != io.EOF {
		return validatedRequest{}, requestError("request body must hold one JSON object")
	}
	return body.validate()
}

func (q queryRequest) validate() (validatedRequest, error) {
	out := validatedRequest{
		repoID:      strings.TrimSpace(q.RepoID),
		serviceID:   strings.TrimSpace(q.ServiceID),
		serviceName: strings.TrimSpace(q.ServiceName),
		configKind:  strings.TrimSpace(q.ConfigKind),
		provider:    strings.TrimSpace(q.Provider),
		jndiName:    strings.TrimSpace(q.JNDIName),
		host:        strings.TrimSpace(q.Host),
		limit:       pgdeployconfig.DefaultLimit,
	}

	if len(out.repoID) > maxSelectorLen || len(out.serviceID) > maxSelectorLen ||
		len(out.serviceName) > maxSelectorLen || len(out.jndiName) > maxSelectorLen ||
		len(out.host) > maxSelectorLen {
		return validatedRequest{}, requestError("selector or filter exceeds maximum length")
	}
	if len(out.provider) > maxProviderLen {
		return validatedRequest{}, requestError("provider exceeds maximum length")
	}
	if out.configKind != "" && !isValidConfigKind(out.configKind) {
		return validatedRequest{}, requestError("config_kind must be one of datasource, jndi_resource, servlet_declaration, secret_reference")
	}
	if q.Limit != nil {
		if *q.Limit < 1 || *q.Limit > pgdeployconfig.MaxLimit {
			return validatedRequest{}, requestError("limit must be between 1 and 200")
		}
		out.limit = *q.Limit
	}
	if cur := strings.TrimSpace(q.Cursor); cur != "" {
		decoded, err := decodeCursor(cur)
		if err != nil {
			return validatedRequest{}, requestError("invalid cursor")
		}
		out.cursor = decoded
	}
	return out, nil
}

func isValidConfigKind(kind string) bool {
	for _, valid := range pgdeployconfig.ConfigKinds {
		if kind == valid {
			return true
		}
	}
	return false
}

func encodeCursor(cur *pgdeployconfig.Cursor) string {
	if cur == nil {
		return ""
	}
	raw, err := json.Marshal(cur)
	if err != nil {
		return ""
	}
	return base64.RawURLEncoding.EncodeToString(raw)
}

func decodeCursor(raw string) (*pgdeployconfig.Cursor, error) {
	data, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return nil, err
	}
	var cur pgdeployconfig.Cursor
	if err := json.Unmarshal(data, &cur); err != nil {
		return nil, err
	}
	if cur.RepoID == "" || cur.RelativePath == "" || cur.StartLine < 0 || cur.EntityID == "" {
		return nil, errors.New("incomplete cursor")
	}
	return &cur, nil
}
