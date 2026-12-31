// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evaluate

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/eshu-hq/eshu-sdk/wirecontract/httpwire"
	gg "github.com/eshu-hq/eshu/go/tools/internal/goldengate"
)

// HTTPDoer is the minimal HTTP client interface used by HTTP and MCP clients.
type HTTPDoer interface {
	Do(req *http.Request) (*http.Response, error)
}

// HTTPClient queries the live eshu-api HTTP surface with Bearer authentication.
type HTTPClient struct {
	BaseURL string
	APIKey  string
	Doer    HTTPDoer
}

// NewHTTPClient creates an authenticated HTTPClient targeting baseURL.
func NewHTTPClient(baseURL, apiKey string) *HTTPClient {
	return &HTTPClient{
		BaseURL: strings.TrimRight(baseURL, "/"),
		APIKey:  apiKey,
		Doer:    &http.Client{Timeout: 30 * time.Second},
	}
}

// Request executes one HTTP query shape request and returns status code and
// response body.
func (c *HTTPClient) Request(ctx context.Context, method, path string, shape gg.QueryShape) (int, []byte, error) {
	doer := c.Doer
	if doer == nil {
		doer = &http.Client{Timeout: 30 * time.Second}
	}
	var body io.Reader
	if len(shape.RequestBody) > 0 {
		raw, err := json.Marshal(shape.RequestBody)
		if err != nil {
			return 0, nil, fmt.Errorf("evaluate: marshal HTTP request body for %s %s: %w", method, path, err)
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.BaseURL+path, body)
	if err != nil {
		return 0, nil, fmt.Errorf("evaluate: build HTTP request %s %s: %w", method, path, err)
	}
	if c.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.APIKey)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if shape.Envelope {
		req.Header.Set("Accept", httpwire.EnvelopeMIME)
	}
	resp, err := doer.Do(req)
	if err != nil {
		return 0, nil, fmt.Errorf("evaluate: %s %s: %w", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()

	respBody, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return resp.StatusCode, nil, fmt.Errorf("evaluate: read HTTP response %s %s: %w", method, path, err)
	}
	return resp.StatusCode, respBody, nil
}

// CheckHTTP evaluates every HTTP query shape in snap against client and returns
// the raw response bodies keyed by shape name so downstream CLI parity checks
// can compare live results without duplicate network requests.
func CheckHTTP(ctx context.Context, client *HTTPClient, snap gg.Snapshot, report *gg.Report) (map[string][]byte, error) {
	keys := make([]string, 0, len(snap.QueryShapes.HTTP))
	for k := range snap.QueryShapes.HTTP {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	bodies := make(map[string][]byte, len(keys))
	for _, key := range keys {
		shape := snap.QueryShapes.HTTP[key]
		method, path, err := parseHTTPShapeKey(key)
		if err != nil {
			return nil, err
		}
		status, body, err := client.Request(ctx, method, path, shape)
		if err != nil {
			report.AddCheck("query", key, false, true, err.Error())
			continue
		}
		if status < 200 || status >= 300 {
			report.AddCheck("query", key, false, true, fmt.Sprintf("HTTP %d from %s", status, path))
			continue
		}
		bodies[key] = body
		report.Add(gg.EvaluateQueryShape(key, shape, body))
	}
	return bodies, nil
}

func parseHTTPShapeKey(key string) (string, string, error) {
	parts := strings.Fields(key)
	if len(parts) != 2 {
		return "", "", fmt.Errorf("evaluate: HTTP query shape key %q must be '<METHOD> <path>'", key)
	}
	switch parts[0] {
	case http.MethodGet, http.MethodPost:
		return parts[0], parts[1], nil
	default:
		return "", "", fmt.Errorf("evaluate: HTTP query shape key %q only supports GET and POST", key)
	}
}
