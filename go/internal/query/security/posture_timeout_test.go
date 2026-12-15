// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/supply/chain/impact"
)

func TestResolvePostureTimeout(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name     string
		raw      string
		want     time.Duration
		wantWarn bool
	}{
		{name: "unset uses default", raw: "", want: 15 * time.Second},
		{name: "blank uses default", raw: "   ", want: 15 * time.Second},
		{name: "in range", raw: "20s", want: 20 * time.Second},
		{name: "lower bound accepted", raw: "1s", want: time.Second},
		{name: "upper bound accepted", raw: "25s", want: 25 * time.Second},
		{name: "below range warns and defaults", raw: "500ms", want: 15 * time.Second, wantWarn: true},
		{name: "above MCP dispatch budget warns and defaults", raw: "30s", want: 15 * time.Second, wantWarn: true},
		{name: "unparseable warns and defaults", raw: "fast", want: 15 * time.Second, wantWarn: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var buf bytes.Buffer
			logger := slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
			getenv := func(key string) string {
				if key == PostureTimeoutEnv {
					return tc.raw
				}
				return ""
			}
			if got := ResolvePostureTimeout(getenv, logger); got != tc.want {
				t.Fatalf("ResolvePostureTimeout(%q) = %s, want %s", tc.raw, got, tc.want)
			}
			gotWarn := strings.Contains(buf.String(), `"level":"WARN"`) && strings.Contains(buf.String(), PostureTimeoutEnv)
			if gotWarn != tc.wantWarn {
				t.Fatalf("warn logged = %v, want %v; log=%s", gotWarn, tc.wantWarn, buf.String())
			}
		})
	}
}

func TestResolvePostureTimeoutNilGetenvAndLogger(t *testing.T) {
	t.Parallel()
	if got := ResolvePostureTimeout(nil, nil); got != DefaultPostureTimeout {
		t.Fatalf("ResolvePostureTimeout(nil, nil) = %s, want %s", got, DefaultPostureTimeout)
	}
	bad := func(string) string { return "nope" }
	if got := ResolvePostureTimeout(bad, nil); got != DefaultPostureTimeout {
		t.Fatalf("ResolvePostureTimeout(bad, nil) = %s, want %s", got, DefaultPostureTimeout)
	}
}

func TestPostureTimeoutContract(t *testing.T) {
	t.Parallel()
	if PostureTimeoutEnv != "ESHU_QUERY_SECURITY_POSTURE_TIMEOUT" {
		t.Fatalf("PostureTimeoutEnv = %q", PostureTimeoutEnv)
	}
	if MinPostureTimeout != time.Second || MaxPostureTimeout != 25*time.Second || DefaultPostureTimeout != 15*time.Second {
		t.Fatalf("bounds = [%s, %s] default %s", MinPostureTimeout, MaxPostureTimeout, DefaultPostureTimeout)
	}
}

// postureDeadlineProbe captures the deadline a posture leg context carries
// when its store is called, without relying on wall-clock sleeps.
type postureDeadlineProbe struct {
	mu        sync.Mutex
	remaining time.Duration
	hasDL     bool
}

func (p *postureDeadlineProbe) store() *stubImpactAggregateStore {
	return &stubImpactAggregateStore{
		countFn: func(ctx context.Context, _ impact.AggregateFilter) (impact.AggregateCount, error) {
			p.mu.Lock()
			defer p.mu.Unlock()
			dl, ok := ctx.Deadline()
			p.hasDL = ok
			if ok {
				p.remaining = time.Until(dl)
			}
			return impact.AggregateCount{}, nil
		},
	}
}

func (p *postureDeadlineProbe) snapshot() (time.Duration, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.remaining, p.hasDL
}

func servePostureWithParent(t *testing.T, h *Handler, parent context.Context) {
	t.Helper()
	mux := http.NewServeMux()
	h.Mount(mux)
	req := httptest.NewRequest(http.MethodGet, "/api/v0/security/posture", nil).WithContext(parent)
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
}

func TestSecurityPostureBudgetAppliesConfiguredTimeout(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		timeout time.Duration
		want    time.Duration
	}{
		{name: "zero uses default", timeout: 0, want: DefaultPostureTimeout},
		{name: "configured", timeout: 3 * time.Second, want: 3 * time.Second},
		{name: "out of range uses default", timeout: time.Hour, want: DefaultPostureTimeout},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			probe := &postureDeadlineProbe{}
			h := &Handler{ImpactAggregates: probe.store(), PostureTimeout: tc.timeout, Profile: querycontract.ProfileLocalAuthoritative}
			servePostureWithParent(t, h, context.Background())
			remaining, ok := probe.snapshot()
			if !ok {
				t.Fatal("posture leg context carried no deadline")
			}
			if remaining > tc.want || remaining < tc.want-2*time.Second {
				t.Fatalf("remaining budget = %s, want about %s", remaining, tc.want)
			}
		})
	}
}

func TestSecurityPostureEarlierParentDeadlineWins(t *testing.T) {
	t.Parallel()
	probe := &postureDeadlineProbe{}
	h := &Handler{ImpactAggregates: probe.store(), PostureTimeout: 20 * time.Second, Profile: querycontract.ProfileLocalAuthoritative}
	parent, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	servePostureWithParent(t, h, parent)
	remaining, ok := probe.snapshot()
	if !ok {
		t.Fatal("posture leg context carried no deadline")
	}
	if remaining > 2*time.Second {
		t.Fatalf("remaining budget = %s, want <= 2s parent deadline (not the 20s posture budget)", remaining)
	}
}

func TestEffectivePostureBudgetHonorsParentDeadline(t *testing.T) {
	t.Parallel()
	if got := effectivePostureBudget(context.Background(), 15*time.Second); got != 15*time.Second {
		t.Fatalf("no parent deadline: got %s, want 15s", got)
	}
	parent, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	got := effectivePostureBudget(parent, 15*time.Second)
	if got > 2*time.Second || got <= 0 {
		t.Fatalf("parent deadline 2s: got %s, want (0, 2s]", got)
	}
}
