// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"sort"
	"time"
)

// Operation is a seeded read request with a stable budget and report ID.
type Operation struct {
	Method string
	Path   string
	Body   string
	MCP    bool
	// Expect names the seeded response contract checked on every pilot read.
	// Empty keeps the inventory route's status-only sampling behavior.
	Expect string
}

// warmupRequests is the number of probes issued (and discarded) per route
// before the counted sample set starts. A cold connection and cold
// Postgres/NornicDB caches make the very first request(s) to a route
// unrepresentatively slow; without discarding them a single warmup request
// could dominate a small nearest-rank p95 sample (this is what a bare "run N requests, take p95" design misses).
const warmupRequests = 2

// hardFailedBodyCap bounds how much of a 5xx response body sweepRoute
// captures into RouteLatency.HardFailedBody — enough for an operator to see
// the error envelope, not so much that a pathological handler streaming a
// huge error body blows up the report.
const hardFailedBodyCap = 500

// SweepOptions configures SweepRoutes.
type SweepOptions struct {
	// BaseURL is the running eshu-api's base address, e.g. "http://localhost:18080".
	BaseURL string
	// MCPBaseURL is the running MCP HTTP transport address.
	MCPBaseURL string
	// APIKey authenticates every request as "Authorization: Bearer <APIKey>".
	APIKey string
	// Routes are operation IDs. Inventory routes use "METHOD /path"; selected
	// MCP calls use "MCP <tool>" and require an Operations fixture.
	Routes []string
	// Operations overrides the request shape for selected route IDs.
	Operations map[string]Operation
	// QueryArgs optionally supplies a raw query string (no leading "?") per
	// route, so a route that requires a selector (e.g. scope_id) can run its
	// real query instead of 400ing on a missing parameter. A route absent
	// from this map is requested with no query string.
	QueryArgs map[string]string
	// Iterations is the number of COUNTED requests issued per exercised
	// route — the sample set p95 is computed over. warmupRequests additional
	// requests are issued first and discarded (see its doc comment). A route
	// whose warmup probe returns a 4xx is not exercised and is not sampled
	// further.
	Iterations int
	// Runs is the number of counted sweeps per route. Run 1 follows the
	// discarded warmups; runs 2..Runs have no additional warmup. None proves
	// a cold cache. With zero or one, RouteLatency.P95 uses run 1 alone and
	// WarmSamples/WarmRunP95s stay empty.
	Runs int
	// Timeout bounds each individual request.
	Timeout time.Duration
	// Meter, when set, measures the Postgres work of each exercised route's
	// counted requests: Reset after the warmup requests, Read after the last
	// counted one. A meter error aborts the run. Nil leaves routes unmetered.
	Meter WorkMeter
	// Context bounds meter calls; nil means context.Background().
	Context context.Context
	// Diagnostics optionally retains selected status request correlation.
	Diagnostics *diagnosticClient
	// DiagnosticBoundary runs only before and after the selected status burst,
	// outside request samples and reported wall time. The callback must retain
	// failures and report them through the enclosing diagnostic finalizer.
	DiagnosticBoundary func(phase string)
	// BeforeRoute, when set, runs before each route's warmup requests, and so before the work
	// meter's Reset: Postgres work it does is never charged to a route. The winners leg uses it
	// to run the maintainer's keyed tick (latencygate.WinnersWatermarkKeeper). An error aborts the sweep.
	BeforeRoute func(ctx context.Context) error
}

// newSweepHTTPClient returns an http.Client with its own Transport cloned
// from http.DefaultTransport. A nil Transport would share the process-wide
// DefaultTransport connection pool across sweeps: many parallel tests spin
// httptest servers whose ports recycle, so an idle pooled connection to a
// closed server can break an in-flight request of an unrelated sweep with
// "http: CloseIdleConnections called". A per-sweep clone keeps pooling (and
// its timeouts) identical while isolating each sweep's idle connections;
// callers close them with CloseIdleConnections when the sweep finishes.
func newSweepHTTPClient(timeout time.Duration) *http.Client {
	transport := &http.Transport{}
	if dt, ok := http.DefaultTransport.(*http.Transport); ok {
		transport = dt.Clone()
	}
	return &http.Client{Timeout: timeout, Transport: transport}
}

