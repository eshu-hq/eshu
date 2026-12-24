// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package toolcatalog

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

// ErrUnknownTool reports a tool name absent from the catalog.
var ErrUnknownTool = errors.New("unknown tool")

// dispatchTimeout bounds one inner read, matching the deterministic 30s
// default the retired in-tree dispatch used.
const dispatchTimeout = 30 * time.Second

// Request describes the inner HTTP request a tool call resolves to.
type Request struct {
	Method string
	Path   string
	Query  map[string]string
	Body   map[string]any
}

// Resolve maps a tool name and its arguments to the inner HTTP request the
// query handler serves. Path placeholders ({arg}) are filled from args with
// path escaping; a missing or empty placeholder argument is an error naming
// it, before any request is built. The "fields" argument (an MCP
// presentation filter the satellite applies) is never forwarded to a route.
func Resolve(toolName string, args map[string]any) (Request, error) {
	if _, err := entries(); err != nil {
		return Request{}, err
	}
	entry, ok := byName[toolName]
	if !ok {
		return Request{}, fmt.Errorf("%w: %s", ErrUnknownTool, toolName)
	}
	// A discriminator variant (when one matches) replaces the base route
	// wholesale: method, path, query keys, and body keys.
	method, pathTemplate, queryParams, bodyKeys := entry.Method, entry.Path, entry.Query, entry.BodyKeys
variantSearch:
	for _, variant := range entry.Variants {
		got, isString := args[variant.Arg].(string)
		if !isString {
			continue
		}
		for _, want := range variant.Values {
			if got == want {
				method, pathTemplate, queryParams, bodyKeys = variant.Method, variant.Path, variant.Query, variant.BodyKeys
				break variantSearch
			}
		}
	}
	path := pathTemplate
	for {
		open := strings.Index(path, "{")
		if open < 0 {
			break
		}
		closeIdx := strings.Index(path[open:], "}")
		if closeIdx < 0 {
			return Request{}, fmt.Errorf("toolcatalog: tool %q path %q has an unclosed placeholder", toolName, pathTemplate)
		}
		arg := path[open+1 : open+closeIdx]
		// A placeholder may name selector alternatives in precedence order
		// ({service_id|workload_id|service_name}); the first present wins,
		// mirroring the satellite selector's firstSelector precedence.
		text := firstArgText(args, arg)
		if strings.TrimSpace(text) == "" {
			return Request{}, fmt.Errorf("toolcatalog: tool %q requires argument %q for its route path", toolName, arg)
		}
		path = path[:open] + url.PathEscape(text) + path[open+closeIdx+1:]
	}
	req := Request{Method: method, Path: path}
	if len(queryParams) > 0 {
		req.Query = make(map[string]string, len(queryParams))
		for _, q := range queryParams {
			if q.Key == "fields" || q.Arg == "fields" {
				continue
			}
			if q.Arg != "" {
				if text := firstArgText(args, q.Arg); text != "" {
					req.Query[q.Key] = text
					continue
				}
			}
			if q.Const != "" {
				req.Query[q.Key] = q.Const
			}
		}
	}
	if len(bodyKeys) > 0 {
		req.Body = make(map[string]any, len(bodyKeys))
		for _, b := range bodyKeys {
			if b.Key == "fields" || b.Arg == "fields" {
				continue
			}
			if b.Arg != "" {
				if raw, present := args[b.Arg]; present && raw != nil {
					req.Body[b.Key] = raw
					continue
				}
			}
			if len(b.Const) > 0 {
				var v any
				if err := json.Unmarshal(b.Const, &v); err == nil {
					req.Body[b.Key] = v
				}
			}
		}
	}
	return req, nil
}

// firstArgText returns the stringified value of the first present argument
// among pipe-separated alternatives (a single name is the common case).
func firstArgText(args map[string]any, alternatives string) string {
	for _, name := range strings.Split(alternatives, "|") {
		if raw, present := args[name]; present {
			if text := stringify(raw); strings.TrimSpace(text) != "" {
				return text
			}
		}
	}
	return ""
}

