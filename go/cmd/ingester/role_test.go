// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"strings"
	"testing"
)

func envOf(values map[string]string) func(string) string {
	return func(key string) string { return values[key] }
}

func TestResolveIngesterRoleDefaultsToAll(t *testing.T) {
	t.Parallel()

	role, err := resolveIngesterRole(nil, envOf(nil))
	if err != nil {
		t.Fatalf("resolveIngesterRole() error = %v, want nil", err)
	}
	if role != ingesterRoleAll {
		t.Fatalf("resolveIngesterRole() = %q, want %q", role, ingesterRoleAll)
	}
	if !role.includesCollector() || !role.includesProjector() {
		t.Fatalf("role %q must include collector and projector", role)
	}
}

func TestResolveIngesterRoleFromFlag(t *testing.T) {
	t.Parallel()

	for _, args := range [][]string{{"--role=collect"}, {"--role", "collect"}} {
		role, err := resolveIngesterRole(args, envOf(nil))
		if err != nil {
			t.Fatalf("resolveIngesterRole(%v) error = %v, want nil", args, err)
		}
		if role != ingesterRoleCollect || !role.includesCollector() || role.includesProjector() {
			t.Fatalf("resolveIngesterRole(%v) = %q (collector=%v projector=%v), want collect only", args, role, role.includesCollector(), role.includesProjector())
		}
	}

	role, err := resolveIngesterRole([]string{"--role=project"}, envOf(nil))
	if err != nil {
		t.Fatalf("resolveIngesterRole(project) error = %v, want nil", err)
	}
	if role != ingesterRoleProject || role.includesCollector() || !role.includesProjector() {
		t.Fatalf("resolveIngesterRole(project) = %q (collector=%v projector=%v), want project only", role, role.includesCollector(), role.includesProjector())
	}
}

func TestResolveIngesterRoleFromEnvAndFlagPrecedence(t *testing.T) {
	t.Parallel()

	role, err := resolveIngesterRole(nil, envOf(map[string]string{ingesterRoleEnv: "project"}))
	if err != nil {
		t.Fatalf("resolveIngesterRole(env) error = %v, want nil", err)
	}
	if role != ingesterRoleProject {
		t.Fatalf("resolveIngesterRole(env) = %q, want %q", role, ingesterRoleProject)
	}

	role, err = resolveIngesterRole([]string{"--role=collect"}, envOf(map[string]string{ingesterRoleEnv: "project"}))
	if err != nil {
		t.Fatalf("resolveIngesterRole(flag+env) error = %v, want nil", err)
	}
	if role != ingesterRoleCollect {
		t.Fatalf("resolveIngesterRole(flag+env) = %q, want flag to win with %q", role, ingesterRoleCollect)
	}
}

func TestResolveIngesterRoleRejectsUnknownValues(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		args []string
		env  map[string]string
	}{
		{name: "unknown flag value", args: []string{"--role=reduce"}},
		{name: "empty flag value", args: []string{"--role="}},
		{name: "flag without value", args: []string{"--role"}},
		{name: "unknown env value", env: map[string]string{ingesterRoleEnv: "both"}},
		{name: "unknown flag beats valid env", args: []string{"--role=nope"}, env: map[string]string{ingesterRoleEnv: "collect"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := resolveIngesterRole(tc.args, envOf(tc.env))
			if err == nil {
				t.Fatalf("resolveIngesterRole(%v, %v) error = nil, want fail-closed error", tc.args, tc.env)
			}
			if !strings.Contains(err.Error(), "role") {
				t.Fatalf("resolveIngesterRole() error = %q, want it to name the role", err)
			}
		})
	}
}

func TestBuildIngesterServiceForRoleSelectsRunners(t *testing.T) {
	t.Parallel()

	cases := []struct {
		role ingesterRole
		want int
	}{
		{role: ingesterRoleAll, want: 2},
		{role: ingesterRoleCollect, want: 1},
		{role: ingesterRoleProject, want: 1},
	}
	for _, tc := range cases {
		runner, err := buildIngesterServiceForRole(
			queryErrorDB{},
			&noopCanonicalWriter{},
			func(string) string { return "" },
			func() (string, error) { return "/tmp/does-not-exist", nil },
			func() []string { return nil },
			nil,
			nil,
			nil,
			tc.role,
		)
		if err != nil {
			t.Fatalf("buildIngesterServiceForRole(%q) error = %v, want nil", tc.role, err)
		}
		if got := len(runner.runners); got != tc.want {
			t.Fatalf("buildIngesterServiceForRole(%q) runners = %d, want %d", tc.role, got, tc.want)
		}
	}
}
