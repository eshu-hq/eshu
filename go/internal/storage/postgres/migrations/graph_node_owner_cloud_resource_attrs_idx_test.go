// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package migrations

import (
	"strings"
	"testing"
)

func TestGraphNodeOwnerCloudResourceAttrsIdxMigrationsShape(t *testing.T) {
	t.Parallel()

	byName := map[string]Definition{}
	for _, def := range BootstrapDefinitions() {
		if def.Name == "graph_node_owner_cloud_resource_attrs_gin_idx" || def.Name == "graph_node_owner_cloud_resource_attrs_trgm_idx" {
			byName[def.Name] = def
		}
	}

	cases := []struct {
		name string
		want string
	}{
		{
			name: "graph_node_owner_cloud_resource_attrs_gin_idx",
			want: "CREATE INDEX CONCURRENTLY IF NOT EXISTS graph_node_owner_cloud_resource_attrs_gin_idx" +
				" ON graph_node_owner USING gin ((winning_row->'attributes') jsonb_path_ops)" +
				" WHERE " + CloudResourceOwnerAttrsPartialWhere + ";",
		},
		{
			name: "graph_node_owner_cloud_resource_attrs_trgm_idx",
			want: "CREATE INDEX CONCURRENTLY IF NOT EXISTS graph_node_owner_cloud_resource_attrs_trgm_idx" +
				" ON graph_node_owner USING gin (" + CloudResourceOwnerAttrsTextSQL("") + " gin_trgm_ops)" +
				" WHERE " + CloudResourceOwnerAttrsPartialWhere + ";",
		},
	}

	for _, tc := range cases {
		def, ok := byName[tc.name]
		if !ok {
			t.Fatalf("BootstrapDefinitions() missing %q", tc.name)
		}
		code := strings.TrimSpace(sqlLineCommentPattern.ReplaceAllString(def.SQL, ""))
		code = sqlWhitespacePattern.ReplaceAllString(code, " ")
		code = strings.ReplaceAll(code, "( ", "(")
		code = strings.ReplaceAll(code, " )", ")")
		if code != tc.want {
			t.Fatalf("%s SQL drifted:\ngot:  %s\nwant: %s", tc.name, code, tc.want)
		}
		if strings.Count(code, ";") != 1 {
			t.Fatalf("%s must hold exactly one statement, got %d semicolons", tc.name, strings.Count(code, ";"))
		}
	}
}