// SweepRoutes issues warmupRequests discarded probes, then opts.Iterations
// counted requests, against each exercised route in opts.Routes, and
// returns one RouteLatency per route in the same order as opts.Routes. See
// RouteLatency's fields and sweepOne for what counts as a measured sample,
// a not-exercised route, a hard failure, or a sweep-aborting error.
func SweepRoutes(opts SweepOptions) ([]RouteLatency, error) {
	if opts.Iterations < 1 {
		return nil, fmt.Errorf("sweep: iterations must be at least 1, got %d (zero counted requests would pass every budget while measuring nothing)", opts.Iterations)
	}
	client := newSweepHTTPClient(opts.Timeout)
	defer client.CloseIdleConnections()
	ctx := opts.Context
	if ctx == nil {
		ctx = context.Background()
	}
	runs := opts.Runs
	if runs < 1 {
		runs = 1
	}
	results := make([]RouteLatency, 0, len(opts.Routes))

	for _, route := range opts.Routes {
		op, ok := opts.Operations[route]
		if !ok {
			method, path, err := SplitRoute(route)
			if err != nil {
				return nil, err
			}
			op = Operation{Method: method, Path: path}
		}
		baseURL := opts.BaseURL
		if op.MCP {
			baseURL = opts.MCPBaseURL
		}
		if baseURL == "" {
			return nil, fmt.Errorf("sweep %s: base URL is empty", route)
		}
		url := baseURL + op.Path
		if q := opts.QueryArgs[route]; q != "" {
			url += "?" + q
		}

		if opts.BeforeRoute != nil {
			if err := opts.BeforeRoute(ctx); err != nil {
				return nil, fmt.Errorf("sweep %s: %w", route, err)
			}
		}
		result, err := sweepRoute(ctx, client, route, url, opts.APIKey, opts.Iterations, runs, opts.Meter, op, opts.Diagnostics)
		if err != nil {
			return nil, err
		}
		result.Method, result.Path, result.MCP = op.Method, op.Path, op.MCP
		results = append(results, result)
	}

	return results, nil
}

