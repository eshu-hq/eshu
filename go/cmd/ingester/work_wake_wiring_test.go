// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/projector"
)

func TestConfigureIngesterProjectorWorkWakeLeavesUntypedNilWhenDisabledOrEmptyDSN(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		env  map[string]string
	}{
		{
			name: "empty_dsn",
			env:  map[string]string{},
		},
		{
			name: "explicitly_disabled_with_dsn",
			env: map[string]string{
				"ESHU_POSTGRES_DSN":      "postgres://eshu:eshu@127.0.0.1:5432/eshu?sslmode=disable",
				"ESHU_WORK_WAKE_ENABLED": "false",
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var svc projector.Service
			if err := configureIngesterProjectorWorkWake(&svc, func(key string) string { return tc.env[key] }, nil, nil); err != nil {
				t.Fatalf("configureIngesterProjectorWorkWake() error = %v, want nil", err)
			}
			if svc.WorkWake != nil {
				t.Fatalf("svc.WorkWake = %#v (%T), want untyped nil", svc.WorkWake, svc.WorkWake)
			}
			if svc.FallbackPollInterval != 0 {
				t.Fatalf("svc.FallbackPollInterval = %v, want 0", svc.FallbackPollInterval)
			}
		})
	}
}

func TestConfigureIngesterProjectorWorkWakeWiredWhenEnabledWithDSN(t *testing.T) {
	t.Parallel()

	env := map[string]string{
		"ESHU_POSTGRES_DSN":      "postgres://eshu:eshu@127.0.0.1:5432/eshu?sslmode=disable",
		"ESHU_WORK_WAKE_ENABLED": "true",
	}
	var svc projector.Service
	if err := configureIngesterProjectorWorkWake(&svc, func(key string) string { return env[key] }, nil, nil); err != nil {
		t.Fatalf("configureIngesterProjectorWorkWake() error = %v, want nil", err)
	}
	if svc.WorkWake == nil {
		t.Fatal("svc.WorkWake = nil, want non-nil listener")
	}
	if svc.FallbackPollInterval != 3*time.Second {
		t.Fatalf("svc.FallbackPollInterval = %v, want 3s", svc.FallbackPollInterval)
	}
}
