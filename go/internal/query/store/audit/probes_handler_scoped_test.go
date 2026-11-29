// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
)

// scopedGrant is one scoped caller a probe or a tool replay sends its request
// as. A scoped grant (a scoped token or a browser session with AllScopes
// false) does not narrow every read: a handler can add a visibility read for
// it (the package registry anchors a package on a consumption correlation),
// so every handler-probed capability is audited as an unscoped caller and as
// each grant here.
type scopedGrant struct {
	name string
	auth auth.AuthContext
}

// scopedGrants are the grants every handler probe and tool replay also runs
// under: a scoped token that names the probe repository and its scope, one
// that names a scope only (a handler that resolves repository access through
// scope ids alone), and a browser session with the first grant's bounds, since
// some handlers branch on the auth mode rather than on the grant.
var scopedGrants = []scopedGrant{
	{"scoped grant", auth.AuthContext{
		Mode: auth.AuthModeScoped, TenantID: "t",
		AllowedRepositoryIDs: []string{canonicalProbeRepo}, AllowedScopeIDs: []string{"scope:r"},
	}},
	{"scoped grant, scope ids only", auth.AuthContext{
		Mode: auth.AuthModeScoped, TenantID: "t", AllowedScopeIDs: []string{"scope:r"},
	}},
	{"browser session grant", auth.AuthContext{
		Mode: auth.AuthModeBrowserSession, TenantID: "t",
		AllowedRepositoryIDs: []string{canonicalProbeRepo}, AllowedScopeIDs: []string{"scope:r"},
	}},
}

// scopedGrantKey carries an auth.AuthContext in a probe's context. serve then
// sends the request with that auth context instead of none.
type scopedGrantKey struct{}

// withScopedGrant returns the probe with its requests sent as grant.
func withScopedGrant(p handlerProbe, grant scopedGrant) handlerProbe {
	return handlerProbe{p.capability, p.variant + ", " + grant.name, func(ctx context.Context, sql *audit.Recorder, graph *audit.GraphRecorder) mounter {
		return p.run(context.WithValue(ctx, scopedGrantKey{}, grant.auth), sql, graph)
	}}
}

// scopedGrantProbes derives one variant per scoped grant for every base probe,
// so each unscoped, name-selector and graph-hit state also runs scoped.
func scopedGrantProbes(base []handlerProbe) []handlerProbe {
	out := make([]handlerProbe, 0, len(base)*len(scopedGrants))
	for _, p := range base {
		for _, grant := range scopedGrants {
			out = append(out, withScopedGrant(p, grant))
		}
	}
	return out
}

// requestContext is the request context serve sends: ctx with the probe's
// scoped grant attached when it carries one.
func requestContext(ctx context.Context) context.Context {
	if grant, ok := ctx.Value(scopedGrantKey{}).(auth.AuthContext); ok {
		return auth.ContextWithAuthContext(ctx, grant)
	}
	return ctx
}

// scopedVariant reports whether variant runs under a scoped grant. A scoped
// variant may be refused before any read (the grant does not cover the
// request), so the zero-read guard applies only to its unscoped base.
func scopedVariant(variant string) bool {
	for _, grant := range scopedGrants {
		if strings.HasSuffix(variant, ", "+grant.name) {
			return true
		}
	}
	return false
}

// replayAuthStates are the auth states a tool replay sends each request as: no
// auth context (an unscoped caller), then each scoped grant.
func replayAuthStates() []*auth.AuthContext {
	out := []*auth.AuthContext{nil}
	for i := range scopedGrants {
		out = append(out, &scopedGrants[i].auth)
	}
	return out
}

// TestScopedGrantStateCatchesTheRegistryAnchorRead is the seeded RED/GREEN
// pair for the scoped grant state (#11212). The package registry packages,
// versions and dependencies routes read reducer consumption correlation facts
// only for a scoped caller, so the audit as an unscoped caller passes their old
// declaration and only the scoped grant variants and scoped replays fail it.
func TestScopedGrantStateCatchesTheRegistryAnchorRead(t *testing.T) {
	declared := declaredStores(t)
	capabilities := []string{
		"package_registry.packages.list", "package_registry.versions.list", "package_registry.dependencies.list",
	}
	for _, capability := range capabilities {
		var old []string
		for _, store := range declared[capability] {
			if store != audit.StoreFactRecordsReducer {
				old = append(old, store)
			}
		}
		unscoped, scoped := false, false
		for _, p := range handlerProbes() {
			if p.capability != capability {
				continue
			}
			used, _ := handlerUsed(p)
			for _, violation := range audit.Undeclared(old, used) {
				if violation.Store != audit.StoreFactRecordsReducer {
					continue
				}
				if scopedVariant(p.variant) {
					scoped = true
				} else {
					unscoped = true
				}
			}
		}
		if unscoped {
			t.Errorf("%s: an unscoped probe reads %s, so the scoped grant state is not what audits it", capability, audit.StoreFactRecordsReducer)
		}
		if !scoped {
			t.Errorf("RED: no scoped grant probe of %s fails the declaration without %s", capability, audit.StoreFactRecordsReducer)
		}
		oldDeclared := map[string][]string{capability: old}
		replayRed := false
		for _, problem := range toolReplayProblems(oldDeclared, toolReplays(t, map[string]bool{capability: true}), nil) {
			if strings.Contains(problem, "reads "+audit.StoreFactRecordsReducer) {
				replayRed = true
			}
		}
		if !replayRed {
			t.Errorf("RED: no scoped tool replay of %s fails the declaration without %s", capability, audit.StoreFactRecordsReducer)
		}
		if got := toolReplayProblems(declared, toolReplays(t, map[string]bool{capability: true}), nil); len(got) != 0 {
			t.Errorf("GREEN: the tool replay of %s fails its matrix declaration: %v", capability, got)
		}
	}
}

// TestToolReplaySendsALaterPage keeps the replay offset variant live: at least
// one covered tool request carries replayOffset, a wired handler serves it,
// and it reads a store. Without it the replay would audit only the first page.
func TestToolReplaySendsALaterPage(t *testing.T) {
	covered, _ := replayedCapabilities()
	later := fmt.Sprintf("offset=%d", replayOffset)
	laterBody := fmt.Sprintf(`"offset":%d`, replayOffset)
	for _, r := range toolReplays(t, covered) {
		if (strings.Contains(r.target, later) || strings.Contains(r.body, laterBody)) && r.served && r.reads > 0 {
			return
		}
	}
	t.Fatalf("no replayed tool request with offset %d was served and read a store", replayOffset)
}