// sweepRoute runs the warmup-then-counted sweep for one route: warmupRequests
// discarded probes, then `runs` independent passes of `iterations` counted
// requests each, with no additional warmup between passes. Run 1 follows
// warmupRequests probes (RouteLatency.Samples); runs 2..runs are later passes
// (RouteLatency.WarmSamples/WarmRunP95s). Selected pilots fail if a warmup
// response violates their expected result, so an intermittent wrong answer
// cannot disappear from the counted sample. See SweepOptions.Runs.
func sweepRoute(ctx context.Context, client *http.Client, route, url, apiKey string, iterations, runs int, meter WorkMeter, op Operation, diagnostics *diagnosticClient) (RouteLatency, error) {
	for i := 0; i < warmupRequests; i++ {
		_, status, body, err := sweepOperationObserved(client, url, apiKey, op, diagnosticRequestFor(diagnostics, "warmup", i))
		if err != nil {
			return RouteLatency{}, fmt.Errorf("sweep %s (warmup %d/%d): %w", route, i+1, warmupRequests, err)
		}
		if op.Expect != "" && (status >= 500 || status == 0) {
			return RouteLatency{Route: route, Exercised: true, Status: status, HardFailed: true, HardFailedBody: body}, nil
		}
		if status >= 400 && status < 500 {
			return RouteLatency{Route: route, Exercised: false, Status: status}, nil
		}
	}

	var snapshotMeter WorkSnapshotMeter
	var snapshotToken time.Time
	if meter != nil {
		if route == "MCP search_entity_content" {
			var ok bool
			snapshotMeter, ok = meter.(WorkSnapshotMeter)
			if !ok {
				return RouteLatency{}, fmt.Errorf("sweep %s: work meter has no statement snapshot support", route)
			}
		}
		if snapshotMeter != nil {
			var err error
			snapshotToken, err = snapshotMeter.BeginSnapshot(ctx)
			if err != nil {
				return RouteLatency{}, fmt.Errorf("sweep %s: begin work snapshot: %w", route, err)
			}
		} else if err := meter.Reset(ctx); err != nil {
			return RouteLatency{}, fmt.Errorf("sweep %s: reset work meter: %w", route, err)
		}
	}

	var coldSamples []time.Duration
	var warmSamples []time.Duration
	var warmRunP95s []time.Duration
	hardFailed := false
	clientFailed := false
	hardFailedBody := ""
	status := 0
	// providerClass tracks whether EVERY counted sample of a provider route
	// was the exact provider-unconfigured answer; one other sample ends it.
	_, providerClass := providerUnconfiguredRoutes[route]

	for run := 0; run < runs; run++ {
		runSamples := make([]time.Duration, 0, iterations)
		for i := 0; i < iterations; i++ {
			d, s, body, err := sweepOperationObserved(client, url, apiKey, op, diagnosticRequestFor(diagnostics, "serial", run*iterations+i))
			if err != nil {
				return RouteLatency{}, fmt.Errorf("sweep %s (run %d/%d, iteration %d/%d): %w", route, run+1, runs, i+1, iterations, err)
			}
			status = s
			if providerClass && !isProviderUnconfiguredResponse(route, s, body) {
				providerClass = false
			}
			if s >= 400 && s < 500 {
				clientFailed = true
			}
			if s >= 500 || (s == 0 && op.Expect != "") {
				if !hardFailed {
					hardFailedBody = body
				}
				hardFailed = true
			}
			runSamples = append(runSamples, d)
		}
		if run == 0 {
			coldSamples = runSamples
			continue
		}
		warmSamples = append(warmSamples, runSamples...)
		// percentile sorts in place; runSamples is this run's own slice, not
		// shared with warmSamples' backing array (warmSamples grows by
		// append, copying), so sorting it here does not disturb pooling
		// order above.
		warmRunP95s = append(warmRunP95s, p95(runSamples))
	}

	// Preserve the existing P95 selection: use the first counted pass when
	// there is no later data, otherwise pool runs 2..Runs. The first pass is
	// also warmed; the legacy coldSamples name does not describe cache state.
	official := coldSamples
	if len(warmSamples) > 0 {
		official = warmSamples
	}
	result := RouteLatency{
		Route:          route,
		P95:            p95(append([]time.Duration(nil), official...)),
		Exercised:      !clientFailed,
		Status:         status,
		HardFailed:     hardFailed,
		HardFailedBody: hardFailedBody,
		Samples:        coldSamples,
		WarmSamples:    warmSamples,
		WarmRunP95s:    warmRunP95s,
	}
	if providerClass && !clientFailed {
		// Every counted sample was the product's exact provider-unconfigured
		// 503: a typed, printed, counted not-exercised class, never a pass.
		result.Exercised = false
		result.HardFailed = false
		result.HardFailedBody = ""
		result.NotExercisedClass = notExercisedProviderUnconfigured
	}
	if meter != nil {
		var counters WorkCounters
		var err error
		if snapshotMeter != nil {
			var snapshot WorkSnapshot
			snapshot, err = snapshotMeter.EndSnapshot(ctx, snapshotToken)
			if err == nil {
				counters = snapshot.Counters
				result.StatementDiagnostics = &snapshot
			}
		} else {
			counters, err = meter.Read(ctx)
		}
		if err != nil {
			return RouteLatency{}, fmt.Errorf("sweep %s: read work meter: %w", route, err)
		}
		n := float64(iterations * runs)
		result.Metered = true
		result.Work = WorkPerRequest{
			Calls: float64(counters.Calls) / n,
			Rows:  float64(counters.Rows) / n,
			Blks:  float64(counters.Blks) / n,
		}
	}
	return result, nil
}

