// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"log/slog"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/collector/githost"
	"github.com/eshu-hq/eshu/go/internal/repomembership"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	membershipstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/membership"
)

// TestBuildCollectorServiceWiresSelectionObserver fails when collector-git's
// native githubOrg selector cannot record repository selection observations
// (#7625), standalone or behind the webhook priority selector.
func TestBuildCollectorServiceWiresSelectionObserver(t *testing.T) {
	t.Parallel()

	logger := slog.New(slog.DiscardHandler)
	build := func(env map[string]string) githost.RepositorySelector {
		t.Helper()
		service, err := buildCollectorService(postgres.SQLDB{}, func(key string) string { return env[key] }, nil, nil, logger)
		if err != nil {
			t.Fatalf("buildCollectorService() error = %v", err)
		}
		return service.Source.(*githost.GitSource).Selector
	}
	requireObserver := func(name string, selector githost.RepositorySelector) {
		t.Helper()
		native, ok := selector.(*githost.NativeRepositorySelector)
		if !ok {
			t.Fatalf("%s = %T, want *githost.NativeRepositorySelector", name, selector)
		}
		wired, ok := native.SelectionObserver.(repomembership.Observer)
		if !ok {
			t.Fatalf("%s SelectionObserver = %T, want repomembership.Observer", name, native.SelectionObserver)
		}
		if _, ok := wired.Store.(membershipstore.ObservationStore); !ok {
			t.Fatalf("%s SelectionObserver.Store = %T, want membershipstore.ObservationStore", name, wired.Store)
		}
		if wired.Logger != logger {
			t.Fatalf("%s SelectionObserver.Logger is not the service logger", name)
		}
	}

	requireObserver("native selector", build(map[string]string{}))
	priority := build(map[string]string{"ESHU_WEBHOOK_TRIGGER_HANDOFF_ENABLED": "true"}).(githost.PriorityRepositorySelector)
	requireObserver("priority native selector", priority.Selectors[1])
}
