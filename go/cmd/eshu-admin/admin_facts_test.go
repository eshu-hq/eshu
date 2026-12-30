// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// adminFactsRequest runs one `eshu-admin facts <name>` command with the given
// flags against a stub API and returns the request path and decoded JSON body
// it sent. newAdminFactsCmd builds a fresh command tree per call; callers still
// hold lockCommandTree while toggling shared service-URL env/flag state.
func adminFactsRequest(t *testing.T, name string, flags map[string]string) (string, map[string]any, error) {
	t.Helper()
	var gotPath string
	var gotBody map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		if err := json.NewDecoder(r.Body).Decode(&gotBody); err != nil {
			t.Errorf("decode request body: %v", err)
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(server.Close)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("ESHU_SERVICE_URL", server.URL)

	var cmd *cobra.Command
	for _, c := range newAdminFactsCmd().Commands() {
		if c.Name() == name {
			cmd = c
		}
	}
	if cmd == nil {
		t.Fatalf("facts %s is not registered", name)
	}
	t.Cleanup(func() {
		cmd.Flags().VisitAll(func(f *pflag.Flag) {
			_ = f.Value.Set(f.DefValue)
			f.Changed = false
		})
	})
	for flag, value := range flags {
		if err := cmd.Flags().Set(flag, value); err != nil {
			t.Fatalf("set --%s: %v", flag, err)
		}
	}
	err := cmd.RunE(cmd, nil)
	return gotPath, gotBody, err
}

// TestAdminFactsFlagsReachTheHandlerBody pins the flag-to-field mapping of the
// four `eshu-admin facts` commands whose bodies once used keys the handlers do
// not read (#11763).
func TestAdminFactsFlagsReachTheHandlerBody(t *testing.T) {
	lockCommandTree(t)
	cases := []struct {
		name     string
		command  string
		flags    map[string]string
		wantPath string
		want     map[string]any
	}{
		{
			name: "list", command: "list", wantPath: "/api/v0/admin/work-items/query",
			flags: map[string]string{"status": "failed", "scope-id": "scope-1", "stage": "projector", "failure-class": "timeout", "limit": "7"},
			want: map[string]any{
				"statuses": []any{"failed"}, "scope_id": "scope-1", "stage": "projector", "failure_class": "timeout", "limit": float64(7),
			},
		},
		{
			name: "dead-letter", command: "dead-letter", wantPath: "/api/v0/admin/dead-letter",
			flags: map[string]string{
				"work-item-id": "w-1", "scope-id": "scope-1", "stage": "reducer", "failure-class": "timeout", "note": "poison", "limit": "3",
			},
			want: map[string]any{
				"work_item_ids": []any{"w-1"}, "scope_id": "scope-1", "stage": "reducer", "failure_class": "timeout",
				"operator_note": "poison", "limit": float64(3),
			},
		},
		{
			name: "skip", command: "skip", wantPath: "/api/v0/admin/skip",
			flags: map[string]string{"repository-id": "repo-1", "note": "not needed"},
			want:  map[string]any{"repository_id": "repo-1", "operator_note": "not needed"},
		},
		{
			name: "backfill", command: "backfill", wantPath: "/api/v0/admin/backfill",
			flags: map[string]string{"scope-id": "scope-1", "generation-id": "gen-1", "note": "recover"},
			want:  map[string]any{"scope_id": "scope-1", "generation_id": "gen-1", "operator_note": "recover"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path, body, err := adminFactsRequest(t, tc.command, tc.flags)
			if err != nil {
				t.Fatalf("facts %s error = %v", tc.command, err)
			}
			if path != tc.wantPath {
				t.Fatalf("path = %q, want %q", path, tc.wantPath)
			}
			if !reflect.DeepEqual(body, tc.want) {
				t.Fatalf("body = %#v, want %#v", body, tc.want)
			}
		})
	}
}

// TestAdminFactsSkipRequiresRepositoryID pins that skip fails before any HTTP
// call when --repository-id is missing, instead of sending a body the API
// answers with a 400.
func TestAdminFactsSkipRequiresRepositoryID(t *testing.T) {
	lockCommandTree(t)
	path, _, err := adminFactsRequest(t, "skip", map[string]string{"note": "no target"})
	if err == nil || !strings.Contains(err.Error(), "--repository-id is required") {
		t.Fatalf("error = %v, want a message naming --repository-id", err)
	}
	if path != "" {
		t.Fatalf("a request reached %q, want none", path)
	}
}

// TestAdminFactsRemovedFlagsStayRemoved pins that the selectors the handlers
// never read are not flags again: a flag with no body field would be silently
// ignored (#11763).
func TestAdminFactsRemovedFlagsStayRemoved(t *testing.T) {
	lockCommandTree(t)
	removed := map[string][]string{
		"list":        {"repository-id", "source-run-id"},
		"dead-letter": {"repository-id"},
		"skip":        {"work-item-id"},
		"backfill":    {"repository-id", "source-run-id"},
	}
	for _, c := range newAdminFactsCmd().Commands() {
		for _, flag := range removed[c.Name()] {
			if c.Flags().Lookup(flag) != nil {
				t.Errorf("facts %s still defines --%s, which its handler does not read", c.Name(), flag)
			}
		}
	}
}