// sweepOperationObserved issues one request and returns its wall-clock duration and
// status code (0 for a timeout, which has no response).
//
// A response's status code does not fail the sweep, whatever it is: a
// no-arg GET route can legitimately answer 400 (a required query selector
// was omitted), 401/403 (this gate's key lacks that scope), or 404 (an
// unconfigured OAuth callback) without that being a defect in the route or
// this gate. sweepRoute uses the returned status to decide whether the
// route was exercised and whether it hard-failed, not to fail here.
//
// A client-side timeout is measured the same way, as a (large) latency
// sample: the #6793 infra-resource-aggregate regression manifested on the
// live instance as a hung connection (status 000, ~40s) rather than an error
// status, and that shape has to flow through to a budget breach, not abort
// the run before it is ever compared against a budget.
//
// Only a connection-level failure (nothing is listening, DNS failed) returns
// an error: that means eshu-api itself never came up, which is a gate setup
// problem, not a per-route latency signal.
func sweepOperationObserved(client *http.Client, url, apiKey string, op Operation, diagnostic *diagnosticRequest) (duration time.Duration, statusCode int, bodyText string, resultErr error) {
	req, err := http.NewRequest(op.Method, url, bytes.NewBufferString(op.Body))
	if err != nil {
		return 0, 0, "", fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+apiKey)
	// Bypass the query read cache so the latency gate always measures live
	// backend latency and Postgres/Neo4j query budgets (#12490).
	req.Header.Set("Cache-Control", "no-cache")
	if op.Body != "" {
		req.Header.Set("Content-Type", "application/json")
	}

	start := time.Now()
	serverID := ""
	if diagnostic != nil && op.Method == http.MethodGet && op.Path == "/api/v0/status/ingesters/repository" && !op.MCP {
		defer func() {
			diagnostic.client.record(diagnostic.phase, diagnostic.index, serverID, start, duration, statusCode)
		}()
	}
	resp, err := client.Do(req)
	elapsed := time.Since(start)
	if diagnostic != nil && resp != nil {
		serverID = resp.Header.Get(diagnosticResponseHeader)
	}
	if err != nil {
		var netErr net.Error
		if errors.As(err, &netErr) && netErr.Timeout() {
			return elapsed, 0, "", nil
		}
		return 0, 0, "", fmt.Errorf("request %s: %w", url, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if op.Expect != "" && resp.StatusCode >= 200 && resp.StatusCode < 400 && resp.StatusCode != http.StatusOK {
		return elapsed, http.StatusInternalServerError, fmt.Sprintf("pilot expected HTTP 200, got %d", resp.StatusCode), nil
	}

	body := ""
	if op.MCP || op.Expect != "" {
		const maxMCPResponseBytes = 8 << 20
		b, readErr := io.ReadAll(io.LimitReader(resp.Body, maxMCPResponseBytes+1))
		elapsed = time.Since(start)
		if readErr != nil || len(b) > maxMCPResponseBytes {
			return elapsed, http.StatusInternalServerError, "pilot response body could not be read within 8 MiB", nil
		}
		body = string(b)
	} else if resp.StatusCode >= 500 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, hardFailedBodyCap))
		body = string(b)
	}
	if op.MCP && resp.StatusCode < 400 {
		var envelope struct {
			JSONRPC string `json:"jsonrpc"`
			Result  *struct {
				IsError bool `json:"isError"`
			} `json:"result"`
			Error json.RawMessage `json:"error"`
		}
		if err := json.Unmarshal([]byte(body), &envelope); err != nil || envelope.JSONRPC != "2.0" || envelope.Result == nil || len(envelope.Error) > 0 || envelope.Result.IsError {
			return elapsed, http.StatusInternalServerError, body, nil
		}
	}
	if op.Expect != "" && resp.StatusCode == http.StatusOK {
		if err := validatePilotResponse(op.Expect, []byte(body)); err != nil {
			return elapsed, http.StatusInternalServerError, fmt.Sprintf("pilot response violates %s: %v", op.Expect, err), nil
		}
	}

	if (op.MCP || op.Expect != "") && len(body) > hardFailedBodyCap {
		body = body[:hardFailedBodyCap]
	}
	return elapsed, resp.StatusCode, body, nil
}

// percentile returns the nearest-rank p'th percentile of durations: the
// smallest value v such that at least p of samples are <= v, i.e. the
// ceil(p*n)'th smallest sample (1-indexed). durations is sorted in place.
// For p=0.95, n=20 this is index 18 (0-indexed) — the SECOND-highest sample,
// not the maximum — so a single outlier does not dominate the statistic.
func percentile(durations []time.Duration, p float64) time.Duration {
	if len(durations) == 0 {
		return 0
	}
	sort.Slice(durations, func(i, j int) bool { return durations[i] < durations[j] })
	rank := int(math.Ceil(p * float64(len(durations))))
	idx := rank - 1
	if idx >= len(durations) {
		idx = len(durations) - 1
	}
	if idx < 0 {
		idx = 0
	}
	return durations[idx]
}

// p95 returns percentile(durations, 0.95); kept as a named wrapper because
// "p95" is the term every doc comment, test name, and budget-table column in
// this package already uses.
func p95(durations []time.Duration) time.Duration {
	return percentile(durations, 0.95)
}
