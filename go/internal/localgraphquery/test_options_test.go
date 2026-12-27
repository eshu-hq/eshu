// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localgraphquery

import "time"

// WithRepoID registers an accepted canonical repo_id value for hermetic tests.
func WithRepoID(repoID string) Option {
	return func(c *Config) {
		c.RepoID = repoID
	}
}

// WithGitRunner injects a custom git runner for hermetic unit tests.
func WithGitRunner(runner GitCommandRunner) Option {
	return func(c *Config) {
		c.GitRunner = runner
	}
}

// WithClock overrides the clock used for freshness ObservedAt timestamps in tests.
func WithClock(now func() time.Time) Option {
	return func(c *Config) {
		c.Now = now
	}
}
