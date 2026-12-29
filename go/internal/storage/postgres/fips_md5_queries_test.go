// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"strings"
	"testing"
)

func TestFIPSChangedSinceQueriesAvoidMD5(t *testing.T) {
	t.Parallel()

	if strings.Contains(strings.ToLower(changedSinceDeltaQuery), "md5(") {
		t.Error("changed-since diff invokes MD5, which fails on the QA FIPS Postgres")
	}
}
