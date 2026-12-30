// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"sort"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/collector"
	"github.com/eshu-hq/eshu/go/internal/collector/extensionhost/commitfacts"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	pgingestion "github.com/eshu-hq/eshu/go/internal/storage/postgres/ingestion"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"github.com/eshu-hq/eshu/go/internal/workflow/claimplane"
	"github.com/eshu-hq/eshu/go/internal/workflow/component"
)

// commitRoute is one entry of the ESHU_COMMIT_ROUTES_PATH file: the
// per-instance half of the single-instance env contract, one row per
// collector instance the listener serves. The file is a bare JSON
// array of these objects; grants_path is the only optional field.
type commitRoute struct {
	InstanceID   string `json:"instance_id"`
	ManifestPath string `json:"manifest_path"`
	GrantsPath   string `json:"grants_path"`
	SourceSystem string `json:"source_system"`
	ScopeKind    string `json:"scope_kind"`
}

// commitRouteBundle is one route with its manifest and grants loaded:
// everything newCommitListenerRoutesMux needs to build the instance's
// CommitHandler.
type commitRouteBundle struct {
	instanceID   string
	manifest     component.Manifest
	grants       []component.ProducerGrant
	sourceSystem string
	scopeKind    scope.ScopeKind
}

// commitRoutesListenerConfig validates the multi-instance env contract.
// The two contracts never mix: any legacy single-instance variable set
// beside ESHU_COMMIT_ROUTES_PATH refuses startup, because an ignored
// variable and a winning variable are both operator traps. The claim
// plane stays shared, so its URL is required here exactly as in the
// single-instance contract.
func commitRoutesListenerConfig(
	getenv func(string) string,
	listenAddr, routesPath string,
) (*commitListenerConfig, error) {
	legacy := []string{
		commitEnvManifestPath,
		commitEnvInstanceID,
		commitEnvSourceSystem,
		commitEnvScopeKind,
		commitEnvGrantsPath,
	}
	var conflicts []string
	for _, name := range legacy {
		if strings.TrimSpace(getenv(name)) != "" {
			conflicts = append(conflicts, name)
		}
	}
	if len(conflicts) > 0 {
		sort.Strings(conflicts)
		return nil, fmt.Errorf(
			"commit listener %s conflicts with legacy single-instance variables %s: unset them to use multi-instance routes",
			commitEnvRoutesPath,
			strings.Join(conflicts, ", "),
		)
	}
	claimPlaneURL := strings.TrimSpace(getenv(commitEnvClaimPlane))
	if claimPlaneURL == "" {
		return nil, fmt.Errorf(
			"commit listener %s requires %s to be set",
			commitEnvRoutesPath,
			commitEnvClaimPlane,
		)
	}
	if err := validateCommitClaimPlaneURL(claimPlaneURL); err != nil {
		return nil, err
	}
	return &commitListenerConfig{
		listenAddr:    listenAddr,
		routesPath:    routesPath,
		claimPlaneURL: claimPlaneURL,
	}, nil
}

