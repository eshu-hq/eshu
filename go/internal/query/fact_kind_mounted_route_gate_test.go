// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/eshu-hq/eshu/go/internal/capabilitycatalog"
	"github.com/eshu-hq/eshu/go/internal/query"
)

const (
	factKindReadSurfaceNone   = "none"
	routePathParamPlaceholder = "x"
)

type factKindRegistryFamiliesFile struct {
	Families map[string]struct {
		ReadSurface string `yaml:"read_surface"`
	} `yaml:"families"`
}

func loadFactKindRegistryReadSurfaces(path string) (map[string]string, error) {
	raw, err := os.ReadFile(path) // #nosec G304 -- committed specs/fact-kind-registry.v1.yaml resolved from test file location
	if err != nil {
		return nil, fmt.Errorf("read fact-kind registry %s: %w", path, err)
	}
	var parsed factKindRegistryFamiliesFile
	if err := yaml.Unmarshal(raw, &parsed); err != nil {
		return nil, fmt.Errorf("parse fact-kind registry %s: %w", path, err)
	}
	if len(parsed.Families) == 0 {
		return nil, fmt.Errorf("fact-kind registry %s: no families found", path)
	}
	out := make(map[string]string, len(parsed.Families))
	for family, entry := range parsed.Families {
		surface := strings.TrimSpace(entry.ReadSurface)
		if surface == "" || surface == factKindReadSurfaceNone {
			continue
		}
		out[family] = surface
	}
	return out, nil
}

func splitAPIRouteSurface(surface string) (method string, segments []string, ok bool) {
	parts := strings.SplitN(strings.TrimSpace(surface), " ", 2)
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "", nil, false
	}
	method = strings.ToUpper(parts[0])
	path := strings.TrimSuffix(parts[1], "/")
	segments = strings.Split(strings.Trim(path, "/"), "/")
	return method, segments, true
}

func isRoutePathParamSegment(segment string) bool {
	return strings.HasPrefix(segment, "{") && strings.HasSuffix(segment, "}") && len(segment) > 2
}

func syntheticRequestForRouteSurface(surface string) (*http.Request, error) {
	method, segments, ok := splitAPIRouteSurface(surface)
	if !ok {
		return nil, fmt.Errorf("read_surface %q is not a well-formed \"METHOD /path\" literal", surface)
	}
	concrete := make([]string, len(segments))
	for i, seg := range segments {
		if isRoutePathParamSegment(seg) {
			concrete[i] = routePathParamPlaceholder
			continue
		}
		concrete[i] = seg
	}
	return httptest.NewRequest(method, "/"+strings.Join(concrete, "/"), nil), nil
}

func factKindReadSurfaceMounted(mux *http.ServeMux, surface string) (mounted bool, matchedPattern string, err error) {
	req, err := syntheticRequestForRouteSurface(surface)
	if err != nil {
		return false, "", err
	}
	_, pattern := mux.Handler(req)
	return pattern != "", pattern, nil
}

func factKindRegistrySpecPath(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller(0) failed")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", "..", "..", "specs", "fact-kind-registry.v1.yaml"))
}

// TestFactKindMountedRouteGateCatchesDocumentedButUnmountedRoute verifies that
// factKindReadSurfaceMounted detects a documented-but-unmounted route when its
// handler is omitted from query.APIRouter.
func TestFactKindMountedRouteGateCatchesDocumentedButUnmountedRoute(t *testing.T) {
	t.Parallel()

	const surface = "GET /api/v0/ci-cd/run-correlations"

	inventory, err := capabilitycatalog.LoadSurfaceInventory()
	if err != nil {
		t.Fatalf("capabilitycatalog.LoadSurfaceInventory() error = %v", err)
	}
	documented := false
	for _, s := range inventory.Surfaces {
		if s.Category == capabilitycatalog.SurfaceAPIRoute && s.Readiness == capabilitycatalog.ReadinessImplemented && s.Name == surface {
			documented = true
			break
		}
	}
	if !documented {
		t.Fatalf("test setup invalid: %q is no longer in the documented surface inventory", surface)
	}

	router, err := query.BuildCoreRouter(query.CoreServeDeps{Profile: query.ProfileProduction})
	if err != nil {
		t.Fatalf("BuildCoreRouter() error = %v", err)
	}
	router.CICD = nil
	mux := http.NewServeMux()
	router.Mount(mux)

	mounted, _, err := factKindReadSurfaceMounted(mux, surface)
	if err != nil {
		t.Fatalf("factKindReadSurfaceMounted(%q) error = %v", surface, err)
	}
	if mounted {
		t.Fatalf("factKindReadSurfaceMounted(%q) = true, want false when router.CICD is nil", surface)
	}
}

// TestFactKindReadSurfacesAreActuallyMountedOnRealRouter verifies every
// family-level read_surface in specs/fact-kind-registry.v1.yaml resolves to a
// route mounted by query.BuildCoreRouter + APIRouter.Mount.
func TestFactKindReadSurfacesAreActuallyMountedOnRealRouter(t *testing.T) {
	t.Parallel()

	surfaces, err := loadFactKindRegistryReadSurfaces(factKindRegistrySpecPath(t))
	if err != nil {
		t.Fatalf("loadFactKindRegistryReadSurfaces: %v", err)
	}

	router, err := query.BuildCoreRouter(query.CoreServeDeps{Profile: query.ProfileProduction})
	if err != nil {
		t.Fatalf("BuildCoreRouter() error = %v", err)
	}
	mux := http.NewServeMux()
	router.Mount(mux)

	families := make([]string, 0, len(surfaces))
	for family := range surfaces {
		families = append(families, family)
	}
	sort.Strings(families)

	for _, family := range families {
		surface := surfaces[family]
		t.Run(family, func(t *testing.T) {
			t.Parallel()
			mounted, _, err := factKindReadSurfaceMounted(mux, surface)
			if err != nil {
				t.Fatalf("factKindReadSurfaceMounted(%q) error = %v", surface, err)
			}
			if !mounted {
				t.Errorf("family %q read_surface %q is documented but NOT mounted on query.APIRouter (#5359)", family, surface)
			}
		})
	}
}
