// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"testing"
	"time"

	querysecurity "github.com/eshu-hq/eshu/go/internal/query/security"
)

// TestBuildCoreRouterWiresSecurityPostureTimeout proves the core router reads
// ESHU_QUERY_SECURITY_POSTURE_TIMEOUT through deps.Getenv (#12852) and that
// unset or invalid values fall back to the default.
func TestBuildCoreRouterWiresSecurityPostureTimeout(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		getenv func(string) string
		want   time.Duration
	}{
		{name: "nil getenv", getenv: nil, want: querysecurity.DefaultPostureTimeout},
		{name: "configured", getenv: func(key string) string {
			if key == querysecurity.PostureTimeoutEnv {
				return "20s"
			}
			return ""
		}, want: 20 * time.Second},
		{name: "out of range", getenv: func(key string) string {
			if key == querysecurity.PostureTimeoutEnv {
				return "60s"
			}
			return ""
		}, want: querysecurity.DefaultPostureTimeout},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			database := openCoreContentWiringTestDB(t, &coreContentWiringScript{})
			router, err := BuildCoreRouter(CoreServeDeps{DB: database, Profile: ProfileProduction, Getenv: tc.getenv})
			if err != nil {
				t.Fatalf("BuildCoreRouter() error = %v", err)
			}
			if router.Security == nil {
				t.Fatal("router.Security is nil")
			}
			if router.Security.PostureTimeout != tc.want {
				t.Fatalf("PostureTimeout = %s, want %s", router.Security.PostureTimeout, tc.want)
			}
		})
	}
}