// loadCommitRoutes decodes the routes file fail-closed: a strict JSON
// array (unknown fields and trailing data refused), at least one
// entry, every required field present, and no instance id twice. A
// route the listener cannot attribute is never half-served.
func loadCommitRoutes(path string) ([]commitRoute, error) {
	raw, err := os.ReadFile(path) // #nosec G304 -- operator-supplied config path, same trust as the manifest path.
	if err != nil {
		return nil, fmt.Errorf("commit listener %s: read routes: %w", commitEnvRoutesPath, err)
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	var routes []commitRoute
	if err := decoder.Decode(&routes); err != nil {
		return nil, fmt.Errorf("commit listener %s: decode routes: %w", commitEnvRoutesPath, err)
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return nil, fmt.Errorf("commit listener %s: decode routes: trailing data after JSON document", commitEnvRoutesPath)
	}
	if len(routes) == 0 {
		return nil, fmt.Errorf("commit listener %s: routes file declares no routes", commitEnvRoutesPath)
	}
	seen := make(map[string]struct{}, len(routes))
	for i := range routes {
		route := &routes[i]
		route.InstanceID = strings.TrimSpace(route.InstanceID)
		route.ManifestPath = strings.TrimSpace(route.ManifestPath)
		route.GrantsPath = strings.TrimSpace(route.GrantsPath)
		route.SourceSystem = strings.TrimSpace(route.SourceSystem)
		route.ScopeKind = strings.TrimSpace(route.ScopeKind)
		required := []struct {
			field string
			value string
		}{
			{"instance_id", route.InstanceID},
			{"manifest_path", route.ManifestPath},
			{"source_system", route.SourceSystem},
			{"scope_kind", route.ScopeKind},
		}
		for _, field := range required {
			if field.value == "" {
				return nil, fmt.Errorf(
					"commit listener %s: route %d is missing required field %q",
					commitEnvRoutesPath, i, field.field,
				)
			}
		}
		if _, dup := seen[route.InstanceID]; dup {
			return nil, fmt.Errorf(
				"commit listener %s: duplicate instance_id %q",
				commitEnvRoutesPath, route.InstanceID,
			)
		}
		seen[route.InstanceID] = struct{}{}
	}
	return routes, nil
}

// newCommitListenerRoutesMux builds the multi-instance serving mux:
// one CommitHandler per bundle behind one CommitRouter, so each
// instance's manifest, grants, and identity binding gate only its own
// carriers while the claim-plane fence stays shared. Instance ids are
// trimmed and checked for blanks and duplicates before any handler
// exists, so two bundles can never silently overwrite each other on
// the router table.
func newCommitListenerRoutesMux(
	store collector.ClaimControlStore,
	committer collector.Committer,
	bundles []commitRouteBundle,
) (*http.ServeMux, error) {
	handlers := make(map[string]*commitfacts.CommitHandler, len(bundles))
	for _, bundle := range bundles {
		instanceID := strings.TrimSpace(bundle.instanceID)
		if instanceID == "" {
			return nil, errors.New("commit listener: route instance id must not be blank")
		}
		if _, exists := handlers[instanceID]; exists {
			return nil, fmt.Errorf("commit listener: duplicate route instance id %q", instanceID)
		}
		handler, err := commitfacts.NewCommitHandler(commitfacts.CommitHandlerConfig{
			Manifest:            bundle.manifest,
			Grants:              bundle.grants,
			SourceSystem:        bundle.sourceSystem,
			ScopeKind:           bundle.scopeKind,
			CollectorInstanceID: instanceID,
			ControlStore:        store,
			Committer:           committer,
		})
		if err != nil {
			return nil, fmt.Errorf("commit listener: route %q: %w", instanceID, err)
		}
		handlers[instanceID] = handler
	}
	router, err := commitfacts.NewCommitRouter(handlers)
	if err != nil {
		return nil, fmt.Errorf("commit listener: %w", err)
	}
	return commitfacts.NewCommitClaimFactsRouterMux(router), nil
}

// buildCommitListenerRoutesMux wires the production multi-instance
// bundle: every route's grants and manifest from their files (grants
// first, so each manifest validates against its own grants, exactly
// like the single-instance path), one shared claim-plane client, and
// one fenced ingestion store behind all of them.
func buildCommitListenerRoutesMux(
	cfg *commitListenerConfig,
	database db.ExecQueryer,
	instruments *telemetry.Instruments,
	logger *slog.Logger,
) (*http.ServeMux, error) {
	routes, err := loadCommitRoutes(cfg.routesPath)
	if err != nil {
		return nil, err
	}
	bundles := make([]commitRouteBundle, 0, len(routes))
	for _, route := range routes {
		grants, err := loadCommitGrantsFromPath(route.GrantsPath, "grants_path")
		if err != nil {
			return nil, fmt.Errorf("commit listener %s: route %q: %w", commitEnvRoutesPath, route.InstanceID, err)
		}
		manifest, err := component.LoadManifestWithGrants(route.ManifestPath, grants)
		if err != nil {
			return nil, fmt.Errorf("commit listener %s: route %q: manifest %q: %w",
				commitEnvRoutesPath, route.InstanceID, route.ManifestPath, err)
		}
		bundles = append(bundles, commitRouteBundle{
			instanceID:   route.InstanceID,
			manifest:     manifest,
			grants:       grants,
			sourceSystem: route.SourceSystem,
			scopeKind:    scope.ScopeKind(route.ScopeKind),
		})
	}
	planeClient := claimplane.NewClaimPlaneClient(
		cfg.claimPlaneURL,
		&http.Client{Timeout: commitListenerClaimPlaneTimeout},
	)
	store := pgingestion.NewIngestionStore(database)
	store.ClaimPlane = &pgingestion.ClaimPlaneFence{Pinner: planeClient}
	store.Logger = logger
	store.Instruments = instruments
	mux, err := newCommitListenerRoutesMux(planeClient, store, bundles)
	if err != nil {
		return nil, err
	}
	if logger != nil {
		logger.Info("commit listener routes configured",
			telemetry.EventAttr("runtime.commit_listener.routes_configured"),
			slog.Int("routes", len(bundles)),
		)
	}
	return mux, nil
}