// stringify renders a decoded JSON argument for a path or query slot.
// Composite values have no slot representation and yield "".
func stringify(v any) string {
	switch t := v.(type) {
	case nil:
		return ""
	case string:
		return t
	case bool:
		if t {
			return "true"
		}
		return "false"
	case float64:
		return strconv.FormatFloat(t, 'f', -1, 64)
	case float32:
		return stringify(float64(t))
	case int:
		return fmt.Sprint(t)
	case int64:
		return fmt.Sprint(t)
	case json.Number:
		return t.String()
	default:
		return ""
	}
}

// RunReadOnlyTool invokes a read-only tool in-process against handler (the
// authenticated query mux) and returns the canonical envelope when the
// response carries one, else the decoded plain-JSON value. It is the Ask
// engine seam that replaces the retired internal/mcp dispatch: one bounded
// synchronous ServeHTTP call, scope threaded via ctx and authHeader exactly
// as an HTTP caller would present it. A non-nil error means the call never
// produced a usable response (unknown tool, missing path argument, timeout,
// or a non-envelope HTTP failure).
func RunReadOnlyTool(
	ctx context.Context,
	handler http.Handler,
	toolName string,
	args map[string]any,
	authHeader string,
	logger *slog.Logger,
) (*querycontract.ResponseEnvelope, any, bool, error) {
	if handler == nil {
		return nil, nil, false, fmt.Errorf("toolcatalog: handler is nil")
	}
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	route, err := Resolve(toolName, args)
	if err != nil {
		return nil, nil, false, err
	}
	dispatchCtx, cancel := context.WithTimeout(ctx, dispatchTimeout)
	defer cancel()

	var body io.Reader
	if route.Body != nil {
		encoded, err := json.Marshal(route.Body)
		if err != nil {
			return nil, nil, false, fmt.Errorf("toolcatalog: encode request body: %w", err)
		}
		body = bytes.NewReader(encoded)
	}
	req, err := http.NewRequestWithContext(dispatchCtx, route.Method, route.Path, body)
	if err != nil {
		return nil, nil, false, fmt.Errorf("toolcatalog: create request: %w", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/eshu.envelope+json")
	if authHeader != "" {
		req.Header.Set("Authorization", authHeader)
	}
	if len(route.Query) > 0 {
		q := req.URL.Query()
		for k, v := range route.Query {
			q.Set(k, v)
		}
		req.URL.RawQuery = q.Encode()
	}
	logger.Debug("toolcatalog dispatch", "tool", toolName, "method", route.Method, "path", route.Path)

	// A canceled caller must not dispatch at all: the inner handler would
	// otherwise do work whose result nobody can consume.
	if err := dispatchCtx.Err(); err != nil {
		return nil, nil, false, fmt.Errorf("toolcatalog: tool %q dispatch: %w", toolName, err)
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if err := dispatchCtx.Err(); err != nil {
		return nil, nil, false, fmt.Errorf("toolcatalog: tool %q dispatch: %w", toolName, err)
	}
	if envelope, ok := parseCanonicalEnvelope(rec.Body.Bytes()); ok {
		return envelope, nil, rec.Code < 200 || rec.Code >= 300, nil
	}
	if rec.Code < 200 || rec.Code >= 300 {
		return nil, nil, false, fmt.Errorf("toolcatalog: tool %q: HTTP %d: %s", toolName, rec.Code, strings.TrimSpace(rec.Body.String()))
	}
	var value any
	if err := json.Unmarshal(rec.Body.Bytes(), &value); err != nil {
		return nil, rec.Body.String(), false, nil
	}
	return nil, value, false, nil
}

// parseCanonicalEnvelope decodes body as a canonical response envelope when
// it carries the three required top-level keys (data, truth, error).
func parseCanonicalEnvelope(body []byte) (*querycontract.ResponseEnvelope, bool) {
	var top map[string]json.RawMessage
	if err := json.Unmarshal(body, &top); err != nil {
		return nil, false
	}
	for _, key := range []string{"data", "truth", "error"} {
		if _, ok := top[key]; !ok {
			return nil, false
		}
	}
	var envelope querycontract.ResponseEnvelope
	if err := json.Unmarshal(body, &envelope); err != nil {
		return nil, false
	}
	return &envelope, true
}
