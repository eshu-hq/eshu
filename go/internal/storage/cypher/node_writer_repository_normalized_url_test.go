// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cypher

import (
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/projector/canonical"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/canonical/node"
)

// TestRepositoryUpsertWritesNormalizedRemoteURL proves the projector writes
// the canonical HTTPS form of a collector-shaped remote beside the raw value.
// Bridges that resolve a repository from a URL (documentation links, the
// observability runbook bridge) match that property, so a .git suffix, SCP
// syntax, or mixed case in the raw remote no longer turns the bridge into a
// silent no-op (#12263).
func TestRepositoryUpsertWritesNormalizedRemoteURL(t *testing.T) {
	t.Parallel()

	writer := NewCanonicalNodeWriter(&mockExecutor{}, 500, nil)
	cases := []struct {
		name string
		raw  string
		want any
	}{
		{name: "https with .git", raw: "https://github.com/Eshu-HQ/Eshu.git", want: "https://github.com/eshu-hq/eshu"},
		{name: "scp syntax", raw: "git@github.com:eshu-hq/eshu.git", want: "https://github.com/eshu-hq/eshu"},
		{name: "no remote", raw: "", want: nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			stmts := writer.buildRepositoryStatements(canonical.CanonicalMaterialization{
				Repository: &canonical.RepositoryRow{RepoID: "repository:r1", Path: "/r", RemoteURL: tc.raw},
			})
			if len(stmts) != 1 {
				t.Fatalf("statements = %d, want 1", len(stmts))
			}
			got, ok := stmts[0].Parameters["normalized_remote_url"]
			if !ok {
				t.Fatal("upsert parameters omit normalized_remote_url")
			}
			if got != tc.want {
				t.Fatalf("normalized_remote_url = %#v, want %#v", got, tc.want)
			}
			if stmts[0].Parameters["remote_url"] != tc.raw {
				t.Fatalf("remote_url = %#v, want the raw value %q", stmts[0].Parameters["remote_url"], tc.raw)
			}
		})
	}
	if !strings.Contains(node.RepositoryUpsertCypher, "r.normalized_remote_url = $normalized_remote_url") {
		t.Fatalf("RepositoryUpsertCypher does not SET normalized_remote_url:\n%s", node.RepositoryUpsertCypher)
	}
}
