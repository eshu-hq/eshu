// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"strings"
	"testing"

)

func TestContentFilesRelativePathIndexLifecycleRequiresExactIndex(t *testing.T) {
	t.Parallel()

	migration := baselineSQLForTest()
	for _, want := range []string{
		"CREATE OR REPLACE FUNCTION eshu_content_substring_indexes_valid()",
		"content_files_relative_path_trgm_idx",
		"indexed_attribute.attname = 'relative_path'",
		"operator_class.opcname = 'gin_trgm_ops'",
		"state = 'not_built'",
	} {
		if !strings.Contains(migration, want) {
			t.Fatalf("relative-path index lifecycle migration missing %q:\n%s", want, migration)
		}
	}
}
